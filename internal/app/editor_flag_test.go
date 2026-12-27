package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolatedSettings redirects the prefs store to a temp file for one test.
func isolatedSettings(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("STUI_SETTINGS", path)
	return path
}

func TestApp_EditorFlagOverridesSavedPreference(t *testing.T) {
	path := isolatedSettings(t)

	// A previously saved preference that must be replaced.
	if err := os.WriteFile(path, []byte(`{"editor": "vim"}`), 0644); err != nil {
		t.Fatal(err)
	}

	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Editor: "nano"})
	defer func() { _ = app.Shutdown() }()

	if app.Prefs == nil || app.Prefs.Editor != "nano" {
		t.Fatalf("expected in-memory editor override to nano, got %+v", app.Prefs)
	}

	// The override must be persisted immediately.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("settings file not written: %v", err)
	}
	if !strings.Contains(string(data), `"editor": "nano"`) {
		t.Errorf("expected nano persisted to disk, got %s", data)
	}
	if strings.Contains(string(data), `"vim"`) {
		t.Errorf("expected previous editor replaced, got %s", data)
	}
}

func TestApp_NoEditorFlagKeepsSavedPreference(t *testing.T) {
	path := isolatedSettings(t)
	if err := os.WriteFile(path, []byte(`{"editor": "vim"}`), 0644); err != nil {
		t.Fatal(err)
	}

	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	if app.Prefs == nil || app.Prefs.Editor != "vim" {
		t.Errorf("expected saved editor vim to survive, got %+v", app.Prefs)
	}
}

func TestApp_EditorFlagUnknownStillStored(t *testing.T) {
	isolatedSettings(t)

	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Editor: "not-an-editor"})
	defer func() { _ = app.Shutdown() }()

	if app.Prefs == nil || app.Prefs.Editor != "not-an-editor" {
		t.Fatalf("expected the unknown editor to still be stored, got %+v", app.Prefs)
	}
	// The user gets told it was not found on PATH.
	if !strings.Contains(app.startupToast, "not found on PATH") {
		t.Errorf("expected a not-found startup toast, got %q", app.startupToast)
	}
}
