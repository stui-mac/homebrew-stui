package prefs

import (
	"os"
	"os/exec"
	"strings"
)

// Editor describes a terminal editor stui can hand files to. Detection is a
// cheap exec.LookPath probe; no editor is ever executed during discovery.
type Editor struct {
	// ID is the stable identifier persisted in settings (e.g. "nvim").
	ID string
	// Label is the human-readable name shown in the editor picker.
	Label string
	// Binaries lists the PATH binaries that identify this editor.
	Binaries []string
	// Args are inserted before the file argument in the launch command
	// (e.g. ["-nw"] for emacs terminal mode).
	Args []string
}

// knownEditors is the probe order for common terminal editors.
var knownEditors = []Editor{
	{ID: "vim", Label: "vim", Binaries: []string{"vim"}},
	{ID: "nvim", Label: "neovim (nvim)", Binaries: []string{"nvim"}},
	{ID: "nano", Label: "nano", Binaries: []string{"nano"}},
	{ID: "emacs", Label: "emacs (terminal)", Binaries: []string{"emacs"}, Args: []string{"-nw"}},
	{ID: "vi", Label: "vi", Binaries: []string{"vi"}},
}

// Detect probes PATH for known editors, preserving the probe order. Only
// editors whose binary is actually installed are returned.
func Detect() []Editor {
	var found []Editor
	for _, ed := range knownEditors {
		if editorAvailable(ed) {
			found = append(found, ed)
		}
	}
	return append(found, envEditors()...)
}

// EnvEditorIDs are the synthetic IDs used for $VISUAL/$EDITOR candidates.
const (
	EnvVisualID = "env-visual"
	EnvEditorID = "env-editor"
)

// envEditors returns candidates derived from the $VISUAL and $EDITOR
// environment variables (e.g. "code -w"). They are offered in the picker but
// never auto-selected: the preference flow is explicitly opt-in. Each
// candidate must resolve to an installed binary to be listed.
func envEditors() []Editor {
	var out []Editor
	add := func(id, label, envName string) {
		raw := strings.TrimSpace(os.Getenv(envName))
		if raw == "" {
			return
		}
		fields := strings.Fields(raw)
		bin := fields[0]
		if _, err := exec.LookPath(bin); err != nil {
			return
		}
		out = append(out, Editor{
			ID:       id,
			Label:    label + " ($" + envName + ")",
			Binaries: fields[:1],
			Args:     fields[1:],
		})
	}
	add(EnvVisualID, "custom", "VISUAL")
	add(EnvEditorID, "custom", "EDITOR")
	return out
}

// editorAvailable reports whether any of the editor's binaries is on PATH.
func editorAvailable(ed Editor) bool {
	for _, bin := range ed.Binaries {
		if _, err := exec.LookPath(bin); err == nil {
			return true
		}
	}
	return false
}

// FindEditor returns the editor with the given ID from a detected list.
func FindEditor(id string, detected []Editor) (Editor, bool) {
	for _, ed := range detected {
		if ed.ID == id {
			return ed, true
		}
	}
	return Editor{}, false
}

// Resolve picks the editor to launch for a saved preference. When the saved
// ID is missing from the detected list (uninstalled since last run), the
// first detected editor is returned and fallback is true so the caller can
// toast a notice. fallback is false when detected is empty (nothing usable).
func Resolve(saved string, detected []Editor) (ed Editor, fallback bool) {
	if saved != "" {
		if found, ok := FindEditor(saved, detected); ok {
			return found, false
		}
	}
	if len(detected) > 0 {
		return detected[0], saved != ""
	}
	return Editor{}, false
}

// Command builds the full argv to launch this editor on a file: the binary,
// its fixed args (e.g. "-nw"), and the file path last.
func (e Editor) Command(filePath string) []string {
	argv := make([]string, 0, len(e.Binaries)+len(e.Args)+1)
	argv = append(argv, e.Binaries[0])
	argv = append(argv, e.Args...)
	argv = append(argv, filePath)
	return argv
}
