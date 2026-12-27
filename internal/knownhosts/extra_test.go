package knownhosts

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sshKeygen locates ssh-keygen (skips tests when unavailable).
func sshKeygen(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not available")
	}
	return bin
}

func TestFingerprintMatchesSSHKeygenLF(t *testing.T) {
	bin := sshKeygen(t)
	dir := t.TempDir()

	for _, spec := range []struct {
		KeyType string
		BitSize string
	}{
		{"ssh-ed25519", ""},
		{"ssh-rsa", "2048"},
		{"ecdsa-sha2-nistp256", ""},
	} {
		keyPath := filepath.Join(dir, "id_"+spec.KeyType)
		args := []string{"-q", "-t", spec.KeyType, "-f", keyPath, "-N", ""}
		if spec.BitSize != "" {
			args = append(args, "-b", spec.BitSize)
		}
		if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
			t.Fatalf("keygen %s: %v (%s)", spec.KeyType, err, out)
		}

		pubData, err := os.ReadFile(keyPath + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(pubData))
		key, err := decodeBlob(fields[1])
		if err != nil {
			t.Fatal(err)
		}

		goFP := Fingerprint(spec.KeyType, key)

		out, err := exec.Command(bin, "-lf", keyPath+".pub").CombinedOutput()
		if err != nil {
			t.Fatalf("keygen -lf: %v (%s)", err, out)
		}
		// Format: "256 SHA256:xxxx comment (ED25519)"
		lfFields := strings.Fields(string(out))
		if len(lfFields) < 2 {
			t.Fatalf("unexpected -lf output: %s", out)
		}
		if goFP != lfFields[1] {
			t.Errorf("%s: Go fingerprint %q != ssh-keygen %q", spec.KeyType, goFP, lfFields[1])
		}
	}
}

func TestLookupHashedFileGeneratedByKeygen(t *testing.T) {
	bin := sshKeygen(t)
	dir := t.TempDir()
	kh := filepath.Join(dir, "hashed_kh")

	content := "short.example ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIB0XT4tZxg81sweZy4RJKew1yBo52SSAcTN2PzQjFzAZ\n"
	if err := os.WriteFile(kh, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "-H", "-f", kh).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -H: %v (%s)", err, out)
	}

	data, _ := os.ReadFile(kh)
	if !strings.Contains(string(data), "|1|") {
		t.Skip("ssh-keygen did not hash (HashKnownHosts default off?)")
	}

	entries, err := ParseFile(kh)
	if err != nil || len(entries) != 1 || !entries[0].Hashed {
		t.Fatalf("parse hashed file: %v %+v", err, entries)
	}
	matches, err := Lookup("short.example", 22, []string{kh})
	if err != nil || len(matches) != 1 {
		t.Fatalf("lookup against ssh-keygen -H file failed: %v %d", err, len(matches))
	}
}

func TestIgnoreMarker(t *testing.T) {
	dir := t.TempDir()
	key := testKey(t)
	path := writeFile(t, dir, "kh", "@ignore ghost.example ssh-ed25519 "+b64(key)+"\n")
	entries, err := ParseFile(path)
	if err != nil || len(entries) != 1 || !entries[0].Ignored {
		t.Fatalf("ignore marker lost: %v %+v", err, entries)
	}
	m := VerifyEntries("ssh-ed25519", key, entries)
	if m.Kind != MatchUnknown {
		t.Fatalf("@ignore entry must never match, got %v", m.Kind)
	}
}

func TestDefaultFilesAndUserPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	p := UserKnownHostsPath("")
	if !strings.HasSuffix(p, filepath.Join(".ssh", "known_hosts")) {
		t.Errorf("default user path wrong: %q", p)
	}
	p = UserKnownHostsPath("~/custom/kh")
	if !strings.HasSuffix(p, filepath.Join("custom", "kh")) || strings.HasPrefix(p, "~") {
		t.Errorf("tilde expansion failed: %q", p)
	}

	files := DefaultFiles("", "")
	if len(files) == 0 {
		t.Fatal("DefaultFiles returned nothing")
	}
	if !strings.Contains(files[0], "known_hosts") {
		t.Errorf("user file must come first: %v", files)
	}
	globals := DefaultGlobalFiles()
	if len(globals) == 0 {
		t.Error("no global files")
	}
}

func TestProbeHostErrorsDegrade(t *testing.T) {
	// Empty host is rejected without spawning anything.
	if _, err := ProbeHost("", 22, "", time.Second); err == nil {
		t.Fatal("expected error for empty host")
	}
	// Missing keyscan binary path degrades with an error, never a panic.
	if _, err := ProbeHost("shop.example.com", 22, "/nonexistent-bundle-dir", 500*time.Millisecond); err == nil {
		// Bundle miss falls back to PATH; if keyscan exists the probe may
		// succeed or fail — both fine, just must not panic. Accept either.
		t.Log("probe with bad bundle dir still resolved a keyscan binary")
	}
}

func decodeBlob(s string) ([]byte, error) {
	return base64Decode(s)
}
func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

func TestSmallHelpers(t *testing.T) {
	// MatchKind labels
	if MatchKnown.String() != "known" || MatchChanged.String() != "changed" ||
		MatchRevoked.String() != "revoked" || MatchUnknown.String() != "unknown" {
		t.Error("MatchKind.String inconsistent")
	}

	dir := t.TempDir()
	key := testKey(t)

	// Deprecated marker + quoted host patterns.
	path := writeFile(t, dir, "kh", `"quoted.example" ssh-dss `+b64(key)+"\n")
	entries, err := ParseFile(path)
	if err != nil || len(entries) != 1 {
		t.Fatalf("quoted host parse: %v %+v", err, entries)
	}
	if entries[0].Host != "quoted.example" {
		t.Errorf("quoted host not unquoted: %q", entries[0].Host)
	}
	if !entries[0].Deprecated() {
		t.Error("ssh-dss must be flagged deprecated")
	}
	if entries[0].HostField() != "quoted.example" {
		t.Error("HostField mismatch")
	}

	// Fingerprint of garbage.
	if Fingerprint("ssh-ed25519", []byte("nope")) != "" {
		t.Error("garbage blob must not fingerprint")
	}

	// Mutation validation errors.
	if err := AppendEntry("", "h", 0, "ssh-ed25519", key, false); err == nil {
		t.Error("empty file must error")
	}
	if err := AppendEntry(filepath.Join(dir, "kh"), "h", 0, "ssh-ed25519", nil, false); err == nil {
		t.Error("empty blob must error")
	}
	if err := RemoveEntry(Entry{}); err == nil {
		t.Error("invalid entry must error")
	}

	// Lookup across a missing file is a no-op, not an error.
	matches, err := Lookup("nobody.example", 22, []string{filepath.Join(dir, "missing")})
	if err != nil || len(matches) != 0 {
		t.Fatalf("missing file lookup: %v %d", err, len(matches))
	}

	// Verify with no files at all.
	m, err := Verify("nobody.example", 22, "ssh-ed25519", key, nil)
	if err != nil || m.Kind != MatchUnknown {
		t.Fatalf("verify with no files: %v %v", m.Kind, err)
	}
}
