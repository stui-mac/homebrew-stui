package sessionhub

import (
	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// OpenShellMsg requests launching an interactive shell session for the active host.
type OpenShellMsg struct {
	Host       string
	SocketPath string
	Session    *master.MasterSession
}

// OpenTmuxMsg requests attaching to (or creating) the shared tmux session on
// the active host. Only emitted when the host provides tmux.
type OpenTmuxMsg struct {
	Host       string
	SocketPath string
	Session    *master.MasterSession
}

// LaunchSFTPMsg requests launching the dual-pane SFTP file manager for the active host.
type LaunchSFTPMsg struct {
	Host       string
	SocketPath string
	Session    *master.MasterSession
}

// OpenForwardsMsg requests opening the Port Forwards tab for the active
// host: the runtime -L/-R rules that ride its live master connection.
type OpenForwardsMsg struct {
	Host string
}

// DisconnectMsg requests tearing down the master connection for the active host.
type DisconnectMsg struct {
	Host string
}

// BackToHostListMsg requests returning to the host list while keeping connection in background.
type BackToHostListMsg struct{}

// NextScreenMsg requests navigating to the next screen tab.
type NextScreenMsg struct{}

// PrevScreenMsg requests navigating to the previous screen tab.
type PrevScreenMsg struct{}

// SetHostMsg updates the host metadata and session reference in the hub.
type SetHostMsg struct {
	Host    sshconfig.HostEntry
	Session *master.MasterSession
}
