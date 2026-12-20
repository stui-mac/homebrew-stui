package sftpview

import (
	"stui/internal/sftp/transfer"
)

// ReadDirMsg requests loading the directory contents for a specific pane.
type ReadDirMsg struct {
	Pane PaneType
	Path string
}

// DirLoadedMsg is delivered when a directory listing finishes loading.
type DirLoadedMsg struct {
	Pane  PaneType
	Path  string
	Items []FileItem
	Err   error
}

// TransferTickMsg re-polls the transfer manager for job state updates. It
// re-arms itself while any job is pending or running; the manager runs
// transfers on its own goroutines, so the UI pulls snapshots instead of
// receiving pushes.
type TransferTickMsg struct{}

// TransferProgressMsg delivers real-time progress updates for an active file transfer.
type TransferProgressMsg struct {
	Job *transfer.TransferJob
}

// TransferDoneMsg is delivered when a file or directory transfer operation finishes.
type TransferDoneMsg struct {
	Job *transfer.TransferJob
	Err error
}

// FileOpDoneMsg is delivered when a file operation (create dir, rename, delete, chmod) completes.
type FileOpDoneMsg struct {
	Pane PaneType
	Op   string
	Path string
	Err  error
}

// CloseSFTPMsg is emitted when the user exits the SFTP manager view.
type CloseSFTPMsg struct {
	Host string
}

// SwitchToSSHPaneMsg is emitted when the user switches from the SFTP view to the SSH session pane.
type SwitchToSSHPaneMsg struct {
	Host string
}

// NextScreenMsg is emitted when the user requests switching to the next screen tab.
type NextScreenMsg struct{}

// PrevScreenMsg is emitted when the user requests switching to the previous screen tab.
type PrevScreenMsg struct{}

// OpenShellFromSFTPMsg is emitted when the user requests launching an interactive shell directly from SFTP view.
type OpenShellFromSFTPMsg struct {
	Host string
}

// ShowToastMsg displays a transient notification or error banner in the view.
type ShowToastMsg struct {
	Message string
	IsError bool
}
