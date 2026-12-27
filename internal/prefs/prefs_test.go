package prefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolate redirects the settings file to a temp location for one test.
func isolate(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("STUI_SETTINGS", path)
	return path
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := isolate(t)

	p := &Prefs{Editor: "nvim"}
	if err := p.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded := Load()
	if loaded.Editor != "nvim" {
		t.Errorf("expected editor nvim after round-trip, got %q", loaded.Editor)
	}

	// On-disk format must stay plain JSON for easy inspection.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("settings file not written: %v", err)
	}
	if !strings.Contains(string(data), `"editor": "nvim"`) {
		t.Errorf("expected readable JSON with editor field, got: %s", data)
	}
}

func TestLoadMissingFileDefaults(t *testing.T) {
	isolate(t) // path does not exist

	p := Load()
	if p == nil {
		t.Fatal("Load must never return nil")
	}
	if p.Editor != "" {
		t.Errorf("expected default empty editor, got %q", p.Editor)
	}
}

func TestLoadCorruptFileDefaults(t *testing.T) {
	path := isolate(t)
	if err := os.WriteFile(path, []byte("{not json!!"), 0644); err != nil {
		t.Fatal(err)
	}

	p := Load()
	if p == nil || p.Editor != "" {
		t.Errorf("expected defaults on corrupt file, got %+v", p)
	}
}

func TestSaveAtomicNoTempLeftBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	t.Setenv("STUI_SETTINGS", path)

	p := &Prefs{Editor: "vim"}
	if err := p.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	// Second save overwrites cleanly.
	p.Editor = "nano"
	if err := p.Save(); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("expected only settings.json left after atomic saves, got %v", names)
	}

	if Load().Editor != "nano" {
		t.Errorf("expected nano after overwrite, got %q", Load().Editor)
	}
}

func TestSaveCreatesConfigDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stui", "settings.json") // stui/ does not exist yet
	t.Setenv("STUI_SETTINGS", path)

	if err := (&Prefs{Editor: "vi"}).Save(); err != nil {
		t.Fatalf("Save into missing dir failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("settings file missing: %v", err)
	}
}

func TestPathEnvOverride(t *testing.T) {
	t.Setenv("STUI_SETTINGS", "/tmp/custom-settings.json")
	if got := Path(); got != "/tmp/custom-settings.json" {
		t.Errorf("expected env override path, got %q", got)
	}
}

func TestPathDefaultUnderConfigDir(t *testing.T) {
	t.Setenv("STUI_SETTINGS", "")
	got := Path()
	if !strings.Contains(got, filepath.Join("stui", "settings.json")) {
		t.Errorf("expected <configdir>/stui/settings.json, got %q", got)
	}
}
