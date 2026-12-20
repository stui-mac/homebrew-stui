package sftpview

import (
	"context"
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

	// Test View with an active transfer job (seeded into the polled job list)
	m.jobs = []transfer.JobSnapshot{
		{
			ID:               "job-1",
			Type:             transfer.TransferUpload,
			CurrentFile:      "bigfile.iso",
			TotalBytes:       100 * 1024 * 1024,
			TransferredBytes: 50 * 1024 * 1024,
			SpeedBytesPerSec: 5 * 1024 * 1024,
			ETA:              10 * time.Second,
			State:            transfer.StateRunning,
		},
	}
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
	m.jobs = []transfer.JobSnapshot{
		{
			ID:               "job1",
			Type:             transfer.TransferDownload,
			CurrentFile:      "big.bin",
			TotalBytes:       1000,
			TransferredBytes: 500,
			State:            transfer.StateRunning,
		},
	}
	assertHeight("transfer")
	m.jobs = nil

	// Error toast footer.
	m.toastMsg = "permission denied"
	m.toastIsError = true
	m.toastExpiry = time.Now().Add(time.Minute)
	assertHeight("error toast")
}

func TestQueueDialogOpensAndRenders(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "queuehost", "/var/tmp", "/home/user", 120, 35)

	// "t" opens the queue dialog even with no jobs (empty state).
	var cmd tea.Cmd
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	_ = cmd
	if m.modal != ModalQueue {
		t.Fatalf("expected ModalQueue after pressing t, got %v", m.modal)
	}
	view := m.View()
	if !strings.Contains(view, "Transfer Queue") {
		t.Errorf("queue dialog title missing from view")
	}
	if !strings.Contains(view, "No transfers yet") {
		t.Errorf("empty-state hint missing from view")
	}

	// Seed jobs of various states and re-render.
	m.jobs = []transfer.JobSnapshot{
		{
			ID: "j1", Type: transfer.TransferDownload, Source: "/remote/big.iso",
			CurrentFile: "big.iso", TotalBytes: 900, TransferredBytes: 414,
			SpeedBytesPerSec: 12 * 1024 * 1024, State: transfer.StateRunning,
		},
		{
			ID: "j2", Type: transfer.TransferUpload, Source: "/local/deploy.sh",
			TotalBytes: 2048, State: transfer.StateCompleted,
		},
		{
			ID: "j3", Type: transfer.TransferDownload, Source: "/remote/data.tar",
			TotalBytes: 8 << 30, TransferredBytes: 1 << 30,
			PartialPath: "/var/tmp/data.tar.stui-partial", ResumableBytes: 1 << 30,
			CanRetry: true, State: transfer.StateCancelled,
		},
	}
	view = m.View()
	for _, want := range []string{"big.iso", "deploy.sh", "data.tar", "46%", "resumable"} {
		if !strings.Contains(view, want) {
			t.Errorf("queue dialog missing %q", want)
		}
	}

	// Cursor movement.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if m.queueCursor != 1 {
		t.Errorf("expected cursor at 1 after down, got %d", m.queueCursor)
	}

	// Esc closes the dialog.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if m.modal != ModalNone {
		t.Errorf("expected dialog closed after esc, got %v", m.modal)
	}
}

func TestQueueDialogRetryAndCancel(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "queuehost", "/var/tmp", "/home/user", 120, 35)
	defer m.TerminateTransfers()

	// Create a real cancelled job through the manager: a pre-cancelled
	// context makes the upload fail with context.Canceled.
	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "up.bin")
	if err := os.WriteFile(localFile, []byte("retry-payload"), 0644); err != nil {
		t.Fatalf("write local file: %v", err)
	}
	remoteDest := filepath.Join(t.TempDir(), "up.bin")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled, err := m.transferMgr.UploadFile(ctx, localFile, remoteDest, nil)
	if err == nil || cancelled.State != transfer.StateCancelled {
		t.Fatalf("expected a cancelled job, got state=%v err=%v", cancelled.State, err)
	}

	// Reflect manager state into the model and open the queue dialog.
	m.jobs = m.transferMgr.ListJobs()
	m.modal = ModalQueue
	m.queueCursor = 0

	// r on a cancelled job enqueues a retry and restarts progress polling.
	var cmd tea.Cmd
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if cmd == nil {
		t.Fatalf("expected a tick command after retry, toast=%q", m.toastMsg)
	}
	if m.toastIsError {
		t.Errorf("retry should not error: %q", m.toastMsg)
	}

	// x on a non-active job is a no-op that keeps the dialog open. The retry
	// evicted the old cancelled row, so wait for the new job to settle.
	for i := 0; i < 300; i++ {
		settled := false
		for _, j := range m.transferMgr.ListJobs() {
			if j.ID != cancelled.ID && isTerminalState(j.State) {
				settled = true
			}
		}
		if settled {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.jobs = m.transferMgr.ListJobs()
	m.queueCursor = 0
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if m.modal != ModalQueue {
		t.Errorf("dialog should stay open after no-op cancel")
	}
}

func TestQueueDialogClearFinished(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	m := New(client, "queuehost", "/var/tmp", "/home/user", 120, 35)
	defer m.TerminateTransfers()

	// Seed a finished job via the manager, reflect it into the model.
	localDir := t.TempDir()
	f := filepath.Join(localDir, "clear.bin")
	if err := os.WriteFile(f, []byte("payload"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := m.transferMgr.Enqueue(transfer.TransferUpload, f, filepath.Join(t.TempDir(), "clear.bin")); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	for i := 0; i < 100; i++ {
		jobs := m.transferMgr.ListJobs()
		if len(jobs) == 1 && jobs[0].State == transfer.StateCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	m.jobs = m.transferMgr.ListJobs()
	m.modal = ModalQueue
	m.queueCursor = 0

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if len(m.jobs) != 0 {
		t.Errorf("expected queue emptied by 'c', got %d rows", len(m.jobs))
	}
	if !strings.Contains(m.toastMsg, "Cleared 1") {
		t.Errorf("expected clear toast, got %q", m.toastMsg)
	}

	// Second press with nothing finished is a harmless no-op message.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if !strings.Contains(m.toastMsg, "No finished") {
		t.Errorf("expected no-op toast, got %q", m.toastMsg)
	}
}
