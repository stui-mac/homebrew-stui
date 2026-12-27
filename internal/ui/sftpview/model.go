package sftpview

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/pkg/sftp"

	"stui/internal/prefs"
	sftpclient "stui/internal/sftp/client"
	"stui/internal/sftp/transfer"
)

// Model represents the dual-pane SFTP file manager component.
type Model struct {
	localPane  PaneState
	remotePane PaneState
	activePane PaneType

	client      *sftp.Client
	transferMgr *transfer.TransferManager
	host        string

	width  int
	height int

	modal     ModalType
	textInput textinput.Model
	targetOp  string // stores target path for rename/delete/chmod/newdir
	targetVal string // stores extra value (e.g. current name/perms)

	progress progress.Model
	// jobs holds the latest snapshots of all transfer jobs owned by
	// transferMgr. It is refreshed by TransferTickMsg while any job is
	// pending or running; the manager runs transfers on its own goroutines.
	jobs        []transfer.JobSnapshot
	queueCursor int

	toastMsg     string
	toastIsError bool
	toastExpiry  time.Time

	// prefs holds the persisted user settings (editor choice, ...). Loaded
	// lazily via getPrefs when the app does not inject one.
	prefs *prefs.Prefs

	// Editor picker modal state.
	editorChoices    []prefs.Editor
	editorPickCursor int
	// pendingEdit is the remote path waiting on an editor pick ("" when the
	// picker only changes the stored preference).
	pendingEdit string

	// Edit-session state: editDir tracks the active temp dir so a disconnect
	// can log where any unsaved copy lives.
	editDir string

	// pendingOp holds a copy/move awaiting overwrite confirmation.
	pendingOp *pendingFileOp

	err error
}

// New creates and initializes a dual-pane SFTP file manager Model.
func New(client *sftp.Client, host, initialLocalPath, initialRemotePath string, width, height int) Model {
	if initialLocalPath == "" {
		if wd, err := os.Getwd(); err == nil {
			initialLocalPath = wd
		} else {
			initialLocalPath = "."
		}
	}
	initialLocalPath = filepath.Clean(initialLocalPath)

	if initialRemotePath == "" && client != nil {
		if wd, err := client.Getwd(); err == nil && wd != "" {
			initialRemotePath = wd
		} else {
			initialRemotePath = "."
		}
	} else if initialRemotePath == "" {
		initialRemotePath = "."
	}
	initialRemotePath = path.Clean(initialRemotePath)

	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 30
	}

	ti := textinput.New()
	ti.CharLimit = 256

	prog := progress.New(
		progress.WithDefaultGradient(),
		progress.WithoutPercentage(),
	)

	return Model{
		localPane:   NewPaneState(PaneLocal, initialLocalPath),
		remotePane:  NewPaneState(PaneRemote, initialRemotePath),
		activePane:  PaneLocal,
		client:      client,
		transferMgr: transfer.NewTransferManager(client),
		host:        host,
		width:       width,
		height:      height,
		modal:       ModalNone,
		textInput:   ti,
		progress:    prog,
	}
}

// SetClient updates the active SFTP client for the model.
func (m *Model) SetClient(client *sftp.Client) {
	m.client = client
	if m.transferMgr != nil {
		m.transferMgr.SetClient(client)
	} else {
		m.transferMgr = transfer.NewTransferManager(client)
	}
}

// Init triggers initial loading of local and remote directories.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadDirCmd(PaneLocal, m.localPane.CurrentPath),
		m.loadDirCmd(PaneRemote, m.remotePane.CurrentPath),
	)
}

// ActivePane returns a pointer to the active PaneState.
func (m *Model) ActivePane() *PaneState {
	if m.activePane == PaneLocal {
		return &m.localPane
	}
	return &m.remotePane
}

// InactivePane returns a pointer to the inactive PaneState.
func (m *Model) InactivePane() *PaneState {
	if m.activePane == PaneLocal {
		return &m.remotePane
	}
	return &m.localPane
}

// IsModalOpen returns true if an interactive modal dialog is open in the SFTP view.
func (m Model) IsModalOpen() bool {
	return m.modal != ModalNone
}

// Update handles incoming messages and user input.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		paneW := (m.width - 4) / 2
		if paneW < 20 {
			paneW = 20
		}
		m.progress.Width = paneW

	case ReadDirMsg:
		cmds = append(cmds, m.loadDirCmd(msg.Pane, msg.Path))

	case DirLoadedMsg:
		if msg.Pane == PaneLocal {
			m.localPane.Loading = false
			m.localPane.Err = msg.Err
			if msg.Err == nil {
				m.localPane.CurrentPath = msg.Path
				m.localPane.Items = msg.Items
				if m.localPane.Cursor >= len(msg.Items) {
					m.localPane.Cursor = 0
				}
				m.localPane.AdjustScroll(m.visibleRows())
			} else {
				m.setToast(fmt.Sprintf("Local dir error: %v", msg.Err), true)
			}
		} else {
			m.remotePane.Loading = false
			m.remotePane.Err = msg.Err
			if msg.Err == nil {
				m.remotePane.CurrentPath = msg.Path
				m.remotePane.Items = msg.Items
				if m.remotePane.Cursor >= len(msg.Items) {
					m.remotePane.Cursor = 0
				}
				m.remotePane.AdjustScroll(m.visibleRows())
			} else {
				m.setToast(fmt.Sprintf("Remote dir error: %v", msg.Err), true)
			}
		}

	case TransferTickMsg:
		refresh := m.refreshJobs()
		if refresh != nil {
			cmds = append(cmds, refresh)
		}
		if m.hasActiveJobs() {
			cmds = append(cmds, m.transferTickCmd())
		}

	case FileOpDoneMsg:
		if msg.Err != nil {
			m.setToast(fmt.Sprintf("%s failed: %v", msg.Op, msg.Err), true)
		} else {
			m.setToast(fmt.Sprintf("%s succeeded", msg.Op), false)
		}
		// Marks may reference stale paths after the op (especially moves);
		// drop them together with the refreshed listing.
		m.getPane(msg.Pane).ClearSelection()
		cmds = append(cmds, m.loadDirCmd(msg.Pane, m.getPane(msg.Pane).CurrentPath))

	case ShowToastMsg:
		m.setToast(msg.Message, msg.IsError)

	case editPreparedMsg:
		if msg.err != nil {
			m.editDir = ""
			m.setToast(fmt.Sprintf("Edit failed: %v", msg.err), true)
			break
		}
		m.editDir = msg.dir
		ed, ok := prefs.FindEditor(m.getPrefs().Editor, prefs.Detect())
		if !ok {
			m.editDir = ""
			m.setToast("No terminal editor found on PATH", true)
			break
		}
		return m, m.launchEditorCmd(ed, msg)

	case editFinishedMsg:
		return m.finishEdit(msg)

	case editUploadedMsg:
		m.setToast(fmt.Sprintf("Uploaded %s", path.Base(msg.remotePath)), false)
		cmds = append(cmds, m.loadDirCmd(PaneRemote, m.remotePane.CurrentPath))

	case tea.KeyMsg:
		if m.modal != ModalNone {
			return m.handleModalKey(msg)
		}
		return m.handleMainKey(msg)
	}

	return m, tea.Batch(cmds...)
}

func (m Model) handleMainKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	visibleRows := m.visibleRows()

	switch msg.String() {
	case "tab", "right", "left":
		if m.activePane == PaneLocal {
			m.activePane = PaneRemote
		} else {
			m.activePane = PaneLocal
		}
		m.ActivePane().AdjustScroll(visibleRows)
		return m, nil

	case "up", "k":
		m.ActivePane().MoveCursor(-1, visibleRows)
		return m, nil

	case "down", "j":
		m.ActivePane().MoveCursor(1, visibleRows)
		return m, nil

	case "pgup":
		m.ActivePane().MoveCursor(-visibleRows, visibleRows)
		return m, nil

	case "pgdown":
		m.ActivePane().MoveCursor(visibleRows, visibleRows)
		return m, nil

	case "g", "home":
		m.ActivePane().Cursor = 0
		m.ActivePane().AdjustScroll(visibleRows)
		return m, nil

	case "G", "end":
		if len(m.ActivePane().Items) > 0 {
			m.ActivePane().Cursor = len(m.ActivePane().Items) - 1
		}
		m.ActivePane().AdjustScroll(visibleRows)
		return m, nil

	case " ":
		m.ActivePane().ToggleSelect()
		m.ActivePane().MoveCursor(1, visibleRows)
		return m, nil

	case "a":
		m.ActivePane().SelectAll()
		return m, nil

	case "enter":
		cur := m.ActivePane().CurrentItem()
		if cur == nil {
			return m, nil
		}

		if cur.IsParent {
			return m, m.navigateUp(m.activePane)
		}

		if cur.IsDir {
			return m, m.loadDirCmd(m.activePane, cur.Path)
		}

		// Quick action for file: upload if on local, download if on remote
		if m.activePane == PaneLocal {
			return m, m.startTransfer(transfer.TransferUpload)
		}
		return m, m.startTransfer(transfer.TransferDownload)

	case "backspace", "h":
		return m, m.navigateUp(m.activePane)

	case "u":
		// Upload from Local -> Remote
		if m.activePane != PaneLocal {
			m.setToast("Upload action operates from the Local pane", true)
			return m, nil
		}
		return m, m.startTransfer(transfer.TransferUpload)

	case "d":
		// Download from Remote -> Local
		if m.activePane != PaneRemote {
			m.setToast("Download action operates from the Remote pane", true)
			return m, nil
		}
		return m, m.startTransfer(transfer.TransferDownload)

	case "n":
		// New directory modal
		m.modal = ModalNewDir
		m.textInput.SetValue("")
		m.textInput.Placeholder = "Folder name..."
		m.textInput.Focus()
		return m, textinput.Blink

	case "r":
		// Rename modal
		cur := m.ActivePane().CurrentItem()
		if cur == nil || cur.IsParent {
			return m, nil
		}
		m.modal = ModalRename
		m.targetOp = cur.Path
		m.textInput.SetValue(cur.Name)
		m.textInput.Placeholder = "New name..."
		m.textInput.Focus()
		return m, textinput.Blink

	case "x", "delete":
		// Delete confirmation modal
		items := m.ActivePane().SelectedItems()
		if len(items) == 0 {
			return m, nil
		}
		m.modal = ModalDeleteConfirm
		return m, nil

	case "c":
		// Copy selected (or cursor) items into the current directory.
		items := m.ActivePane().SelectedItems()
		if len(items) == 0 {
			return m, nil
		}
		return m, m.prepareFileOp(opCopy, m.activePane, items, m.ActivePane().CurrentPath)

	case "v":
		// Move selected (or cursor) items into the current directory.
		items := m.ActivePane().SelectedItems()
		if len(items) == 0 {
			return m, nil
		}
		return m, m.prepareFileOp(opMove, m.activePane, items, m.ActivePane().CurrentPath)

	case "e":
		// Edit a remote file in the user's terminal editor.
		return m, m.beginEdit()

	case "E":
		// Change the stored editor preference without editing a file.
		p := m.getPrefs()
		m.openEditorPick(prefs.Detect(), p.Editor, "")
		return m, nil

	case "m":
		// Permissions / chmod modal
		cur := m.ActivePane().CurrentItem()
		if cur == nil || cur.IsParent {
			return m, nil
		}
		m.modal = ModalChmod
		m.targetOp = cur.Path
		m.textInput.SetValue(fmt.Sprintf("%#o", cur.Mode.Perm()))
		m.textInput.Placeholder = "0755"
		m.textInput.Focus()
		return m, textinput.Blink

	case "o":
		// Ownership / chown modal, prefilled with the target's current owner
		cur := m.ActivePane().CurrentItem()
		if cur == nil || cur.IsParent {
			return m, nil
		}
		m.modal = ModalChown
		m.targetOp = cur.Path
		m.textInput.SetValue(m.currentOwnership(m.activePane, cur.Path))
		m.textInput.Placeholder = "user:group"
		m.textInput.Focus()
		return m, textinput.Blink

	case "2", "f", "F":
		// Already on SFTP Session Pane
		return m, nil

	case "s", "S":
		// Open interactive SSH shell directly from SFTP pane
		return m, func() tea.Msg {
			return OpenShellFromSFTPMsg{Host: m.host}
		}

	case "l":
		// Refresh (ls) both panes
		return m, tea.Batch(
			m.loadDirCmd(PaneLocal, m.localPane.CurrentPath),
			m.loadDirCmd(PaneRemote, m.remotePane.CurrentPath),
		)

	case "t":
		// Open the transfer queue dialog
		m.modal = ModalQueue
		m.queueCursor = 0
		return m, nil

	case "esc", "b", "B":
		if id, ok := m.firstActiveJobID(); ok {
			m.transferMgr.CancelJob(id)
			m.setToast("Cancelling transfer...", false)
			return m, m.transferTickCmd()
		}
		return m, func() tea.Msg {
			return SwitchToSSHPaneMsg{Host: m.host}
		}

	case "q":
		if id, ok := m.firstActiveJobID(); ok {
			m.transferMgr.CancelJob(id)
			m.setToast("Cancelling transfer...", false)
			return m, m.transferTickCmd()
		}
		return m, func() tea.Msg {
			return CloseSFTPMsg{Host: m.host}
		}
	}

	return m, nil
}

func (m Model) handleModalKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if m.modal == ModalQueue {
		return m.handleQueueKey(msg)
	}
	if m.modal == ModalEditorPick {
		return m.handleEditorPickKey(msg)
	}
	if m.modal == ModalConfirmOverwrite {
		return m.handleOverwriteKey(msg)
	}

	switch msg.String() {
	case "esc":
		m.modal = ModalNone
		m.textInput.Blur()
		return m, nil

	case "enter":
		val := strings.TrimSpace(m.textInput.Value())
		switch m.modal {
		case ModalNewDir:
			if val == "" {
				m.modal = ModalNone
				return m, nil
			}
			m.modal = ModalNone
			m.textInput.Blur()
			return m, m.createDirCmd(m.activePane, val)

		case ModalRename:
			if val == "" {
				m.modal = ModalNone
				return m, nil
			}
			m.modal = ModalNone
			m.textInput.Blur()
			return m, m.renameCmd(m.activePane, m.targetOp, val)

		case ModalChmod:
			if val == "" {
				m.modal = ModalNone
				return m, nil
			}
			m.modal = ModalNone
			m.textInput.Blur()
			return m, m.chmodCmd(m.activePane, m.targetOp, val)

		case ModalChown:
			if val == "" {
				m.modal = ModalNone
				return m, nil
			}
			m.modal = ModalNone
			m.textInput.Blur()
			return m, m.chownCmd(m.activePane, m.targetOp, val)
		}

	case "y", "Y":
		if m.modal == ModalDeleteConfirm {
			m.modal = ModalNone
			return m, m.deleteSelectedCmd(m.activePane)
		}
		if m.modal == ModalConfirmOverwrite && m.pendingOp != nil {
			op := m.pendingOp
			m.pendingOp = nil
			m.modal = ModalNone
			return m, m.fileOpCmd(op.pane, op.kind, op.items, op.destDir)
		}

	case "n", "N":
		if m.modal == ModalDeleteConfirm {
			m.modal = ModalNone
			return m, nil
		}
	}

	var cmd tea.Cmd
	m.textInput, cmd = m.textInput.Update(msg)
	return m, cmd
}

func (m *Model) navigateUp(p PaneType) tea.Cmd {
	pane := m.getPane(p)
	var parent string
	if p == PaneLocal {
		parent = filepath.Dir(pane.CurrentPath)
	} else {
		parent = path.Dir(pane.CurrentPath)
	}
	if parent == pane.CurrentPath {
		return nil
	}
	return m.loadDirCmd(p, parent)
}

func (m *Model) getPane(p PaneType) *PaneState {
	if p == PaneLocal {
		return &m.localPane
	}
	return &m.remotePane
}

// getPrefs returns the persisted preferences, loading them from disk on
// first use if the app did not inject a store. Load never fails (defaults on
// any problem), so the result is always usable.
func (m *Model) getPrefs() *prefs.Prefs {
	if m.prefs == nil {
		m.prefs = prefs.Load()
	}
	return m.prefs
}

// SetPrefs injects the app-level preferences store (loaded once at startup).
func (m *Model) SetPrefs(p *prefs.Prefs) {
	m.prefs = p
}

// handleEditorPickKey routes keys while the editor picker modal is open.
func (m Model) handleEditorPickKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.modal = ModalNone
		m.pendingEdit = ""
		if len(m.editorChoices) == 0 {
			m.setToast("No editor configured", true)
		}
		return m, nil

	case "up", "k":
		if m.editorPickCursor > 0 {
			m.editorPickCursor--
		}
		return m, nil

	case "down", "j":
		if m.editorPickCursor < len(m.editorChoices)-1 {
			m.editorPickCursor++
		}
		return m, nil

	case "enter":
		if m.editorPickCursor < 0 || m.editorPickCursor >= len(m.editorChoices) {
			m.modal = ModalNone
			m.pendingEdit = ""
			return m, nil
		}
		ed := m.editorChoices[m.editorPickCursor]
		m.saveEditorPreference(ed)
		m.modal = ModalNone

		pending := m.pendingEdit
		m.pendingEdit = ""
		if pending == "" {
			return m, nil
		}

		// Continue the deferred edit with the freshly chosen editor.
		cur := m.remotePane.CurrentItem()
		if cur == nil || cur.IsDir || cur.Size > maxEditSize {
			m.setToast("Cannot edit the selected item", true)
			return m, nil
		}
		item := *cur
		return m, m.prepareEditCmd(ed, &item)
	}
	return m, nil
}

// handleOverwriteKey routes keys while the copy/move overwrite confirmation
// modal is open.
func (m Model) handleOverwriteKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		op := m.pendingOp
		m.pendingOp = nil
		m.modal = ModalNone
		if op == nil {
			return m, nil
		}
		return m, m.fileOpCmd(op.pane, op.kind, op.items, op.destDir)

	case "n", "N", "esc":
		m.pendingOp = nil
		m.modal = ModalNone
		m.setToast("Cancelled", false)
		return m, nil
	}
	return m, nil
}

func (m *Model) setToast(msg string, isError bool) {
	m.toastMsg = msg
	m.toastIsError = isError
	m.toastExpiry = time.Now().Add(4 * time.Second)
}

// ---------------------------------------------------------------------------
// Transfer queue support
// ---------------------------------------------------------------------------

// transferTickCmd schedules one poll of the transfer manager's job states.
func (m Model) transferTickCmd() tea.Cmd {
	return func() tea.Msg { return TransferTickMsg{} }
}

// refreshJobs pulls fresh job snapshots from the transfer manager, toasts
// jobs that reached a terminal state since the previous poll, and returns a
// command refreshing the file panes when something completed.
func (m *Model) refreshJobs() tea.Cmd {
	if m.transferMgr == nil {
		return nil
	}

	newJobs := m.transferMgr.ListJobs()
	prev := make(map[string]transfer.TransferState, len(m.jobs))
	for _, j := range m.jobs {
		prev[j.ID] = j.State
	}
	m.jobs = newJobs
	if m.queueCursor >= len(m.jobs) {
		m.queueCursor = len(m.jobs) - 1
	}
	if m.queueCursor < 0 {
		m.queueCursor = 0
	}

	var finished []transfer.JobSnapshot
	for _, j := range newJobs {
		if oldState, wasTracked := prev[j.ID]; wasTracked && oldState != j.State && isTerminalState(j.State) {
			finished = append(finished, j)
		}
	}
	if len(finished) == 0 {
		return nil
	}

	// ListJobs orders running first and newest-first within groups, so the
	// first finished job is the most recently settled one.
	last := finished[0]
	switch last.State {
	case transfer.StateCompleted:
		if len(finished) == 1 {
			m.setToast(fmt.Sprintf("%s transfer completed", transferBaseName(last)), false)
		} else {
			m.setToast(fmt.Sprintf("%d transfers completed", len(finished)), false)
		}
	case transfer.StateFailed:
		m.setToast(fmt.Sprintf("Transfer failed: %v", last.Err), true)
	case transfer.StateCancelled:
		m.setToast(fmt.Sprintf("%s transfer cancelled", transferBaseName(last)), false)
	}

	return tea.Batch(
		m.loadDirCmd(PaneLocal, m.localPane.CurrentPath),
		m.loadDirCmd(PaneRemote, m.remotePane.CurrentPath),
	)
}

func isTerminalState(s transfer.TransferState) bool {
	return s == transfer.StateCompleted || s == transfer.StateFailed || s == transfer.StateCancelled
}

func transferBaseName(j transfer.JobSnapshot) string {
	return path.Base(filepath.ToSlash(j.Source))
}

func (m Model) hasActiveJobs() bool {
	for _, j := range m.jobs {
		if j.State == transfer.StatePending || j.State == transfer.StateRunning {
			return true
		}
	}
	return false
}

// firstActiveJobID returns the first running (or pending) job's id.
func (m Model) firstActiveJobID() (string, bool) {
	var fallback string
	for _, j := range m.jobs {
		if j.State == transfer.StateRunning {
			return j.ID, true
		}
		if j.State == transfer.StatePending && fallback == "" {
			fallback = j.ID
		}
	}
	if fallback != "" {
		return fallback, true
	}
	return "", false
}

// runningJob returns the first running job snapshot for the footer bar.
func (m Model) runningJob() (transfer.JobSnapshot, bool) {
	for _, j := range m.jobs {
		if j.State == transfer.StateRunning {
			return j, true
		}
	}
	return transfer.JobSnapshot{}, false
}

// jobAtCursor returns the job snapshot highlighted in the queue dialog.
func (m Model) jobAtCursor() (transfer.JobSnapshot, bool) {
	if m.queueCursor < 0 || m.queueCursor >= len(m.jobs) {
		return transfer.JobSnapshot{}, false
	}
	return m.jobs[m.queueCursor], true
}

// handleQueueKey routes keys while the transfer queue dialog is open.
func (m Model) handleQueueKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "t", "T":
		m.modal = ModalNone
		return m, nil

	case "up", "k":
		if m.queueCursor > 0 {
			m.queueCursor--
		}
		return m, nil

	case "down", "j":
		if m.queueCursor < len(m.jobs)-1 {
			m.queueCursor++
		}
		return m, nil

	case "x":
		if j, ok := m.jobAtCursor(); ok && (j.State == transfer.StateRunning || j.State == transfer.StatePending) {
			m.transferMgr.CancelJob(j.ID)
			m.setToast("Cancelling transfer...", false)
			return m, m.transferTickCmd()
		}
		return m, nil

	case "r":
		if j, ok := m.jobAtCursor(); ok && (j.State == transfer.StateCancelled || j.State == transfer.StateFailed) {
			if _, err := m.transferMgr.Retry(j.ID); err != nil {
				m.setToast(fmt.Sprintf("Retry failed: %v", err), true)
			} else {
				m.setToast("Retrying transfer...", false)
				return m, m.transferTickCmd()
			}
		}
		return m, nil

	case "d":
		if j, ok := m.jobAtCursor(); ok {
			if err := m.transferMgr.Discard(j.ID); err != nil {
				m.setToast(fmt.Sprintf("Discard failed: %v", err), true)
			} else {
				m.refreshJobs()
			}
			return m, m.transferTickCmd()
		}
		return m, nil

	case "c":
		// Sweep all finished jobs (and their preserved partial data) at once.
		if n := m.transferMgr.ClearFinished(); n > 0 {
			m.setToast(fmt.Sprintf("Cleared %d finished transfer%s", n, pluralS(n)), false)
			m.refreshJobs()
		} else {
			m.setToast("No finished transfers to clear", false)
		}
		return m, m.transferTickCmd()
	}
	return m, nil
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// TerminateTransfers cancels any in-flight transfers and stops the manager.
// It is called when the SFTP session is torn down.
func (m *Model) TerminateTransfers() {
	m.logEditDirOnDisconnect()
	if m.transferMgr != nil {
		m.transferMgr.Close()
	}
}

func (m Model) visibleRows() int {
	h := m.height - 8 // account for headers, borders, footers
	if h < 5 {
		return 5
	}
	return h
}

// renderedVisibleRows returns the number of item rows renderPane shows for a
// pane at the current size, mirroring View()'s height accounting (footer,
// pane borders, header and column-header rows).
func (m Model) renderedVisibleRows() int {
	footerView := m.renderFooter()
	footerH := 0
	if footerView != "" {
		footerH = lipgloss.Height(footerView)
	}
	paneHeight := m.height - footerH - 2
	if paneHeight < 5 {
		paneHeight = 5
	}
	rows := paneHeight - 4
	if rows < 1 {
		rows = 1
	}
	return rows
}

// HandleClick processes a click inside this view at position (x, y), measured
// in terminal cells from the top-left of View()'s output (the application
// header row excluded), matching the on-screen layout.
//
// Clicking an item's "[ ]"/"[x]" mark toggles its selection; clicking a folder
// (or the ".." entry) navigates into it; clicking a file is a no-op for now.
// A click on an item also makes its pane active and moves the cursor there.
// The returned command runs the resulting action (e.g. loading the new
// directory listing), and ok reports whether the click landed on an item.
func (m *Model) HandleClick(x, y int) (tea.Cmd, bool) {
	if m.IsModalOpen() || m.width <= 0 || m.height <= 0 {
		return nil, false
	}

	availW := m.width - 5 // 2 left border + 1 middle space + 2 right border
	if availW < 20 {
		availW = 20
	}
	leftW := availW / 2
	rightW := availW - leftW

	// Pick the pane by x: the left pane's rendered width includes its two
	// border columns, followed by the one-column middle gap.
	paneType, paneX, contentW := PaneLocal, 0, leftW
	if x >= leftW+3 {
		paneType, paneX, contentW = PaneRemote, leftW+3, rightW
	}
	// Content area of the pane: one border column on each side. Clicks on
	// borders, the middle gap, or past the right edge belong to no item.
	if x < paneX+1 || x >= paneX+1+contentW {
		return nil, false
	}

	pane := m.getPane(paneType)
	if pane.Loading || pane.Err != nil || len(pane.Items) == 0 {
		return nil, false
	}

	// Item rows start below the pane's top border and its header plus
	// column-header rows (see renderPane).
	rel := y - 3
	if rel < 0 || rel >= m.renderedVisibleRows() {
		return nil, false
	}
	idx := pane.ScrollOffset + rel
	if idx >= len(pane.Items) {
		return nil, false
	}
	item := pane.Items[idx]

	// Clicking an item focuses it: activate the pane and move the cursor.
	m.activePane = paneType
	pane.Cursor = idx

	// The mark column is the first four content columns (renderColumns'
	// mark width); clicking the "[ ]"/"[x]" box toggles the selection.
	markStart := paneX + 1
	if x >= markStart && x < markStart+4 && !item.IsParent {
		if _, ok := pane.Selected[item.Path]; ok {
			delete(pane.Selected, item.Path)
		} else {
			pane.Selected[item.Path] = item
		}
		return nil, true
	}

	if item.IsParent {
		return m.navigateUp(paneType), true
	}
	if item.IsDir {
		return m.loadDirCmd(paneType, item.Path), true
	}

	// TODO: clicking a file does nothing for now; wire up the intended file
	// action here later (e.g. preview or quick upload/download).
	return nil, true
}

// loadDirCmd asynchronously reads the contents of a directory for local or remote pane.
func (m Model) loadDirCmd(p PaneType, targetPath string) tea.Cmd {
	return func() tea.Msg {
		if p == PaneLocal {
			items, err := readLocalDir(targetPath)
			return DirLoadedMsg{
				Pane:  PaneLocal,
				Path:  targetPath,
				Items: items,
				Err:   err,
			}
		}

		if m.client == nil {
			return DirLoadedMsg{
				Pane: PaneRemote,
				Path: targetPath,
				Err:  sftpclient.ErrConnectionLost,
			}
		}

		items, err := readRemoteDir(m.client, targetPath)
		return DirLoadedMsg{
			Pane:  PaneRemote,
			Path:  targetPath,
			Items: items,
			Err:   err,
		}
	}
}

// createDirCmd creates a new directory in the given pane.
func (m Model) createDirCmd(p PaneType, dirName string) tea.Cmd {
	return func() tea.Msg {
		if p == PaneLocal {
			target := filepath.Join(m.localPane.CurrentPath, dirName)
			err := os.MkdirAll(target, 0755)
			return FileOpDoneMsg{Pane: PaneLocal, Op: "Create folder", Path: target, Err: err}
		}

		if m.client == nil {
			return FileOpDoneMsg{Pane: PaneRemote, Op: "Create folder", Err: sftpclient.ErrConnectionLost}
		}

		target := path.Join(m.remotePane.CurrentPath, dirName)
		err := m.client.MkdirAll(target)
		return FileOpDoneMsg{Pane: PaneRemote, Op: "Create folder", Path: target, Err: err}
	}
}

// renameCmd renames a file or directory in the given pane.
func (m Model) renameCmd(p PaneType, oldPath, newName string) tea.Cmd {
	return func() tea.Msg {
		if p == PaneLocal {
			parent := filepath.Dir(oldPath)
			newPath := filepath.Join(parent, newName)
			err := os.Rename(oldPath, newPath)
			return FileOpDoneMsg{Pane: PaneLocal, Op: "Rename", Path: newPath, Err: err}
		}

		if m.client == nil {
			return FileOpDoneMsg{Pane: PaneRemote, Op: "Rename", Err: sftpclient.ErrConnectionLost}
		}

		parent := path.Dir(oldPath)
		newPath := path.Join(parent, newName)
		err := m.client.Rename(oldPath, newPath)
		return FileOpDoneMsg{Pane: PaneRemote, Op: "Rename", Path: newPath, Err: err}
	}
}

// chmodCmd changes file permissions.
func (m Model) chmodCmd(p PaneType, targetPath, modeStr string) tea.Cmd {
	return func() tea.Msg {
		modeVal, err := strconv.ParseUint(modeStr, 8, 32)
		if err != nil {
			return FileOpDoneMsg{Pane: p, Op: "Chmod", Path: targetPath, Err: fmt.Errorf("invalid octal mode: %w", err)}
		}
		mode := os.FileMode(modeVal)

		if p == PaneLocal {
			err = os.Chmod(targetPath, mode)
			return FileOpDoneMsg{Pane: PaneLocal, Op: "Chmod", Path: targetPath, Err: err}
		}

		if m.client == nil {
			return FileOpDoneMsg{Pane: PaneRemote, Op: "Chmod", Err: sftpclient.ErrConnectionLost}
		}

		err = m.client.Chmod(targetPath, mode)
		return FileOpDoneMsg{Pane: PaneRemote, Op: "Chmod", Path: targetPath, Err: err}
	}
}

// nameForID returns the first name mapped to id, or "" when the tables hold
// no such entry. Map iteration makes the pick arbitrary among uid/gid aliases.
func nameForID(table map[string]int, id int) string {
	for name, candidate := range table {
		if candidate == id {
			return name
		}
	}
	return ""
}

// nameTables loads the user and group name tables of the target system,
// ignoring read failures: callers fall back to numeric ids for whatever is
// missing.
func (m Model) nameTables(p PaneType) (users, groups map[string]int) {
	if data, err := m.readSystemFile(p, "/etc/passwd"); err == nil {
		users = parsePasswdTable(data)
	}
	if data, err := m.readSystemFile(p, "/etc/group"); err == nil {
		groups = parseGroupTable(data)
	}
	return users, groups
}

// currentOwnership builds a best-effort "user:group" prefill for the chown
// modal from the target's current owner. Names are resolved via the target
// system's passwd/group tables; ids without a matching name fall back to
// their numeric form, and the prefill is empty when the owner cannot be
// determined at all.
func (m Model) currentOwnership(p PaneType, targetPath string) string {
	uid, gid, err := m.statOwnerIDs(p, targetPath)
	if err != nil || uid < 0 || gid < 0 {
		return ""
	}

	users, groups := m.nameTables(p)
	userPart := nameForID(users, uid)
	if userPart == "" {
		userPart = strconv.Itoa(uid)
	}
	groupPart := nameForID(groups, gid)
	if groupPart == "" {
		groupPart = strconv.Itoa(gid)
	}
	return userPart + ":" + groupPart
}

// statOwnerIDs returns the numeric owner ids of a path on the target system.
func (m Model) statOwnerIDs(p PaneType, targetPath string) (uid, gid int, err error) {
	if p == PaneLocal {
		st, err := os.Lstat(targetPath)
		if err != nil {
			return 0, 0, err
		}
		stt, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, 0, fmt.Errorf("platform does not report file owners")
		}
		return int(stt.Uid), int(stt.Gid), nil
	}

	if m.client == nil {
		return 0, 0, sftpclient.ErrConnectionLost
	}
	info, err := m.client.Stat(targetPath)
	if err != nil {
		return 0, 0, err
	}
	// pkg/sftp exposes the raw STAT attributes (including UID/GID) through
	// os.FileInfo.Sys().
	if fs, ok := info.Sys().(*sftp.FileStat); ok {
		return int(fs.UID), int(fs.GID), nil
	}
	return 0, 0, fmt.Errorf("server does not report file owners")
}

// chownCmd changes the ownership of a target path. The spec is "user",
// ":group", "user" or "user:group"; each side may be a numeric id or a name
// resolved against the target system's passwd/group databases. Sides left
// empty are sent as -1, which os.Chown ignores and OpenSSH's SFTP server
// treats as "leave unchanged".
func (m Model) chownCmd(p PaneType, targetPath, spec string) tea.Cmd {
	return func() tea.Msg {
		users, groups, err := m.ownershipDatabases(p, spec)
		if err != nil {
			return FileOpDoneMsg{Pane: p, Op: "Chown", Path: targetPath, Err: err}
		}
		uid, gid, err := parseOwnership(spec, users, groups)
		if err != nil {
			return FileOpDoneMsg{Pane: p, Op: "Chown", Path: targetPath, Err: err}
		}

		if p == PaneLocal {
			err = os.Chown(targetPath, uid, gid)
			return FileOpDoneMsg{Pane: PaneLocal, Op: "Chown", Path: targetPath, Err: err}
		}

		if m.client == nil {
			return FileOpDoneMsg{Pane: PaneRemote, Op: "Chown", Err: sftpclient.ErrConnectionLost}
		}

		err = m.client.Chown(targetPath, uid, gid)
		return FileOpDoneMsg{Pane: PaneRemote, Op: "Chown", Path: targetPath, Err: err}
	}
}

// ownershipDatabases loads the user and group name tables of the target
// system, but only for sides of the spec that actually contain names needing
// lookup; numeric-only specs skip reading /etc/passwd and /etc/group.
func (m Model) ownershipDatabases(p PaneType, spec string) (users, groups map[string]int, err error) {
	userPart, groupPart, _ := strings.Cut(strings.TrimSpace(spec), ":")
	needsLookup := func(part string) bool { return part != "" && !isNumericID(part) }
	if !needsLookup(userPart) && !needsLookup(groupPart) {
		return nil, nil, nil
	}

	if needsLookup(userPart) {
		data, err := m.readSystemFile(p, "/etc/passwd")
		if err != nil {
			return nil, nil, fmt.Errorf("cannot read /etc/passwd: %w", err)
		}
		users = parsePasswdTable(data)
	}
	if needsLookup(groupPart) {
		data, err := m.readSystemFile(p, "/etc/group")
		if err != nil {
			return nil, nil, fmt.Errorf("cannot read /etc/group: %w", err)
		}
		groups = parseGroupTable(data)
	}
	return users, groups, nil
}

// readSystemFile reads a file from the target system: directly from disk for
// the local pane, over SFTP for the remote pane.
func (m Model) readSystemFile(p PaneType, path string) ([]byte, error) {
	if p == PaneLocal {
		return os.ReadFile(path)
	}
	if m.client == nil {
		return nil, sftpclient.ErrConnectionLost
	}
	f, err := m.client.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// parseOwnership resolves a "user:group" spec to numeric ids. Either side may
// be empty (-1, leave unchanged) or a numeric id; names are looked up in the
// passwd/group tables.
func parseOwnership(spec string, users, groups map[string]int) (uid, gid int, err error) {
	userPart, groupPart, _ := strings.Cut(strings.TrimSpace(spec), ":")
	if strings.Contains(groupPart, ":") {
		return 0, 0, fmt.Errorf("invalid ownership %q: expected user:group", spec)
	}
	if userPart == "" && groupPart == "" {
		return 0, 0, fmt.Errorf("invalid ownership %q: nothing to change", spec)
	}

	uid, err = resolveIDPart(userPart, users, "user")
	if err != nil {
		return 0, 0, err
	}
	gid, err = resolveIDPart(groupPart, groups, "group")
	if err != nil {
		return 0, 0, err
	}
	return uid, gid, nil
}

// resolveIDPart resolves one side of an ownership spec: empty means "leave
// unchanged" (-1), digits are taken as a numeric id, anything else is looked
// up in the name table.
func resolveIDPart(part string, table map[string]int, kind string) (int, error) {
	if part == "" {
		return -1, nil
	}
	if strings.HasPrefix(part, "-") {
		return 0, fmt.Errorf("invalid %s id %q", kind, part)
	}
	if isNumericID(part) {
		id, err := strconv.Atoi(part)
		if err != nil || id < 0 {
			return 0, fmt.Errorf("invalid %s id %q", kind, part)
		}
		return id, nil
	}
	id, ok := table[part]
	if !ok {
		return 0, fmt.Errorf("unknown %s %q", kind, part)
	}
	return id, nil
}

func isNumericID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parsePasswdTable builds a "name -> uid" map from /etc/passwd contents
// ("name:passwd:uid:...").
func parsePasswdTable(data []byte) map[string]int {
	return parseIDTable(data, 2)
}

// parseGroupTable builds a "name -> gid" map from /etc/group contents.
func parseGroupTable(data []byte) map[string]int {
	return parseIDTable(data, 2)
}

// parseIDTable parses passwd/group-style "name:...:id:..." lines into a map.
func parseIDTable(data []byte, idField int) map[string]int {
	table := make(map[string]int)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) <= idField {
			continue
		}
		if id, err := strconv.Atoi(fields[idField]); err == nil {
			table[fields[0]] = id
		}
	}
	return table
}

// deleteSelectedCmd removes the selected items (or item under cursor).
func (m Model) deleteSelectedCmd(p PaneType) tea.Cmd {
	pane := m.getPane(p)
	items := pane.SelectedItems()

	return func() tea.Msg {
		for _, it := range items {
			if p == PaneLocal {
				if it.IsDir {
					if err := os.RemoveAll(it.Path); err != nil {
						return FileOpDoneMsg{Pane: p, Op: "Delete", Path: it.Path, Err: err}
					}
				} else {
					if err := os.Remove(it.Path); err != nil {
						return FileOpDoneMsg{Pane: p, Op: "Delete", Path: it.Path, Err: err}
					}
				}
			} else {
				if m.client == nil {
					return FileOpDoneMsg{Pane: p, Op: "Delete", Err: sftpclient.ErrConnectionLost}
				}
				if it.IsDir {
					if err := removeRemoteTree(m.client, it.Path); err != nil {
						return FileOpDoneMsg{Pane: p, Op: "Delete", Path: it.Path, Err: err}
					}
				} else {
					if err := m.client.Remove(it.Path); err != nil {
						return FileOpDoneMsg{Pane: p, Op: "Delete", Path: it.Path, Err: err}
					}
				}
			}
		}
		return FileOpDoneMsg{Pane: p, Op: "Delete", Err: nil}
	}
}

// startTransfer enqueues the selected items as individual queue jobs and
// returns a command that kicks off progress polling.
func (m Model) startTransfer(t transfer.TransferType) tea.Cmd {
	if m.client == nil {
		return func() tea.Msg {
			return ShowToastMsg{Message: "SFTP connection lost", IsError: true}
		}
	}

	srcPane := &m.localPane
	dstPane := &m.remotePane
	if t == transfer.TransferDownload {
		srcPane = &m.remotePane
		dstPane = &m.localPane
	}

	selected := srcPane.SelectedItems()
	if len(selected) == 0 {
		return nil
	}
	items := append([]FileItem(nil), selected...)
	destDir := dstPane.CurrentPath
	mgr := m.transferMgr

	return func() tea.Msg {
		var lastErr error
		enqueued := 0
		for _, item := range items {
			var target string
			if t == transfer.TransferUpload {
				target = path.Join(destDir, filepath.Base(item.Path))
			} else {
				target = filepath.Join(destDir, path.Base(item.Path))
			}
			if _, err := mgr.Enqueue(t, item.Path, target); err != nil {
				if errors.Is(err, transfer.ErrDuplicateJob) {
					lastErr = fmt.Errorf("%s already in the queue", item.Name)
				} else {
					lastErr = fmt.Errorf("%s: %w", item.Name, err)
				}
				continue
			}
			enqueued++
		}
		if enqueued == 0 && lastErr != nil {
			return ShowToastMsg{Message: fmt.Sprintf("Transfer could not start: %v", lastErr), IsError: true}
		}
		return TransferTickMsg{}
	}
}

func readLocalDir(dirPath string) ([]FileItem, error) {
	cleanPath := filepath.Clean(dirPath)
	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		return nil, err
	}

	var items []FileItem

	// Prepend parent directory ".." if not at filesystem root
	parent := filepath.Dir(cleanPath)
	if parent != cleanPath {
		items = append(items, FileItem{
			Name:     "..",
			Path:     parent,
			IsDir:    true,
			IsParent: true,
		})
	}

	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}

		fullPath := filepath.Join(cleanPath, entry.Name())
		isSymlink := info.Mode()&os.ModeSymlink != 0
		isDir := entry.IsDir()

		if isSymlink {
			if targetInfo, err := os.Stat(fullPath); err == nil {
				isDir = targetInfo.IsDir()
			}
		}

		items = append(items, FileItem{
			Name:      entry.Name(),
			Path:      fullPath,
			IsDir:     isDir,
			IsSymlink: isSymlink,
			Size:      info.Size(),
			Mode:      info.Mode(),
			ModTime:   info.ModTime(),
		})
	}

	sortItems(items)
	return items, nil
}

func readRemoteDir(client *sftp.Client, dirPath string) ([]FileItem, error) {
	cleanPath := path.Clean(dirPath)
	entries, err := client.ReadDir(cleanPath)
	if err != nil {
		return nil, sftpclient.TranslateError(err)
	}

	var items []FileItem

	// Prepend parent directory ".." if not at remote root
	parent := path.Dir(cleanPath)
	if parent != cleanPath {
		items = append(items, FileItem{
			Name:     "..",
			Path:     parent,
			IsDir:    true,
			IsParent: true,
		})
	}

	for _, info := range entries {
		fullPath := path.Join(cleanPath, info.Name())
		isSymlink := info.Mode()&os.ModeSymlink != 0
		isDir := info.IsDir()

		items = append(items, FileItem{
			Name:      info.Name(),
			Path:      fullPath,
			IsDir:     isDir,
			IsSymlink: isSymlink,
			Size:      info.Size(),
			Mode:      info.Mode(),
			ModTime:   info.ModTime(),
		})
	}

	sortItems(items)
	return items, nil
}

func sortItems(items []FileItem) {
	sort.SliceStable(items, func(i, j int) bool {
		// ".." entry is always first
		if items[i].IsParent {
			return true
		}
		if items[j].IsParent {
			return false
		}
		// Directories come before files
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		// Alphabetical case-insensitive
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
}

func removeRemoteTree(client *sftp.Client, remoteDir string) error {
	walker := client.Walk(remoteDir)
	var paths []string
	for walker.Step() {
		if walker.Err() != nil {
			return walker.Err()
		}
		paths = append(paths, walker.Path())
	}

	// Delete in reverse order (children before parents)
	for i := len(paths) - 1; i >= 0; i-- {
		p := paths[i]
		if err := client.Remove(p); err != nil {
			_ = client.RemoveDirectory(p)
		}
	}
	return nil
}
