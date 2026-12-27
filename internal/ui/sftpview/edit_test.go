package sftpview

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/prefs"
)

// errExitStatus produces a real *exec.ExitError the way cmd.Run does for a
// non-zero exit, so finishEdit's status extraction is exercised faithfully.
func errExitStatus(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("/bin/sh", "-c", "exit 3").Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("failed to produce exit-status-3 error: %v", err)
	}
	return err
}

// editTestEnv builds a model whose remote pane shows remoteDir, with the
// settings file redirected to a temp location and PATH faked.
func editTestEnv(t *testing.T, bins ...string) (Model, string, *prefs.Prefs) {
	t.Helper()
	client, cleanup := setupTestSFTPServer(t)
	t.Cleanup(cleanup)

	dir := t.TempDir()
	binDir := t.TempDir()
	for _, b := range bins {
		p := filepath.Join(binDir, b)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	t.Setenv("STUI_SETTINGS", filepath.Join(dir, "settings.json"))

	remoteDir := t.TempDir()
	mustWrite(t, filepath.Join(remoteDir, "doc.txt"), "hello edit")

	m := New(client, "test-host", t.TempDir(), remoteDir, 100, 30)
	p := &prefs.Prefs{}
	m.SetPrefs(p)
	m.activePane = PaneRemote
	return m, remoteDir, p
}

func TestEditOnDirectoryToasts(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "vi")
	if err := os.MkdirAll(filepath.Join(remoteDir, "adir"), 0755); err != nil {
		t.Fatal(err)
	}

	m = loadInto(t, m, PaneRemote, remoteDir)
	for i, it := range m.remotePane.Items {
		if it.Name == "adir" {
			m.remotePane.Cursor = i
		}
	}

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd != nil {
		t.Error("expected no command when editing a directory")
	}
	if !m.toastIsError {
		t.Errorf("expected error toast for directory edit, got %q", m.toastMsg)
	}
}

func TestEditWithoutEditorConfigOpensPicker(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "nvim", "nano")

	m = loadInto(t, m, PaneRemote, remoteDir)
	for i, it := range m.remotePane.Items {
		if it.Name == "doc.txt" {
			m.remotePane.Cursor = i
		}
	}

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd != nil {
		t.Error("expected no immediate edit command before picking an editor")
	}
	if m.modal != ModalEditorPick {
		t.Fatalf("expected editor picker modal, got %v", m.modal)
	}
	if len(m.editorChoices) != 2 {
		t.Fatalf("expected nvim and nano offered, got %d", len(m.editorChoices))
	}
	if m.pendingEdit == "" {
		t.Error("expected pending edit path to be remembered")
	}

	// The picker must render without panicking and show the candidates.
	view := m.View()
	if !strings.Contains(view, "Choose Editor") {
		t.Errorf("expected picker title in view")
	}
	if !strings.Contains(view, "neovim") {
		t.Errorf("expected editor candidates in view")
	}

	// Esc aborts the edit.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if m.modal != ModalNone {
		t.Errorf("expected picker to close on Esc")
	}
	if m.pendingEdit != "" {
		t.Errorf("expected pending edit cleared on Esc")
	}
}

func TestEditSavedEditorIsReused(t *testing.T) {
	m, remoteDir, p := editTestEnv(t, "nvim", "nano")
	p.Editor = "nano" // saved preference skips the picker

	m = loadInto(t, m, PaneRemote, remoteDir)
	for i, it := range m.remotePane.Items {
		if it.Name == "doc.txt" {
			m.remotePane.Cursor = i
		}
	}

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd == nil {
		t.Fatal("expected a prepare command with a saved editor")
	}
	if m.modal != ModalNone {
		t.Errorf("picker should not open with a saved editor")
	}

	msg, ok := cmd().(editPreparedMsg)
	if !ok {
		t.Fatalf("expected editPreparedMsg, got %T", cmd())
	}
	if msg.err != nil {
		t.Fatalf("prepare failed: %v", msg.err)
	}
	defer os.RemoveAll(msg.dir)

	data, err := os.ReadFile(msg.localPath)
	if err != nil || string(data) != "hello edit" {
		t.Errorf("expected downloaded copy %q, got %q (err=%v)", "hello edit", data, err)
	}
	if msg.remotePath != filepath.Join(remoteDir, "doc.txt") {
		t.Errorf("unexpected remote path %q", msg.remotePath)
	}
}

func TestEditorPickSavesPreferenceAndContinues(t *testing.T) {
	m, remoteDir, p := editTestEnv(t, "nvim", "nano")

	m = loadInto(t, m, PaneRemote, remoteDir)
	for i, it := range m.remotePane.Items {
		if it.Name == "doc.txt" {
			m.remotePane.Cursor = i
		}
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if m.modal != ModalEditorPick {
		t.Fatalf("expected picker, got %v", m.modal)
	}

	// Move to "nano" and confirm.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if p.Editor != "nano" {
		t.Errorf("expected nano persisted, got %q", p.Editor)
	}
	reloaded := prefs.Load()
	if reloaded.Editor != "nano" {
		t.Errorf("expected nano on disk, got %q", reloaded.Editor)
	}
	if cmd == nil {
		t.Fatal("expected the deferred edit to start after picking")
	}
	msg, ok := cmd().(editPreparedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("expected successful editPreparedMsg, got %+v", msg)
	}
	os.RemoveAll(msg.dir)
}

// TestFinishEditUnchangedNoUpload checks that a clean editor exit with an
// untouched file uploads nothing and cleans up the temp copy.
func TestFinishEditUnchangedNoUpload(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "vi")

	dir := t.TempDir()
	local := filepath.Join(dir, "doc.txt")
	mustWrite(t, local, "hello edit")
	fi, err := os.Stat(filepath.Join(remoteDir, "doc.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(local, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}

	m2, cmd := m.finishEdit(editFinishedMsg{
		remotePath: filepath.Join(remoteDir, "doc.txt"),
		localPath:  local,
		dir:        dir,
		origSize:   fi.Size(),
		origMod:    fi.ModTime(),
	})
	if cmd != nil {
		t.Errorf("expected no follow-up command for an unchanged file")
	}
	if m2.toastIsError || m2.toastMsg == "" {
		t.Errorf("expected a non-error toast, got %q (err=%v)", m2.toastMsg, m2.toastIsError)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("temp copy should be removed when unchanged")
	}
	if m2.editDir != "" {
		t.Errorf("editDir should be cleared")
	}
}

// TestFinishEditChangedUploads checks the changed-file round trip.
func TestFinishEditChangedUploads(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "vi")

	dir := t.TempDir()
	local := filepath.Join(dir, "doc.txt")
	mustWrite(t, local, "hello EDITED")

	m, cmd := m.finishEdit(editFinishedMsg{
		remotePath: filepath.Join(remoteDir, "doc.txt"),
		localPath:  local,
		dir:        dir,
		origSize:   10, // differs from the edited content size
		origMod:    time.Now(),
	})
	msg := cmd()
	if up, ok := msg.(editUploadedMsg); !ok {
		t.Fatalf("expected editUploadedMsg, got %T (%+v)", msg, msg)
	} else if up.remotePath != filepath.Join(remoteDir, "doc.txt") {
		t.Errorf("unexpected remote path %q", up.remotePath)
	}

	data, err := os.ReadFile(filepath.Join(remoteDir, "doc.txt"))
	if err != nil || string(data) != "hello EDITED" {
		t.Errorf("expected remote file updated to %q, got %q (err=%v)", "hello EDITED", data, err)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("temp copy should be removed after successful upload")
	}
	// No leftover temp remote file.
	if _, err := os.Stat(filepath.Join(remoteDir, "doc.txt.stui-edit-tmp")); !os.IsNotExist(err) {
		t.Errorf("temp remote file should be renamed away")
	}
}

// TestFinishEditEditorFailureKeepsTemp checks that a non-zero editor exit
// preserves the temp copy and toasts the location.
func TestFinishEditEditorFailureKeepsTemp(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "vi")

	dir := t.TempDir()
	local := filepath.Join(dir, "doc.txt")
	mustWrite(t, local, "partial work")

	m, cmd := m.finishEdit(editFinishedMsg{
		remotePath: filepath.Join(remoteDir, "doc.txt"),
		localPath:  local,
		dir:        dir,
		exitErr:    errExitStatus(t, 3),
	})
	if cmd != nil {
		t.Error("expected no follow-up command on editor failure")
	}
	if !m.toastIsError {
		t.Errorf("expected error toast, got %q", m.toastMsg)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "partial work" {
		t.Errorf("temp copy must be preserved on editor failure: %q (err=%v)", data, err)
	}
	// Remote untouched.
	data, _ := os.ReadFile(filepath.Join(remoteDir, "doc.txt"))
	if string(data) != "hello edit" {
		t.Errorf("remote file must not be uploaded on editor failure, got %q", data)
	}
}

// TestFinishEditVanishedRemote warns and keeps the temp copy.
func TestFinishEditVanishedRemote(t *testing.T) {
	m, remoteDir, _ := editTestEnv(t, "vi")

	dir := t.TempDir()
	local := filepath.Join(dir, "doc.txt")
	mustWrite(t, local, "hello EDITED")
	// Remote file never created (or already deleted) → NotFound on stat.

	m, cmd := m.finishEdit(editFinishedMsg{
		remotePath: filepath.Join(remoteDir, "gone.txt"),
		localPath:  local,
		dir:        dir,
		origSize:   5,
		origMod:    time.Now(),
	})
	msg, ok := cmd().(ShowToastMsg)
	if !ok {
		t.Fatalf("expected ShowToastMsg, got %T", msg)
	}
	if !msg.IsError {
		t.Errorf("expected an error toast for vanished remote file")
	}
	if _, err := os.Stat(local); err != nil {
		t.Errorf("temp copy should be kept when remote vanished: %v", err)
	}
}
