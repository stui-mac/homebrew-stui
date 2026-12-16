package sftpview

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/pkg/sftp"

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

	progress  progress.Model
	activeJob *transfer.TransferJob

	toastMsg     string
	toastIsError bool
	toastExpiry  time.Time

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
				m.localPane.ClearSelection()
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
				m.remotePane.ClearSelection()
				if m.remotePane.Cursor >= len(msg.Items) {
					m.remotePane.Cursor = 0
				}
				m.remotePane.AdjustScroll(m.visibleRows())
			} else {
				m.setToast(fmt.Sprintf("Remote dir error: %v", msg.Err), true)
			}
		}

	case TransferProgressMsg:
		m.activeJob = msg.Job
		if m.activeJob != nil && m.activeJob.TotalBytes > 0 {
			percent := float64(m.activeJob.TransferredBytes) / float64(m.activeJob.TotalBytes)
			cmds = append(cmds, m.progress.SetPercent(percent))
		}

	case TransferDoneMsg:
		m.activeJob = nil
		if msg.Err != nil {
			m.setToast(fmt.Sprintf("Transfer failed: %v", msg.Err), true)
		} else {
			m.setToast("Transfer completed successfully", false)
		}
		// Refresh both panes
		cmds = append(cmds,
			m.loadDirCmd(PaneLocal, m.localPane.CurrentPath),
			m.loadDirCmd(PaneRemote, m.remotePane.CurrentPath),
		)

	case FileOpDoneMsg:
		if msg.Err != nil {
			m.setToast(fmt.Sprintf("%s failed: %v", msg.Op, msg.Err), true)
		} else {
			m.setToast(fmt.Sprintf("%s succeeded", msg.Op), false)
		}
		cmds = append(cmds, m.loadDirCmd(msg.Pane, m.getPane(msg.Pane).CurrentPath))

	case ShowToastMsg:
		m.setToast(msg.Message, msg.IsError)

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

	case "c", "m":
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

	case "esc", "b", "B":
		if m.activeJob != nil {
			m.activeJob.Cancel()
			m.setToast("Cancelling transfer...", false)
			return m, nil
		}
		return m, func() tea.Msg {
			return SwitchToSSHPaneMsg{Host: m.host}
		}

	case "q":
		if m.activeJob != nil {
			m.activeJob.Cancel()
			m.setToast("Cancelling transfer...", false)
			return m, nil
		}
		return m, func() tea.Msg {
			return CloseSFTPMsg{Host: m.host}
		}
	}

	return m, nil
}

func (m Model) handleModalKey(msg tea.KeyMsg) (Model, tea.Cmd) {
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
		}

	case "y", "Y":
		if m.modal == ModalDeleteConfirm {
			m.modal = ModalNone
			return m, m.deleteSelectedCmd(m.activePane)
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

func (m *Model) setToast(msg string, isError bool) {
	m.toastMsg = msg
	m.toastIsError = isError
	m.toastExpiry = time.Now().Add(4 * time.Second)
}

func (m Model) visibleRows() int {
	h := m.height - 8 // account for headers, borders, footers
	if h < 5 {
		return 5
	}
	return h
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

func (m Model) startTransfer(t transfer.TransferType) tea.Cmd {
	if m.client == nil {
		return func() tea.Msg {
			return TransferDoneMsg{Err: sftpclient.ErrConnectionLost}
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

	destDir := dstPane.CurrentPath

	// Start asynchronous transfer loop
	return func() tea.Msg {
		ctx := context.Background()
		var lastJob *transfer.TransferJob

		for _, item := range selected {
			var err error
			if t == transfer.TransferUpload {
				targetRemote := path.Join(destDir, filepath.Base(item.Path))
				lastJob, err = m.transferMgr.Upload(ctx, item.Path, targetRemote, nil)
			} else {
				targetLocal := filepath.Join(destDir, path.Base(item.Path))
				lastJob, err = m.transferMgr.Download(ctx, item.Path, targetLocal, nil)
			}
			if err != nil {
				return TransferDoneMsg{Job: lastJob, Err: err}
			}
		}

		return TransferDoneMsg{Job: lastJob, Err: nil}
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
