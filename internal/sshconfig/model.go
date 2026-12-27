package sshconfig

import (
	"fmt"
	"strings"
)

// ConnectionState represents the lifecycle status of an SSH connection.
type ConnectionState int

const (
	// StateDisconnected indicates no active master connection.
	StateDisconnected ConnectionState = iota
	// StateConnecting indicates connection and authentication in progress.
	StateConnecting
	// StateConnected indicates an active master connection ready for Shell/SFTP.
	StateConnected
	// StateLost indicates the master connection was unexpectedly terminated.
	StateLost
	// StateReconnecting indicates the master connection dropped unexpectedly
	// and the reconnect supervisor is retrying (automatic revival in progress).
	StateReconnecting
)

// String returns the human-readable name of the connection state.
func (s ConnectionState) String() string {
	switch s {
	case StateDisconnected:
		return "Disconnected"
	case StateConnecting:
		return "Connecting"
	case StateConnected:
		return "Connected"
	case StateLost:
		return "Lost"
	case StateReconnecting:
		return "Reconnecting"
	default:
		return "Unknown"
	}
}

// Badge returns the visual status badge with icon.
func (s ConnectionState) Badge() string {
	switch s {
	case StateDisconnected:
		return "[ ] Disconnected"
	case StateConnecting:
		return "[⟳] Connecting"
	case StateConnected:
		return "[✓] Connected"
	case StateLost:
		return "[!] Lost"
	case StateReconnecting:
		return "[⟳] Reconnecting"
	default:
		return "[?] Unknown"
	}
}

// Icon returns the short status symbol.
func (s ConnectionState) Icon() string {
	switch s {
	case StateDisconnected:
		return " "
	case StateConnecting:
		return "⟳"
	case StateConnected:
		return "✓"
	case StateLost:
		return "!"
	case StateReconnecting:
		return "⟳"
	default:
		return "?"
	}
}

// HostEntry represents a resolved SSH host entry parsed from ~/.ssh/config.
type HostEntry struct {
	// Alias is the matched Host pattern or alias name.
	Alias string `json:"alias"`

	// HostName is the real target hostname or IP address (defaults to Alias).
	HostName string `json:"hostname"`

	// User is the configured username or current system $USER.
	User string `json:"user"`

	// Port is the target SSH port (defaults to 22).
	Port int `json:"port"`

	// IdentityFiles is the list of configured key paths.
	IdentityFiles []string `json:"identity_files,omitempty"`

	// ProxyJump is the configured jump host string.
	ProxyJump string `json:"proxy_jump,omitempty"`

	// HostKeyAlias is the configured HostKeyAlias: the name used in
	// known_hosts lookups instead of HostName when set.
	HostKeyAlias string `json:"host_key_alias,omitempty"`

	// KnownHostsFile is the user known_hosts file (UserKnownHostsFile /
	// KnownHostsFile). Empty means ~/.ssh/known_hosts.
	KnownHostsFile string `json:"known_hosts_file,omitempty"`

	// GlobalKnownHostsFile is the configured GlobalKnownHostsFile. Empty means
	// the platform default (/etc/ssh/ssh_known_hosts, +...2 on Linux).
	GlobalKnownHostsFile string `json:"global_known_hosts_file,omitempty"`

	// HashKnownHosts enables writing hashed host entries when stui appends.
	HashKnownHosts bool `json:"hash_known_hosts,omitempty"`

	// StrictHostKeyChecking is the configured StrictHostKeyChecking value,
	// lowercased ("yes"/"no"/"ask"/"accept-new"). "no"/"off" makes stui stay
	// completely quiet about this host.
	StrictHostKeyChecking string `json:"strict_host_key_checking,omitempty"`

	// Forwards lists the per-host port forwarding rules configured for this
	// host (StuiForward / LocalForward / RemoteForward directives).
	Forwards []ForwardRule `json:"forwards,omitempty"`

	// RestoreCommand is the optional StuiRestore directive: a non-interactive
	// shell command stui runs on the new master connection after an automatic
	// reconnect succeeds (e.g. re-attach tmux). Empty when not configured.
	RestoreCommand string `json:"restore_command,omitempty"`

	// RawConfig stores all resolved or raw configuration options for this host.
	RawConfig map[string][]string `json:"raw_config,omitempty"`

	// ConnectionState tracks the runtime master connection status.
	ConnectionState ConnectionState `json:"connection_state"`
}

// Target returns the user@hostname:port connection string.
func (h HostEntry) Target() string {
	user := h.User
	if user == "" {
		user = "root"
	}
	host := h.HostName
	if host == "" {
		host = h.Alias
	}
	if h.Port > 0 && h.Port != 22 {
		return fmt.Sprintf("%s@%s:%d", user, host, h.Port)
	}
	return fmt.Sprintf("%s@%s", user, host)
}

// KnownHostName returns the name used for known_hosts lookups: HostKeyAlias
// when configured, otherwise HostName (falling back to Alias).
func (h HostEntry) KnownHostName() string {
	if h.HostKeyAlias != "" {
		return h.HostKeyAlias
	}
	if h.HostName != "" {
		return h.HostName
	}
	return h.Alias
}

// Get returns the first configured value for the given case-insensitive SSH config key.
func (h HostEntry) Get(key string) string {
	if h.RawConfig == nil {
		return ""
	}
	for k, v := range h.RawConfig {
		if strings.EqualFold(k, key) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// GetAll returns all configured values for the given case-insensitive SSH config key.
func (h HostEntry) GetAll(key string) []string {
	if h.RawConfig == nil {
		return nil
	}
	for k, v := range h.RawConfig {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

// TerminalType returns the terminal emulation type configured for this host
// via `SetEnv TERM=<type>` in the SSH config, or "" when not set.
func (h HostEntry) TerminalType() string {
	for _, kv := range h.GetAll("SetEnv") {
		for _, field := range strings.Fields(kv) {
			if v, ok := strings.CutPrefix(field, "TERM="); ok {
				return strings.Trim(v, `"'`)
			}
		}
	}
	return ""
}

// ValidationWarning represents a compatibility or lint warning detected in an SSH config.
type ValidationWarning struct {
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Directive string `json:"directive"`
	Message   string `json:"message"`
	Advice    string `json:"advice"`
}

// String returns formatted warning details.
func (w ValidationWarning) String() string {
	loc := ""
	if w.File != "" {
		loc = w.File
		if w.Line > 0 {
			loc = fmt.Sprintf("%s:%d", w.File, w.Line)
		}
		loc += ": "
	}
	return fmt.Sprintf("%s%s - %s (Advice: %s)", loc, w.Directive, w.Message, w.Advice)
}
