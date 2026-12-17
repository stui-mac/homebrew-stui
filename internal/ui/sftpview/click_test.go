package sftpview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// clickTestModel builds a fully loaded dual-pane model against a real local
// dir and the in-memory SFTP test server's filesystem.
func clickTestModel(t *testing.T) (Model, string, string) {
	t.Helper()
	client, cleanup := setupTestSFTPServer(t)
	t.Cleanup(cleanup)

	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "a.txt"), []byte("a"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(localDir, "folder1"), 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	remoteDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteDir, "rem1.txt"), []byte("r1"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(remoteDir, "remfolder"), 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	m := New(client, "test-host", localDir, remoteDir, 100, 30)

	localItems, err := readLocalDir(localDir)
	if err != nil {
		t.Fatalf("readLocalDir failed: %v", err)
	}
	m, _ = m.Update(DirLoadedMsg{Pane: PaneLocal, Path: localDir, Items: localItems})

	remoteItems, err := readRemoteDir(client, remoteDir)
	if err != nil {
		t.Fatalf("readRemoteDir failed: %v", err)
	}
	m, _ = m.Update(DirLoadedMsg{Pane: PaneRemote, Path: remoteDir, Items: remoteItems})

	return m, localDir, remoteDir
}

// findLine returns the 0-based view line containing name.
func findLine(t *testing.T, view, name string) int {
	t.Helper()
	for i, l := range strings.Split(view, "\n") {
		if strings.Contains(l, name) {
			return i
		}
	}
	t.Fatalf("name %q not found in rendered view", name)
	return -1
}

// checkMark verifies the pane's "[ ]"/"[x]" box renders at the expected mark
// column of the given view line, anchoring the hit-test geometry.
func checkMark(t *testing.T, view string, line int, markCol int, want string) {
	t.Helper()
	plain := []rune(ansi.Strip(strings.Split(view, "\n")[line]))
	if markCol+3 > len(plain) {
		t.Fatalf("line %d shorter than mark column %d", line, markCol)
	}
	got := string(plain[markCol : markCol+3])
	if got != want {
		t.Errorf("line %d: mark at col %d is %q, want %q", line, markCol, got, want)
	}
}

func itemIndex(m Model, p PaneType, path string) int {
	for i, it := range m.getPane(p).Items {
		if it.Path == path {
			return i
		}
	}
	return -1
}

func TestHandleClick_BoxTogglesMark_LocalPane(t *testing.T) {
	m, localDir, _ := clickTestModel(t)
	path := filepath.Join(localDir, "a.txt")
	idx := itemIndex(m, PaneLocal, path)
	if idx < 0 {
		t.Fatalf("a.txt not loaded")
	}

	view := m.View()
	line := findLine(t, view, "a.txt")
	// Local pane mark column: border (1) + content mark field.
	checkMark(t, view, line, 1, "[ ]")

	// Click inside the "[ ]" box: marks the item.
	if _, ok := m.HandleClick(2, line); !ok {
		t.Fatalf("click on mark box missed")
	}
	if _, ok := m.localPane.Selected[path]; !ok {
		t.Errorf("expected %q marked after box click", path)
	}
	if m.localPane.Cursor != idx {
		t.Errorf("expected cursor on clicked item (%d), got %d", idx, m.localPane.Cursor)
	}

	// Clicking again unmarks it.
	view = m.View()
	line = findLine(t, view, "a.txt")
	checkMark(t, view, line, 1, "[x]")
	if _, ok := m.HandleClick(2, line); !ok {
		t.Fatalf("second click on mark box missed")
	}
	if _, ok := m.localPane.Selected[path]; ok {
		t.Errorf("expected %q unmarked after second box click", path)
	}
}

func TestHandleClick_BoxTogglesMark_RemotePane(t *testing.T) {
	m, _, remoteDir := clickTestModel(t)
	path := filepath.Join(remoteDir, "rem1.txt")
	if itemIndex(m, PaneRemote, path) < 0 {
		t.Fatalf("rem1.txt not loaded")
	}

	view := m.View()
	line := findLine(t, view, "rem1.txt")
	// Remote pane: leftW = (100-5)/2 = 47, right pane origin = 47+3 = 50,
	// mark column = origin + border (1).
	checkMark(t, view, line, 51, "[ ]")

	if _, ok := m.HandleClick(52, line); !ok {
		t.Fatalf("click on remote mark box missed")
	}
	if _, ok := m.remotePane.Selected[path]; !ok {
		t.Errorf("expected %q marked after remote box click", path)
	}
	if m.activePane != PaneRemote {
		t.Errorf("expected click to activate the remote pane")
	}
}

func TestHandleClick_FolderNavigates(t *testing.T) {
	m, localDir, remoteDir := clickTestModel(t)

	// Local folder row: click in the name area.
	folderPath := filepath.Join(localDir, "folder1")
	line := findLine(t, m.View(), "folder1")
	cmd, ok := m.HandleClick(8, line)
	if !ok || cmd == nil {
		t.Fatalf("click on local folder: ok=%v cmd=%v", ok, cmd != nil)
	}
	msg, ok := cmd().(DirLoadedMsg)
	if !ok {
		t.Fatalf("expected DirLoadedMsg, got %#v", cmd())
	}
	if msg.Pane != PaneLocal || msg.Path != folderPath || msg.Err != nil {
		t.Errorf("unexpected local nav result: pane=%v path=%q err=%v", msg.Pane, msg.Path, msg.Err)
	}

	// Remote folder row.
	remFolderPath := filepath.Join(remoteDir, "remfolder")
	line = findLine(t, m.View(), "remfolder")
	cmd, ok = m.HandleClick(58, line)
	if !ok || cmd == nil {
		t.Fatalf("click on remote folder: ok=%v", ok)
	}
	msg, ok = cmd().(DirLoadedMsg)
	if !ok {
		t.Fatalf("expected DirLoadedMsg, got %#v", cmd())
	}
	if msg.Pane != PaneRemote || msg.Path != remFolderPath || msg.Err != nil {
		t.Errorf("unexpected remote nav result: pane=%v path=%q err=%v", msg.Pane, msg.Path, msg.Err)
	}
}

func TestHandleClick_ParentNavigatesUp(t *testing.T) {
	m, localDir, remoteDir := clickTestModel(t)

	// ".." is the first item, rendered on view row 3 (border + 2 header
	// rows); its name starts at content column 5.
	cmd, ok := m.HandleClick(7, 3)
	if !ok || cmd == nil {
		t.Fatalf("click on local '..' missed")
	}
	if msg, ok := cmd().(DirLoadedMsg); !ok || msg.Pane != PaneLocal || msg.Path != filepath.Dir(localDir) {
		t.Errorf("unexpected '..' nav result: %#v", cmd())
	}

	cmd, ok = m.HandleClick(57, 3)
	if !ok || cmd == nil {
		t.Fatalf("click on remote '..' missed")
	}
	if msg, ok := cmd().(DirLoadedMsg); !ok || msg.Pane != PaneRemote || msg.Path != filepath.Dir(remoteDir) {
		t.Errorf("unexpected remote '..' nav result: %#v", cmd())
	}
}

func TestHandleClick_FileIsNoOp(t *testing.T) {
	m, localDir, _ := clickTestModel(t)
	path := filepath.Join(localDir, "a.txt")
	line := findLine(t, m.View(), "a.txt")

	cmd, ok := m.HandleClick(8, line)
	if !ok {
		t.Fatalf("click on file row missed")
	}
	if cmd != nil {
		t.Errorf("expected no command for file click, got one")
	}
	if len(m.localPane.Selected) != 0 {
		t.Errorf("expected file click to leave selection untouched")
	}
	if cur := m.localPane.CurrentItem(); cur == nil || cur.Path != path {
		t.Errorf("expected cursor on the clicked file %q", path)
	}
}

func TestHandleClick_Misses(t *testing.T) {
	m, _, _ := clickTestModel(t)

	cases := []struct {
		name string
		x, y int
	}{
		{"header row", 5, 1},
		{"column header row", 5, 2},
		{"left border", 0, 4},
		{"middle gap", 49, 4},
		{"right border", 99, 4},
		{"past last item", 5, 30},
	}
	for _, c := range cases {
		if _, ok := m.HandleClick(c.x, c.y); ok {
			t.Errorf("%s (%d,%d): expected miss", c.name, c.x, c.y)
		}
	}

	// Modal open: clicks must not reach the panes.
	m.modal = ModalNewDir
	if _, ok := m.HandleClick(2, 4); ok {
		t.Errorf("click with modal open: expected miss")
	}
	m.modal = ModalNone

	// Empty pane: no item rows.
	m.localPane.Items = nil
	if _, ok := m.HandleClick(2, 4); ok {
		t.Errorf("click on empty pane: expected miss")
	}
}
