package app

import (
	"os"
	"strings"
	"testing"
)

func TestApp_ConfigFlagOverridesSavedPreference(t *testing.T) {
	path := isolatedSettings(t)

	// A previously saved preference that must be replaced.
	if err := os.WriteFile(path, []byte(`{"sshConfigPath": "/old/config"}`), 0644); err != nil {
		t.Fatal(err)
	}

	newPath := createTestSSHConfig(t)
	app := New(AppConfig{SSHConfigPath: newPath})
	defer func() { _ = app.Shutdown() }()

	if app.Config.ConfigPath != newPath {
		t.Fatalf("expected config path %q from -config flag, got %q", newPath, app.Config.ConfigPath)
	}
	if app.Prefs == nil || app.Prefs.SSHConfigPath != newPath {
		t.Fatalf("expected in-memory sshConfigPath override, got %+v", app.Prefs)
	}

	// The override must be persisted immediately.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("settings file not written: %v", err)
	}
	if !strings.Contains(string(data), `"sshConfigPath"`) || !strings.Contains(string(data), newPath) {
		t.Errorf("expected sshConfigPath persisted to disk, got %s", data)
	}
	if strings.Contains(string(data), "/old/config") {
		t.Errorf("expected previous config path replaced, got %s", data)
	}
}

func TestApp_NoConfigFlagUsesSavedPreference(t *testing.T) {
	path := isolatedSettings(t)
	cfgPath := createTestSSHConfig(t)
	if err := os.WriteFile(path, []byte(`{"sshConfigPath": "`+cfgPath+`"}`), 0644); err != nil {
		t.Fatal(err)
	}

	app := New(AppConfig{})
	defer func() { _ = app.Shutdown() }()

	if app.Config.ConfigPath != cfgPath {
		t.Errorf("expected saved config path %q to be used, got %q", cfgPath, app.Config.ConfigPath)
	}
}

func TestApp_ExplicitConfigPathWinsOverSavedPreference(t *testing.T) {
	isolatedSettings(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // keep the default path out of the way

	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, SSHConfigPath: "/flag/config"})
	defer func() { _ = app.Shutdown() }()

	// The flag is still persisted as the preference for future runs.
	if app.Prefs == nil || app.Prefs.SSHConfigPath != "/flag/config" {
		t.Errorf("expected flag persisted as preference, got %+v", app.Prefs)
	}
}
