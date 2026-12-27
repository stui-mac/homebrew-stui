package sftpview

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// copyTestModel builds a model on a mock SFTP server with a local dir tree:
// localDir/{a.txt, c.txt, d1/{f1.txt, d2/{f2.txt}}, dest/}
func copyTestModel(t *testing.T) (Model, string, string, func()) {
	t.Helper()
	client, cleanup := setupTestSFTPServer(t)

	localDir := t.TempDir()
	remoteDir := t.TempDir()

	mustWrite(t, filepath.Join(localDir, "a.txt"), "a")
	mustWrite(t, filepath.Join(localDir, "c.txt"), "c")
	mustWrite(t, filepath.Join(localDir, "d1", "f1.txt"), "f1")
	mustWrite(t, filepath.Join(localDir, "d1", "d2", "f2.txt"), "f2")
	if err := os.MkdirAll(filepath.Join(localDir, "dest"), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(remoteDir, "r.txt"), "r")
	if err := os.MkdirAll(filepath.Join(remoteDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}

	m := New(client, "test-host", localDir, remoteDir, 100, 30)
	return m, localDir, remoteDir, cleanup
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// loadInto loads dirPath into the pane's listing synchronously.
func loadInto(t *testing.T, m Model, pane PaneType, dirPath string) Model {
	t.Helper()
	var items []FileItem
	var err error
	if pane == PaneLocal {
		items, err = readLocalDir(dirPath)
	} else {
		items, err = readRemoteDir(m.client, dirPath)
	}
	if err != nil {
		t.Fatalf("load %s: %v", dirPath, err)
	}
	m2, _ := m.Update(DirLoadedMsg{Pane: pane, Path: dirPath, Items: items})
	return m2
}

// moveCursorTo puts the cursor on the named item and returns the model.
func moveCursorTo(t *testing.T, m Model, name string) Model {
	t.Helper()
	for i, it := range m.localPane.Items {
		if it.Name == name && !it.IsParent {
			m.localPane.Cursor = i
			return m
		}
	}
	t.Fatalf("item %q not found in listing", name)
	return m
}

func key(m Model, k tea.KeyType) (Model, tea.Cmd) {
	return m.Update(tea.KeyMsg{Type: k})
}

// runOp executes the command returned by c/v and returns the resulting
// FileOpDoneMsg.
func runOp(t *testing.T, cmd tea.Cmd) FileOpDoneMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a command from the operation")
	}
	msg, ok := cmd().(FileOpDoneMsg)
	if !ok {
		t.Fatalf("expected FileOpDoneMsg, got %T", cmd())
	}
	return msg
}

func TestCopyLocalFileIntoSubdir(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "a.txt")
	m, _ = key(m, tea.KeySpace) // mark a.txt
	m = moveCursorTo(t, m, "dest")
	m, _ = key(m, tea.KeyEnter) // navigate into dest/
	sub := filepath.Join(localDir, "dest")
	m = loadInto(t, m, PaneLocal, sub)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	msg := runOp(t, cmd)
	if msg.Err != nil {
		t.Fatalf("copy failed: %v", msg.Err)
	}

	// Original stays, copy exists in dest/.
	if _, err := os.Stat(filepath.Join(localDir, "a.txt")); err != nil {
		t.Errorf("original a.txt should remain after copy: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(sub, "a.txt"))
	if err != nil || string(data) != "a" {
		t.Errorf("expected copy at dest/a.txt, got %q (err=%v)", data, err)
	}
}

func TestMoveLocalFileIntoSubdir(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "a.txt")
	m, _ = key(m, tea.KeySpace)
	m = moveCursorTo(t, m, "dest")
	m, _ = key(m, tea.KeyEnter)
	sub := filepath.Join(localDir, "dest")
	m = loadInto(t, m, PaneLocal, sub)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	msg := runOp(t, cmd)
	if msg.Err != nil {
		t.Fatalf("move failed: %v", msg.Err)
	}

	if _, err := os.Stat(filepath.Join(localDir, "a.txt")); !os.IsNotExist(err) {
		t.Errorf("original a.txt should be gone after move")
	}
	if _, err := os.Stat(filepath.Join(sub, "a.txt")); err != nil {
		t.Errorf("expected moved file at dest/a.txt: %v", err)
	}
}

func TestRecursiveDirCopy(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "d1")
	m, _ = key(m, tea.KeySpace) // mark the tree root
	m = moveCursorTo(t, m, "dest")
	m, _ = key(m, tea.KeyEnter)
	sub := filepath.Join(localDir, "dest")
	m = loadInto(t, m, PaneLocal, sub)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	msg := runOp(t, cmd)
	if msg.Err != nil {
		t.Fatalf("recursive copy failed: %v", msg.Err)
	}

	for _, rel := range []string{"d1/f1.txt", "d1/d2/f2.txt"} {
		p := filepath.Join(sub, filepath.FromSlash(rel))
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected recursive copy at %s: %v", rel, err)
		}
	}
	// Source tree untouched.
	if _, err := os.Stat(filepath.Join(localDir, "d1", "f1.txt")); err != nil {
		t.Errorf("source tree should remain: %v", err)
	}
}

func TestCopyConflictAsksOverwrite(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	// dest/c.txt already exists → conflict on c.txt.
	mustWrite(t, filepath.Join(localDir, "dest", "c.txt"), "old")

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "c.txt")
	m, _ = key(m, tea.KeySpace)
	m = moveCursorTo(t, m, "dest")
	m, _ = key(m, tea.KeyEnter)
	sub := filepath.Join(localDir, "dest")
	m = loadInto(t, m, PaneLocal, sub)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if cmd != nil {
		t.Fatalf("expected no immediate op command (modal expected), got one")
	}
	if m.modal != ModalConfirmOverwrite {
		t.Fatalf("expected overwrite confirmation modal, got %v", m.modal)
	}
	if m.pendingOp == nil || len(m.pendingOp.items) != 1 {
		t.Fatal("expected one pending item")
	}

	// Decline: file must stay untouched.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	data, _ := os.ReadFile(filepath.Join(sub, "c.txt"))
	if string(data) != "old" {
		t.Errorf("declined overwrite should leave dest/c.txt untouched, got %q", data)
	}
	if m.modal != ModalNone {
		t.Errorf("modal should close on decline")
	}

	// Retry and accept this time (back in localDir first). Marks persist
	// across navigation, so clear the old mark before re-marking.
	m.localPane.ClearSelection()
	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "c.txt")
	m, _ = key(m, tea.KeySpace)
	m = moveCursorTo(t, m, "dest")
	m, _ = key(m, tea.KeyEnter)
	m = loadInto(t, m, PaneLocal, sub)
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if m.modal != ModalConfirmOverwrite {
		t.Fatalf("expected overwrite modal again, got %v", m.modal)
	}
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	msg := runOp(t, cmd)
	if msg.Err != nil {
		t.Fatalf("overwrite copy failed: %v", msg.Err)
	}
	data, _ = os.ReadFile(filepath.Join(sub, "c.txt"))
	if string(data) != "c" {
		t.Errorf("expected overwritten content %q, got %q", "c", data)
	}
}

func TestMoveIntoItselfRefused(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "d1")
	m, _ = key(m, tea.KeySpace) // mark d1
	m, _ = key(m, tea.KeyEnter) // enter d1
	m = loadInto(t, m, PaneLocal, filepath.Join(localDir, "d1"))

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	if cmd != nil {
		t.Fatal("expected no op command for self-move")
	}
	if !m.toastIsError {
		t.Errorf("expected an error toast, got %q", m.toastMsg)
	}
}

func TestMoveAlreadyInPlaceNoOp(t *testing.T) {
	m, localDir, _, cleanup := copyTestModel(t)
	defer cleanup()

	m = loadInto(t, m, PaneLocal, localDir)
	m = moveCursorTo(t, m, "a.txt") // a.txt is already in the current dir

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if cmd != nil {
		t.Fatal("expected no op command when the item is already in place")
	}
	if !m.toastIsError {
		t.Errorf("expected a toast explaining nothing to do, got %q", m.toastMsg)
	}
}

func TestMoveRemoteFileIntoSubdir(t *testing.T) {
	m, _, remoteDir, cleanup := copyTestModel(t)
	defer cleanup()

	// Activate the remote pane and browse into its subdir.
	m.activePane = PaneRemote
	m = loadInto(t, m, PaneRemote, remoteDir)
	for i, it := range m.remotePane.Items {
		if it.Name == "r.txt" {
			m.remotePane.Cursor = i
		}
	}
	m, _ = key(m, tea.KeySpace) // mark r.txt
	m = moveRemoteCursorTo(t, m, "sub")
	m, _ = key(m, tea.KeyEnter)
	m = loadInto(t, m, PaneRemote, filepath.Join(remoteDir, "sub"))

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	msg := runOp(t, cmd)
	if msg.Err != nil {
		t.Fatalf("remote move failed: %v", msg.Err)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "r.txt")); !os.IsNotExist(err) {
		t.Errorf("remote original should be gone after move")
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "sub", "r.txt")); err != nil {
		t.Errorf("expected remote file moved into sub/: %v", err)
	}
}

func moveRemoteCursorTo(t *testing.T, m Model, name string) Model {
	t.Helper()
	for i, it := range m.remotePane.Items {
		if it.Name == name && !it.IsParent {
			m.remotePane.Cursor = i
			return m
		}
	}
	t.Fatalf("remote item %q not found", name)
	return m
}
