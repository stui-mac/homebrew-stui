package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}
	return path
}

// StuiRestore is parsed into HostEntry.RestoreCommand during resolution.
func TestResolveHostEntry_ParsesStuiRestore(t *testing.T) {
	cfgPath := writeConfigFile(t, `
Host web-1
    HostName 203.0.113.10
    IgnoreUnknown StuiRestore
    StuiRestore tmux attach || tmux new -A -s main
`)
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	var entry *HostEntry
	for i := range hosts {
		if hosts[i].Alias == "web-1" {
			entry = &hosts[i]
		}
	}
	if entry == nil {
		t.Fatal("web-1 not found in host list")
	}
	if entry.RestoreCommand != "tmux attach || tmux new -A -s main" {
		t.Errorf("RestoreCommand = %q, want %q", entry.RestoreCommand, "tmux attach || tmux new -A -s main")
	}
}

// Hosts without StuiRestore get an empty RestoreCommand.
func TestResolveHostEntry_NoRestoreCommand(t *testing.T) {
	cfgPath := writeConfigFile(t, `
Host plain
    HostName 192.0.2.1
`)
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	for _, h := range hosts {
		if h.Alias == "plain" && h.RestoreCommand != "" {
			t.Errorf("expected empty RestoreCommand for plain host, got %q", h.RestoreCommand)
		}
	}
}

// Saving a host with a restore command round-trips through the file, and the
// block guards the stui-specific directives with IgnoreUnknown.
func TestSaveHostEntry_RoundTripsRestoreCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	entry := HostEntry{
		Alias:          "web-1",
		HostName:       "203.0.113.10",
		RestoreCommand: "tmux new -A -s main",
	}
	if _, err := SaveHostEntry(path, entry, ""); err != nil {
		t.Fatalf("SaveHostEntry failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading saved config: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "StuiRestore tmux new -A -s main") {
		t.Errorf("saved config missing StuiRestore line:\n%s", content)
	}
	if !strings.Contains(content, "IgnoreUnknown StuiForward StuiRestore") {
		t.Errorf("saved config missing combined IgnoreUnknown guard:\n%s", content)
	}

	// Round-trip: reload and verify the command survives.
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	for _, h := range hosts {
		if h.Alias == "web-1" {
			if h.RestoreCommand != "tmux new -A -s main" {
				t.Errorf("round-tripped RestoreCommand = %q", h.RestoreCommand)
			}
			return
		}
	}
	t.Fatal("web-1 missing after round-trip")
}

// An empty StuiRestore directive is a lint warning.
func TestLintContent_EmptyStuiRestore(t *testing.T) {
	warnings := LintContent("Host web-1\n    StuiRestore\n", "test")
	found := false
	for _, w := range warnings {
		if w.Directive == RestoreDirective {
			found = true
		}
	}
	if !found {
		t.Errorf("expected lint warning for empty StuiRestore, got %+v", warnings)
	}

	// A populated directive is fine.
	warnings = LintContent("Host web-1\n    StuiRestore tmux attach\n", "test")
	for _, w := range warnings {
		if w.Directive == RestoreDirective {
			t.Errorf("unexpected lint warning for populated StuiRestore: %+v", w)
		}
	}
}

func TestParseRestoreCommand(t *testing.T) {
	if got := ParseRestoreCommand([]string{"  cmd here  ", ""}); got != "cmd here" {
		t.Errorf("ParseRestoreCommand = %q", got)
	}
	if got := ParseRestoreCommand([]string{"", "  "}); got != "" {
		t.Errorf("ParseRestoreCommand(empty) = %q", got)
	}
	if got := ParseRestoreCommand(nil); got != "" {
		t.Errorf("ParseRestoreCommand(nil) = %q", got)
	}
}
