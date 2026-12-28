package app

import (
	"time"

	"stui/internal/sftp/client"
	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/sessionhub"
	"stui/internal/ui/sftpview"
	"stui/internal/ui/shellrunner"
)

// Screen represents the active primary screen in the application.
type Screen int

const (
	ScreenHostList Screen = iota
	ScreenConnecting
	ScreenSessionHub
	ScreenSFTP
)

// AppConfig configures the stui application.
type AppConfig struct {
	ConfigPath string
	BundlePath string
	Version    string
	Debug      bool
	TargetHost string
	// Editor overrides the persisted editor preference at startup (the
	// -editor/-e command-line flag); empty means "keep whatever is saved".
	Editor string
	// SSHConfigPath overrides the SSH config file stui uses (the -config/-c
	// command-line flag). When set it replaces the persisted preference and
	// is saved back to settings; otherwise the persisted preference (if any)
	// wins over the built-in default. Empty means "use preference/default".
	SSHConfigPath string
}

// ServerSession holds all session, model, and client states for a connected host.
type ServerSession struct {
	Host          sshconfig.HostEntry
	MasterSession *master.MasterSession
	SessionHub    sessionhub.Model
	SFTPClient    *client.Client
	SFTPView      sftpview.Model
	Shell         *shellrunner.EmbeddedShell
	// Tmux is the embedded tmux client (separate from Shell so both stay
	// alive as their own tabs). Nil until the user opens the tmux tab.
	Tmux          *shellrunner.EmbeddedShell
	TmuxSupported bool
	// TmuxSessions caches the remote tmux session names for the tab's
	// session-switcher row; TmuxCurrent tracks which one the attached client
	// is showing.
	TmuxSessions []string
	TmuxCurrent  string
	HasSFTP      bool
	LastScreen   Screen

	// SFTPWasOpen remembers that the SFTP view was live when the master
	// connection dropped, so the revival pipeline re-opens the client over
	// the new master. DroppedAt records when the drop happened for the
	// "reconnected after Ns" summary, ReconnectAttempts the supervisor's
	// attempt count at revival time.
	SFTPWasOpen       bool
	DroppedAt         time.Time
	ReconnectAttempts int

	// ActiveForwards tracks port forwarding rules established on this host's
	// master connection, keyed by sshconfig.ForwardRule.Key() (direction +
	// spec). Stores the full rule so deleted rules can still be cancelled at
	// runtime (a deleted rule is gone from the config, so its spec must come
	// from here). Seeded with the OnLogin rules at connect time and updated
	// by runtime establish/cancel actions.
	ActiveForwards map[string]sshconfig.ForwardRule
}

// ForwardActionMsg requests establishing or cancelling a port forward on a
// host's live master connection. It is processed off the UI loop.
type ForwardActionMsg struct {
	Host   string
	Rule   sshconfig.ForwardRule
	Enable bool
}

// ForwardDoneMsg reports the result of a ForwardActionMsg.
type ForwardDoneMsg struct {
	Host   string
	Rule   sshconfig.ForwardRule
	Enable bool
	Err    error
}

// ScreenTabType specifies the type of screen or action represented by a tab.
type ScreenTabType int

const (
	TabTypeHosts ScreenTabType = iota
	TabTypeKeys
	TabTypeForwards
	TabTypeSSHSession
	TabTypeSSHShell
	TabTypeSFTP
	TabTypeTmux
)

// ScreenTab represents an individual navigable tab across servers and screens.
type ScreenTab struct {
	Index    int
	Type     ScreenTabType
	Host     string
	Screen   Screen
	Title    string
	IsActive bool
}

// NextScreenMsg switches to the next screen/server tab.
type NextScreenMsg struct{}

// PrevScreenMsg switches to the previous screen/server tab.
type PrevScreenMsg struct{}

// SwitchToTabMsg switches directly to a specific tab by index.
type SwitchToTabMsg struct {
	Index int
}

// SwitchToHostScreenMsg switches directly to a specific host and screen.
type SwitchToHostScreenMsg struct {
	Host   string
	Screen Screen
}

// SetToastMsg displays a transient notification or error banner.
type SetToastMsg struct {
	Message string
	IsError bool
	Timeout time.Duration
}

// ClearToastMsg clears the currently active toast banner.
type ClearToastMsg struct{}

// MasterStateMsg wraps an asynchronous state change from a MasterSession.
type MasterStateMsg struct {
	Update master.StateUpdate
}

// SFTPClientReadyMsg signals that the SFTP client pipeline was established.
type SFTPClientReadyMsg struct {
	Client *client.Client
	Host   string
}

// SFTPClientErrorMsg signals that an SFTP client connection failed to open.
type SFTPClientErrorMsg struct {
	Host string
	Err  error
}

// ReviveForwardsMsg reports the outcome of replaying a session's runtime
// (non-on-login) forwards after an automatic reconnect: on-login rules ride
// the relaunched master command, everything else is re-established via
// ForwardMgr.Enable.
type ReviveForwardsMsg struct {
	Host     string
	Restored int
	Total    int
	Errs     []string
}

// RestoreResultMsg reports the outcome of running a host's StuiRestore
// command on the revived master connection.
type RestoreResultMsg struct {
	Host    string
	Command string
	Output  string
	Err     error
}

// ImportYubiKeyFinishedMsg signals that the interactive YubiKey ssh-keygen shell process exited.
type ImportYubiKeyFinishedMsg struct {
	Err error
}

// KeyGenFinishedMsg signals that the interactive security key (-sk) ssh-keygen process exited.
type KeyGenFinishedMsg struct {
	Err     error
	Options sshkey.KeyGenOptions
}
