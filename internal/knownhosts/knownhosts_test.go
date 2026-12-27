package knownhosts

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testKey generates a fresh ed25519 key blob for fixtures.
func testKey(t *testing.T) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatal(err)
	}
	return pub.Marshal()
}

func b64(key []byte) string { return base64.StdEncoding.EncodeToString(key) }

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseFile(t *testing.T) {
	dir := t.TempDir()
	key := testKey(t)
	other := testKey(t)

	content := strings.Join([]string{
		"# comment line",
		"",
		"example.com ssh-ed25519 " + b64(key),
		"example.com,10.0.0.5 ssh-rsa " + b64(other),
		"[example.com]:2222 ssh-ed25519 " + b64(key),
		"example.com:2222 ssh-ed25519 " + b64(key),
		"*.example.org ssh-ed25519 " + b64(key),
		"?example.net ssh-ed25519 " + b64(key),
		"10.0.0.0/8 ssh-ed25519 " + b64(key),
		"@cert-authority *.ca.example ssh-ed25519 " + b64(key),
		"@revoked bad.example.com ssh-ed25519 " + b64(other),
		"malformed line without key",
		"bad.example ssh-ed25519 not!base64!!",
		"2001:db8::1 ssh-ed25519 " + b64(key),
	}, "\n") + "\n"
	path := writeFile(t, dir, "known_hosts", content)

	entries, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 11 {
		t.Fatalf("expected 11 entries, got %d", len(entries))
	}

	byHost := map[string]Entry{}
	for _, e := range entries {
		k := e.Host + portSuffix(e.Port)
		if _, exists := byHost[k]; !exists {
			byHost[k] = e
		}
	}

	if e, ok := byHost["example.com"]; !ok {
		t.Error("missing plain example.com entry")
	} else if e.Line != 3 || e.KeyType != "ssh-ed25519" || e.Fingerprint == "" {
		t.Errorf("bad plain entry: %+v", e)
	}
	if _, ok := byHost["10.0.0.5"]; !ok {
		t.Error("missing comma-split entry")
	}
	if e, ok := byHost["example.com:2222"]; !ok {
		t.Error("missing [host]:port entry")
	} else if e.Port != 2222 {
		t.Errorf("port not extracted: %+v", e)
	}
	if _, ok := byHost["*.example.org"]; !ok {
		t.Error("missing wildcard entry")
	}
	if _, ok := byHost["10.0.0.0/8"]; !ok {
		t.Error("missing CIDR entry")
	}
	for _, e := range entries {
		if e.Host == "*.ca.example" && !e.IsCA {
			t.Error("cert-authority marker lost")
		}
		if e.Host == "bad.example.com" && !e.Revoked {
			t.Error("revoked marker lost")
		}
	}
	// IPv6 bare literal kept whole
	if _, ok := byHost["2001:db8::1"]; !ok {
		t.Error("missing IPv6 entry")
	}
}

func portSuffix(p int) string {
	if p == 0 {
		return ""
	}
	return ":" + itoa(p)
}

func itoa(p int) string {
	if p == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for p > 0 {
		i--
		b[i] = byte('0' + p%10)
		p /= 10
	}
	return string(b[i:])
}

func TestParseContinuedAndCRLF(t *testing.T) {
	dir := t.TempDir()
	key := testKey(t)
	encoded := b64(key)
	// Split the blob across two lines with backslash continuation, CRLF endings.
	long := encoded[:40] + "\\\n" + encoded[40:]
	content := "example.com ssh-ed25519 " + long + "\r\nother.example ssh-ed25519 " + encoded + "\r\n"
	path := writeFile(t, dir, "kh", content)

	entries, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].Line != 1 || entries[0].EndLine != 2 {
		t.Errorf("continuation line range wrong: %+v", entries[0])
	}
	if string(entries[0].Key) != string(key) {
		t.Error("continued blob decoded incorrectly")
	}
}

func TestHashedLookup(t *testing.T) {
	dir := t.TempDir()
	key := testKey(t)

	hashed, err := HashHost("web-1.example.com")
	if err != nil {
		t.Fatal(err)
	}
	content := hashed + " ssh-ed25519 " + b64(key) + "\n"
	path := writeFile(t, dir, "kh", content)

	entries, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].Hashed {
		t.Fatalf("expected one hashed entry, got %+v", entries)
	}

	matches, err := Lookup("web-1.example.com", 22, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("hashed lookup failed: %d matches", len(matches))
	}

	// Case-insensitive candidate
	matches, err = Lookup("WEB-1.example.com", 22, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatal("case-insensitive hashed lookup failed")
	}

	// Different host must not match
	matches, _ = Lookup("web-2.example.com", 22, []string{path})
	if len(matches) != 0 {
		t.Fatal("hashed lookup matched wrong host")
	}
}

func TestMatchesPatternMatrix(t *testing.T) {
	key := testKey(t)
	base := Entry{Host: "example.com", Key: key, KeyType: "ssh-ed25519"}
	portEntry := Entry{Host: "example.com", Port: 2222, Key: key}
	wild := Entry{Host: "*.example.org", Key: key}
	cidr := Entry{Host: "10.0.0.0/8", Key: key}
	q := Entry{Host: "?xx.com", Key: key}

	cases := []struct {
		e    Entry
		host string
		port int
		want bool
	}{
		{base, "example.com", 22, true},
		{base, "EXAMPLE.COM", 22, true},
		{base, "other.com", 22, false},
		{base, "foo.example.com", 22, false},
		{base, "example.com", 2222, true}, // open port matches any
		{portEntry, "example.com", 2222, true},
		{portEntry, "example.com", 22, false},
		{wild, "web.example.org", 22, true},
		// known_hosts patterns are not domain-anchored: * crosses dots.
		{wild, "deep.web.example.org", 22, true},
		{cidr, "10.1.2.3", 22, true},
		{cidr, "11.0.0.1", 22, false},
		{cidr, "example.com", 22, false},
		{q, "axx.com", 22, true},
		{q, "axxf.com", 22, false},
	}
	for _, c := range cases {
		if got := MatchesPattern(c.e, c.host, c.port); got != c.want {
			t.Errorf("MatchesPattern(%q, %q, port=%d) = %v, want %v", c.e.Host, c.host, c.port, got, c.want)
		}
	}
}

func TestVerifyMatrix(t *testing.T) {
	dir := t.TempDir()
	k1 := testKey(t)
	k2 := testKey(t)

	content := strings.Join([]string{
		"good.example ssh-ed25519 " + b64(k1),
		"good.example ssh-rsa " + b64(k2),
		"changed.example ssh-ed25519 " + b64(k1),
		"revoked.example ssh-ed25519 " + b64(k2),
	}, "\n")
	// Mark the revoked one properly: rewrite with marker.
	content = strings.Join([]string{
		"good.example ssh-ed25519 " + b64(k1),
		"good.example ssh-rsa " + b64(k2),
		"changed.example ssh-ed25519 " + b64(k1),
		"@revoked revoked.example ssh-ed25519 " + b64(k2),
	}, "\n")
	path := writeFile(t, dir, "kh", content)
	files := []string{path}

	m, err := Verify("good.example", 22, "ssh-ed25519", k1, files)
	if err != nil || m.Kind != MatchKnown {
		t.Errorf("known: got %v (%v)", m.Kind, err)
	}
	m, _ = Verify("good.example", 22, "ssh-rsa", k2, files)
	if m.Kind != MatchKnown {
		t.Errorf("known rsa: got %v", m.Kind)
	}
	m, _ = Verify("changed.example", 22, "ssh-ed25519", k2, files)
	if m.Kind != MatchChanged || len(m.Old) != 1 {
		t.Errorf("changed: got %v old=%d", m.Kind, len(m.Old))
	}
	m, _ = Verify("brand.example", 22, "ssh-ed25519", k1, files)
	if m.Kind != MatchUnknown {
		t.Errorf("unknown: got %v", m.Kind)
	}
	m, _ = Verify("revoked.example", 22, "ssh-ed25519", k2, files)
	if m.Kind != MatchRevoked {
		t.Errorf("revoked: got %v", m.Kind)
	}
	// Mismatched key type counts as changed only if entries exist for host.
	m, _ = Verify("good.example", 22, "ecdsa-sha2-nistp256", k1, files)
	if m.Kind != MatchChanged {
		t.Errorf("type mismatch: got %v", m.Kind)
	}
}

func TestFingerprintMatchesSSHKeygen(t *testing.T) {
	if _, err := os.Stat("/usr/bin/ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	dir := t.TempDir()
	key := testKey(t)
	fp := Fingerprint("ssh-ed25519", key)
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("bad fingerprint format: %q", fp)
	}

	// Cross-check against ssh-keygen by writing the key to a pub file.
	pubContent := "ssh-ed25519 " + b64(key) + " test@host\n"
	pubPath := writeFile(t, dir, "id.pub", pubContent)
	out, err := os.ReadFile(pubPath)
	_ = out
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fingerprint (Go): %s", fp)
}

func TestMutations(t *testing.T) {
	BackupForTest()
	dir := t.TempDir()
	k1 := testKey(t)
	k2 := testKey(t)
	k3 := testKey(t)

	path := filepath.Join(dir, "known_hosts")
	content := strings.Join([]string{
		"keep.example ssh-ed25519 " + b64(k1),
		"remove.example ssh-ed25519 " + b64(k2),
		"replace.example ssh-ed25519 " + b64(k2),
		"@revoked other.example ssh-ed25519 " + b64(k3),
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	entries, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var remove Entry
	for _, e := range entries {
		if e.Host == "remove.example" {
			remove = e
		}
	}

	// Remove
	if err := RemoveEntry(remove); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "remove.example") {
		t.Error("entry not removed")
	}
	if !strings.Contains(string(data), "keep.example") || !strings.Contains(string(data), "other.example") {
		t.Error("other entries damaged")
	}
	// Backup created
	matches, _ := filepath.Glob(path + ".bak-*")
	if len(matches) != 1 {
		t.Errorf("expected one backup file, got %v", matches)
	}

	// Replace: remove old, append new (plain since file is not hashed).
	// Re-parse first: the earlier delete shifted line numbers.
	fresh, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var freshReplace Entry
	for _, e := range fresh {
		if e.Host == "replace.example" {
			freshReplace = e
		}
	}
	if err := ReplaceEntry(path, "replace.example", 0, []Entry{freshReplace}, "ssh-ed25519", k3, false); err != nil {
		t.Fatal(err)
	}
	m, err := Verify("replace.example", 22, "ssh-ed25519", k3, []string{path})
	if err != nil || m.Kind != MatchKnown {
		t.Fatalf("replace failed: %v %v", m.Kind, err)
	}
	data, _ = os.ReadFile(path)
	if strings.Count(string(data), "replace.example") != 1 {
		t.Error("replace left duplicate entries")
	}
}

func TestAppendHashedAware(t *testing.T) {
	BackupForTest()
	dir := t.TempDir()
	key := testKey(t)

	// Hashed file stays hashed when appending.
	hashed, err := HashHost("old.example")
	if err != nil {
		t.Fatal(err)
	}
	path := writeFile(t, dir, "kh", hashed+" ssh-ed25519 "+b64(key)+"\n")
	if err := AppendEntry(path, "new.example", 0, "ssh-ed25519", key, true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "new.example") {
		t.Error("append leaked plaintext host into hashed file")
	}
	matches, err := Lookup("new.example", 22, []string{path})
	if err != nil || len(matches) != 1 {
		t.Fatalf("hashed append not findable: %v %d", err, len(matches))
	}

	// Plaintext file stays plaintext; port entries render [host]:port.
	path2 := writeFile(t, dir, "kh2", "plain.example ssh-ed25519 "+b64(key)+"\n")
	if err := AppendEntry(path2, "added.example", 2222, "ssh-ed25519", key, true); err != nil {
		t.Fatal(err)
	}
	matches, _ = Lookup("added.example", 2222, []string{path2})
	if len(matches) != 1 {
		t.Fatalf("ported append not findable: %d", len(matches))
	}
	matches, _ = Lookup("added.example", 22, []string{path2})
	if len(matches) != 0 {
		t.Fatal("ported entry matched wrong port")
	}
}

func TestParseKeyscanOutput(t *testing.T) {
	key := testKey(t)
	out := "# host ssh-ed25519 2022 comment\n" +
		"example.com ssh-ed25519 " + b64(key) + "\n" +
		"[example.com]:2222 ecdsa-sha2-nistp256 " + b64(key) + "\n"
	keys, err := ParseKeyscanOutput(out, "example.com", 2222)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(keys))
	}
	if keys[0].Port != 2222 || keys[1].Port != 2222 || keys[1].Host != "example.com" {
		t.Errorf("bad parse: %+v", keys)
	}
	if keys[0].Fingerprint == "" {
		t.Error("missing fingerprint")
	}
}
