package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain_UsesFixedBundlePath(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "stui")
	build := exec.Command("go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build stui: %v (output: %s)", err, out)
	}

	cmd := exec.Command(binary, "--debug", "--version")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "STUI_HOME=/some/other/bundle")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run stui: %v (output: %s)", err, out)
	}
	log, err := os.ReadFile(filepath.Join(dir, "stui-debug.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `bundlePath="./build/openssh/"`) {
		t.Errorf("expected fixed bundle path in debug log, got %s", log)
	}

	help := exec.Command(binary, "--help")
	out, _ := help.CombinedOutput()
	if strings.Contains(string(out), "-bundle") || strings.Contains(string(out), "-b ") {
		t.Errorf("bundle flags should not be exposed: %s", out)
	}
}

func TestMain_VersionFlag(t *testing.T) {
	cmd := exec.Command("go", "run", ".", "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("failed to run stui --version: %v (output: %s)", err, string(out))
	}

	if !strings.Contains(string(out), "stui v0.1.0") {
		t.Errorf("expected version output to contain 'stui v0.1.0', got %q", string(out))
	}
}

func TestMain_AskpassHelpInvocation(t *testing.T) {
	cmd := exec.Command("go", "run", ".", "__askpass")
	cmd.Env = append(os.Environ(), "STUI_ASKPASS_SOCK=/tmp/nonexistent-stui.sock")
	out, _ := cmd.CombinedOutput()

	// Should attempt to run askpass helper and fail with socket dial error / non-zero exit
	if len(out) > 0 && strings.Contains(string(out), "stui - Custom SSH/SFTP Client") {
		t.Errorf("unexpected fallback to root app view when askpass argument provided")
	}
}
