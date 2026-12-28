// Package prefs implements stui's user settings store.
//
// Settings persist as JSON in the user's config directory
// (<configdir>/stui/settings.json) for easy inspection. The file location can
// be overridden with the STUI_SETTINGS environment variable, mirroring the
// STUI_HOME convention used elsewhere in stui.
//
// Loading never fails the app: a missing or malformed file yields defaults.
// The intended usage is a single load at startup held by the app model, with
// saves on change — no locking is needed for that single-writer pattern.
package prefs

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// appName is the subdirectory under the OS config dir holding settings.
const appName = "stui"

// settingsFileName is the JSON file name inside the config directory.
const settingsFileName = "settings.json"

// Prefs holds the user's persisted settings. The struct is intentionally open
// for future settings (theme, confirm-on-delete, ...); new fields should use
// omitempty so existing files stay readable.
type Prefs struct {
	// Editor is the preferred terminal editor's ID (see editor.go), e.g. "nvim".
	Editor string `json:"editor,omitempty"`
	// SSHConfigPath is the SSH config file stui should use, set via the
	// -config/-c flag. Empty means sshconfig.DefaultConfigPath().
	SSHConfigPath string `json:"sshConfigPath,omitempty"`
}

// Path returns the settings file location. STUI_SETTINGS wins when set;
// otherwise <os config dir>/stui/settings.json is used, falling back to
// ~/.config/stui/settings.json when the OS config dir cannot be determined.
func Path() string {
	if override := os.Getenv("STUI_SETTINGS"); override != "" {
		return override
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, appName, settingsFileName)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return settingsFileName
	}
	return filepath.Join(home, ".config", appName, settingsFileName)
}

// Load reads the settings file, returning defaults on any problem. A missing
// or malformed file is logged and treated as empty prefs — stui must never
// crash because its settings file is broken.
func Load() *Prefs {
	p := &Prefs{}
	data, err := os.ReadFile(Path())
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[prefs] could not read settings from %s: %v (using defaults)", Path(), err)
		}
		return p
	}
	if err := json.Unmarshal(data, p); err != nil {
		log.Printf("[prefs] malformed settings in %s: %v (using defaults)", Path(), err)
		return &Prefs{}
	}
	return p
}

// Save writes the settings atomically: the JSON is written to a temporary
// file next to the target and then renamed over it, so a crash mid-write
// cannot leave a half-written settings file behind.
func (p *Prefs) Save() error {
	target := Path()
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}

	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(target), settingsFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("write temp settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp settings file: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename settings into place: %w", err)
	}
	return nil
}
