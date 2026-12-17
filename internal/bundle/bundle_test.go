package bundle

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFindBundleDefault(t *testing.T) {
	b, err := Find()
	if err != nil {
		t.Fatalf("Find() failed: %v", err)
	}
	if err := b.ValidateSystem(); err != nil {
		t.Fatalf("system validation failed: %v", err)
	}

	for _, name := range RequiredBinaries {
		p, err := b.BinaryPath(name)
		if err != nil {
			t.Errorf("BinaryPath(%s) failed: %v", name, err)
		}
		if !filepath.IsAbs(p) {
			t.Errorf("BinaryPath(%s) = %s; expected absolute path", name, p)
		}
	}

	// Helpers and license files are only guaranteed for a full custom
	// bundle. A resolved system OpenSSH (Homebrew, macOS) ships neither
	// the full helper set nor the license layout, so stop here for those.
	if err := b.Validate(); err != nil {
		t.Logf("resolved OpenSSH is a system installation, not a full bundle: %v", err)
		return
	}

	for _, name := range RequiredHelpers {
		p, err := b.HelperPath(name)
		if err != nil {
			t.Errorf("HelperPath(%s) failed: %v", name, err)
		}
		if !filepath.IsAbs(p) {
			t.Errorf("HelperPath(%s) = %s; expected absolute path", name, p)
		}
	}

	for _, name := range RequiredLicenses {
		p, err := b.LicensePath(name)
		if err != nil {
			t.Errorf("LicensePath(%s) failed: %v", name, err)
		}
		if !filepath.IsAbs(p) {
			t.Errorf("LicensePath(%s) = %s; expected absolute path", name, p)
		}
	}
}

func TestSTUIHomeOverride(t *testing.T) {
	origHome := os.Getenv("STUI_HOME")
	defer os.Setenv("STUI_HOME", origHome)

	// Create temporary fake bundle
	tmpDir, err := os.MkdirTemp("", "stui-bundle-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	binDir := filepath.Join(tmpDir, "bin")
	libexecDir := filepath.Join(tmpDir, "libexec")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libexecDir, 0755); err != nil {
		t.Fatal(err)
	}

	for _, bin := range RequiredBinaries {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, helper := range RequiredHelpers {
		if err := os.WriteFile(filepath.Join(libexecDir, helper), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	licensesDir := filepath.Join(tmpDir, "share", "licenses")
	if err := os.MkdirAll(licensesDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, lic := range RequiredLicenses {
		if err := os.WriteFile(filepath.Join(licensesDir, lic), []byte("license"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	os.Setenv("STUI_HOME", tmpDir)
	b, err := Find()
	if err != nil {
		t.Fatalf("Find() with STUI_HOME failed: %v", err)
	}
	if b.Root() != tmpDir {
		t.Errorf("b.Root() = %q, expected %q", b.Root(), tmpDir)
	}

	skHelper, err := b.SKHelperPath()
	if err != nil {
		t.Fatalf("SKHelperPath() failed: %v", err)
	}
	expectedHelper := filepath.Join(tmpDir, "libexec", "ssh-sk-helper")
	if skHelper != expectedHelper {
		t.Errorf("SKHelperPath() = %q, expected %q", skHelper, expectedHelper)
	}

	env, err := b.Env([]string{"FOO=bar", "SSH_SK_HELPER=old"})
	if err != nil {
		t.Fatalf("Env() failed: %v", err)
	}
	found := false
	for _, e := range env {
		if e == "SSH_SK_HELPER="+expectedHelper {
			found = true
		}
		if e == "SSH_SK_HELPER=old" {
			t.Errorf("old SSH_SK_HELPER not replaced")
		}
	}
	if !found {
		t.Errorf("SSH_SK_HELPER not found in env: %v", env)
	}
}

func TestExecuteBundledSSH(t *testing.T) {
	b, err := Find()
	if err != nil {
		t.Skipf("Bundled OpenSSH not found, skipping execution test: %v", err)
	}

	cmd, err := b.Command("ssh", "-V")
	if err != nil {
		t.Fatalf("Command('ssh', '-V') failed: %v", err)
	}

	// ssh -V writes to stderr. Version strings are intentionally not
	// asserted: the version depends on which OpenSSH installation is
	// resolved (bundled, Homebrew, or system).
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh -V failed: %v (output: %s)", err, string(out))
	}

	if len(out) == 0 {
		t.Error("Expected non-empty version output from ssh -V")
	}
}

func TestRelocatedBundleExecution(t *testing.T) {
	origBundle, err := Find()
	if err != nil {
		t.Skipf("Original bundle not found: %v", err)
	}
	if err := origBundle.Validate(); err != nil {
		t.Skipf("Relocation only applies to full custom bundles; resolved OpenSSH is a system installation: %v", err)
	}

	tmpDir, err := os.MkdirTemp("", "stui-relocated-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	targetDir := filepath.Join(tmpDir, "custom-ssh")
	// Copy original bundle directory
	copyCmd := exec.Command("cp", "-R", origBundle.Root(), targetDir)
	if out, err := copyCmd.CombinedOutput(); err != nil {
		t.Fatalf("Failed to copy bundle: %v (output: %s)", err, string(out))
	}

	relocated := New(targetDir)
	if err := relocated.Validate(); err != nil {
		t.Fatalf("Relocated bundle failed validation: %v", err)
	}

	cmd, err := relocated.Command("ssh", "-V")
	if err != nil {
		t.Fatalf("relocated.Command failed: %v", err)
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Relocated ssh -V failed: %v (output: %s)", err, string(out))
	}

	if len(out) == 0 {
		t.Error("Expected non-empty version output from relocated ssh -V")
	}
}

func TestHomebrewLayoutCandidateDiscovery(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "stui-brew-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Simulate Homebrew Cellar:
	// <prefix>/bin/stui
	// <prefix>/libexec/openssh/{bin,libexec,share/licenses}
	prefixDir := filepath.Join(tmpDir, "Cellar", "stui", "0.1.0")
	binDir := filepath.Join(prefixDir, "bin")
	brewLibexecDir := filepath.Join(prefixDir, "libexec", "openssh")
	brewBinDir := filepath.Join(brewLibexecDir, "bin")
	brewHelperDir := filepath.Join(brewLibexecDir, "libexec")
	brewLicDir := filepath.Join(brewLibexecDir, "share", "licenses")

	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brewBinDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brewHelperDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brewLicDir, 0755); err != nil {
		t.Fatal(err)
	}

	for _, bin := range RequiredBinaries {
		if err := os.WriteFile(filepath.Join(brewBinDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, helper := range RequiredHelpers {
		if err := os.WriteFile(filepath.Join(brewHelperDir, helper), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, lic := range RequiredLicenses {
		if err := os.WriteFile(filepath.Join(brewLicDir, lic), []byte("license"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Create a dummy executable
	fakeExe := filepath.Join(binDir, "stui")
	if err := os.WriteFile(fakeExe, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	// Verify that New pointing to brewLibexecDir validates correctly
	brewBundle := New(brewLibexecDir)
	if err := brewBundle.Validate(); err != nil {
		t.Fatalf("Homebrew bundle validation failed: %v", err)
	}
}
