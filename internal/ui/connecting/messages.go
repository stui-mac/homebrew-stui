package connecting

import (
	"stui/internal/sshconfig"
	"stui/internal/ui/shellrunner"
)

// CancelConnectMsg is emitted when the user decides to cancel an in-progress connection.
type CancelConnectMsg struct {
	Host string
}

// TerminalReadyMsg delivers the PTY-backed terminal of an in-flight master
// connection to the connecting screen so OpenSSH's interactive prompts
// (passwords, security keys, host key fingerprints) can be answered in-TUI.
type TerminalReadyMsg struct {
	Host string
	Term *shellrunner.EmbeddedTerminal
}

// ConnectionReadyMsg is emitted when the master connection is confirmed established.
type ConnectionReadyMsg struct {
	Host  string
	Entry sshconfig.HostEntry
}

// ConnectionFailedMsg is emitted when the master connection fails or exits abnormally.
type ConnectionFailedMsg struct {
	Host string
	Err  error
}
