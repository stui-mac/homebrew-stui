package sftpview

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/pkg/sftp"

	"stui/internal/sftp/transfer"
)

func setupTestSFTPServer(t *testing.T) (*sftp.Client, func()) {
	t.Helper()
	serverConn, clientConn := net.Pipe()

	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatalf("failed to create sftp server: %v", err)
	}

	go func() {
		_ = server.Serve()
	}()

	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		_ = serverConn.Close()
		_ = clientConn.Close()
		t.Fatalf("failed to create sftp client: %v", err)
	}

	cleanup := func() {
		_ = client.Close()
		_ = serverConn.Close()
		_ = clientConn.Close()
	}

	return client, cleanup
}

func TestModelNavigationAndSelection(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	localDir, err := os.MkdirTemp("", "stui-view-local-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	remoteDir, err := os.MkdirTemp("", "stui-view-remote-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(remoteDir)

	// Populate local dir
	_ = os.WriteFile(filepath.Join(localDir, "a.txt"), []byte("a"), 0644)
	_ = os.WriteFile(filepath.Join(localDir, "b.txt"), []byte("b"), 0644)
	_ = os.MkdirAll(filepath.Join(localDir, "folder1"), 0755)

	// Populate remote dir
	_ = os.WriteFile(filepath.Join(remoteDir, "rem1.txt"), []byte("r1"), 0644)

	m := New(client, "test-host", localDir, remoteDir, 100, 30)

	// Execute Init cmd to load directories
	initCmd := m.Init()
	if initCmd == nil {
		t.Fatal("expected non-nil Init cmd")
	}

	// Manually trigger local & remote dir load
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

	if len(m.localPane.Items) == 0 {
		t.Fatal("expected localPane items to be populated")
	}

	// Test Tab switching
	if m.activePane != PaneLocal {
		t.Errorf("expected initial activePane = PaneLocal, got %v", m.activePane)
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.activePane != PaneRemote {
		t.Errorf("expected activePane = PaneRemote after Tab, got %v", m.activePane)
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.activePane != PaneLocal {
		t.Errorf("expected activePane = PaneLocal after second Tab, got %v", m.activePane)
	}

	// Test Cursor Movement
	initialCursor := m.localPane.Cursor
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.localPane.Cursor != initialCursor+1 {
		t.Errorf("expected cursor to advance to %d, got %d", initialCursor+1, m.localPane.Cursor)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.localPane.Cursor != initialCursor {
		t.Errorf("expected cursor to return to %d, got %d", initialCursor, m.localPane.Cursor)
	}

	// Test Space selection
	curItem := m.localPane.CurrentItem()
	if curItem != nil && !curItem.IsParent {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace})
		if _, ok := m.localPane.Selected[curItem.Path]; !ok {
			t.Errorf("expected item %q to be selected", curItem.Path)
		}
	}

	// Test Select All ('a')
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if len(m.localPane.Selected) != m.localPane.CountSelectable() {
		t.Errorf("expected all %d items selected, got %d", m.localPane.CountSelectable(), len(m.localPane.Selected))
	}

	// Toggle Select All again to unselect
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if len(m.localPane.Selected) != 0 {
		t.Errorf("expected selection cleared, got %d", len(m.localPane.Selected))
	}
}

func TestModalWorkflows(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	localDir, err := os.MkdirTemp("", "stui-modal-local-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	_ = os.WriteFile(filepath.Join(localDir, "test.txt"), []byte("test"), 0644)

	m := New(client, "test-host", localDir, "/tmp", 100, 30)
	localItems, _ := readLocalDir(localDir)
	m, _ = m.Update(DirLoadedMsg{Pane: PaneLocal, Path: localDir, Items: localItems})

	// 1. Test New Directory modal
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.modal != ModalNewDir {
		t.Fatalf("expected modal = ModalNewDir, got %v", m.modal)
	}
	m.textInput.SetValue("new_folder")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal != ModalNone {
		t.Errorf("expected modal to close on enter")
	}
	if cmd == nil {
		t.Fatal("expected createDirCmd to be returned")
	}
	msg := cmd()
	opMsg, ok := msg.(FileOpDoneMsg)
	if !ok || opMsg.Err != nil {
		t.Fatalf("expected successful FileOpDoneMsg, got: %v", msg)
	}
	if _, err := os.Stat(filepath.Join(localDir, "new_folder")); err != nil {
		t.Errorf("expected new_folder to exist on disk: %v", err)
	}

	// 2. Test Rename modal
	// Move cursor to test.txt
	for i, item := range m.localPane.Items {
		if item.Name == "test.txt" {
			m.localPane.Cursor = i
			break
		}
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if m.modal != ModalRename {
		t.Fatalf("expected modal = ModalRename, got %v", m.modal)
	}
	m.textInput.SetValue("renamed.txt")
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected renameCmd to be returned")
	}
	msg = cmd()
	opMsg, ok = msg.(FileOpDoneMsg)
	if !ok || opMsg.Err != nil {
		t.Fatalf("expected successful rename, got: %v", msg)
	}
	if _, err := os.Stat(filepath.Join(localDir, "renamed.txt")); err != nil {
		t.Errorf("expected renamed.txt to exist: %v", err)
	}

	// 3. Test Delete Confirm modal
	localItems, _ = readLocalDir(localDir)
	m, _ = m.Update(DirLoadedMsg{Pane: PaneLocal, Path: localDir, Items: localItems})
	for i, item := range m.localPane.Items {
		if item.Name == "renamed.txt" {
			m.localPane.Cursor = i
			break
		}
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if m.modal != ModalDeleteConfirm {
		t.Fatalf("expected modal = ModalDeleteConfirm, got %v", m.modal)
	}
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd == nil {
		t.Fatal("expected deleteCmd to be returned")
	}
	msg = cmd()
	opMsg, ok = msg.(FileOpDoneMsg)
	if !ok || opMsg.Err != nil {
		t.Fatalf("expected successful delete, got: %v", msg)
	}
	if _, err := os.Stat(filepath.Join(localDir, "renamed.txt")); err == nil {
		t.Errorf("renamed.txt should have been deleted")
	}

	// 4. Test Chmod modal
	for i, item := range m.localPane.Items {
		if item.Name == "new_folder" {
			m.localPane.Cursor = i
			break
		}
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	if m.modal != ModalChmod {
		t.Fatalf("expected modal = ModalChmod, got %v", m.modal)
	}
	m.textInput.SetValue("0700")
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected chmodCmd to be returned")
	}
	msg = cmd()
	opMsg, ok = msg.(FileOpDoneMsg)
	if !ok || opMsg.Err != nil {
		t.Fatalf("expected successful chmod, got: %v", msg)
	}
}

func TestProgressAndRendering(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "myserver.internal", "/var/tmp", "/home/user", 120, 35)

	// Test View rendering without panic
	viewStr := m.View()
	if viewStr == "" {
		t.Error("expected non-empty view string")
	}
	if !strings.Contains(viewStr, "Local") || !strings.Contains(viewStr, "Remote") {
		t.Errorf("view missing expected pane headers: %s", viewStr)
	}

	// Test View with Active Transfer Job
	job := &transfer.TransferJob{
		ID:               "job-1",
		Type:             transfer.TransferUpload,
		CurrentFile:      "bigfile.iso",
		TotalBytes:       100 * 1024 * 1024,
		TransferredBytes: 50 * 1024 * 1024,
		SpeedBytesPerSec: 5 * 1024 * 1024,
		ETA:              10 * time.Second,
		State:            transfer.StateRunning,
	}

	m, _ = m.Update(TransferProgressMsg{Job: job})
	viewWithProgress := m.View()
	if !strings.Contains(viewWithProgress, "bigfile.iso") {
		t.Errorf("view should render active transfer filename: %s", viewWithProgress)
	}
	if !strings.Contains(viewWithProgress, "50%") {
		t.Errorf("view should render 50%% progress: %s", viewWithProgress)
	}

	// Test Modal rendering
	m.modal = ModalDeleteConfirm
	viewWithModal := m.View()
	if !strings.Contains(viewWithModal, "Confirm Deletion") {
		t.Errorf("view should render modal title: %s", viewWithModal)
	}

	// Test View without Modal
	m.modal = ModalNone
	tabView := m.View()
	if !strings.Contains(tabView, "Local:") || !strings.Contains(tabView, "Remote") {
		t.Errorf("view should render dual panes: %s", tabView)
	}
}

func TestSFTPView_SessionPaneSwitching(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "remote-host", "/tmp", "/tmp", 100, 30)

	// Test 's' opens shell directly from SFTP view
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 's'")
	}
	msg := cmd()
	if shellMsg, ok := msg.(OpenShellFromSFTPMsg); !ok || shellMsg.Host != "remote-host" {
		t.Fatalf("expected OpenShellFromSFTPMsg, got %#v", msg)
	}

	// Test 'esc' switches to SSH pane
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'esc'")
	}
	msg = cmd()
	if switchMsg, ok := msg.(SwitchToSSHPaneMsg); !ok || switchMsg.Host != "remote-host" {
		t.Fatalf("expected SwitchToSSHPaneMsg, got %#v", msg)
	}

	// Test 'b' switches to SSH pane
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'b'")
	}
	msg = cmd()
	if switchMsg, ok := msg.(SwitchToSSHPaneMsg); !ok || switchMsg.Host != "remote-host" {
		t.Fatalf("expected SwitchToSSHPaneMsg, got %#v", msg)
	}

	// Test 'q' closes SFTP
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'q'")
	}
	msg = cmd()
	if closeMsg, ok := msg.(CloseSFTPMsg); !ok || closeMsg.Host != "remote-host" {
		t.Fatalf("expected CloseSFTPMsg, got %#v", msg)
	}
}

func TestSFTPView_Resize(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "test-host", "/tmp", "/tmp", 80, 24)

	sizes := []struct {
		w, h int
	}{
		{120, 40},
		{80, 24},
		{60, 20},
		{40, 15},
	}

	for _, sz := range sizes {
		m, _ = m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		view := m.View()
		if view == "" {
			t.Errorf("expected non-empty view for %dx%d", sz.w, sz.h)
		}
	}
}

// TestViewFillsExactHeight verifies the rendered view occupies exactly the
// window height in every footer state, so the app-level help footer always
// lands on the terminal's last line.
func TestViewFillsExactHeight(t *testing.T) {
	const w, h = 100, 30
	m := New(nil, "test-host", "/tmp", "/tmp", w, h)
	m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: h})

	assertHeight := func(state string) {
		t.Helper()
		lines := strings.Split(m.View(), "\n")
		if len(lines) != h {
			t.Errorf("%s: view rendered %d lines, want exactly %d", state, len(lines), h)
		}
	}

	assertHeight("idle")

	// Toast footer (1 line).
	m.toastMsg = "copied 1 file"
	m.toastIsError = false
	m.toastExpiry = time.Now().Add(time.Minute)
	assertHeight("toast")
	m.toastMsg = ""

	// Transfer progress footer (2 lines).
	m.activeJob = &transfer.TransferJob{
		ID:               "job1",
		Type:             transfer.TransferDownload,
		CurrentFile:      "big.bin",
		TotalBytes:       1000,
		TransferredBytes: 500,
	}
	assertHeight("transfer")
	m.activeJob = nil

	// Error toast footer.
	m.toastMsg = "permission denied"
	m.toastIsError = true
	m.toastExpiry = time.Now().Add(time.Minute)
	assertHeight("error toast")
}
