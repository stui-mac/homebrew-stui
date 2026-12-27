package hostlist

import (
	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
)

// ConnectMsg is dispatched when a user selects a host and presses Enter to initiate a master connection.
type ConnectMsg struct {
	Host sshconfig.HostEntry
}

// ReloadMsg is dispatched when a user presses 'r' to reload SSH configuration and keys from disk.
type ReloadMsg struct{}

// HostsLoadedMsg is dispatched when SSH hosts and warnings have been successfully loaded.
type HostsLoadedMsg struct {
	Hosts    []sshconfig.HostEntry
	Warnings []sshconfig.ValidationWarning
}

// KeysLoadedMsg is dispatched when SSH keys and identities have been loaded.
type KeysLoadedMsg struct {
	Keys []sshkey.SSHKey
}

// SaveHostMsg is dispatched when a user submits the HostFormDialog to create or edit a host.
type SaveHostMsg struct {
	Host          sshconfig.HostEntry
	OriginalAlias string
}

// AssignIdentityMsg is dispatched when a user assigns an identity file / key to an SSH host.
type AssignIdentityMsg struct {
	Alias        string
	IdentityPath string
}

// DeleteHostMsg is dispatched when a user confirms deleting a host.
type DeleteHostMsg struct {
	Alias string
}

// GenerateKeyMsg is dispatched when a user submits the KeyGenDialog to generate a new key.
type GenerateKeyMsg struct {
	Options sshkey.KeyGenOptions
}

// ImportYubiKeyMsg is dispatched when a user submits the ImportYubiKeyDialog to import keys from a YubiKey.
type ImportYubiKeyMsg struct {
	Options sshkey.ImportYubiKeyOptions
}

// DeleteKeyMsg is dispatched when a user confirms deleting an SSH key.
type DeleteKeyMsg struct {
	Path string
}

// CopyPublicKeyMsg is dispatched when a user requests copying a public key to clipboard.
type CopyPublicKeyMsg struct {
	Key sshkey.SSHKey
}

// LoadKeyToAgentMsg is dispatched when a user requests adding a key to ssh-agent.
type LoadKeyToAgentMsg struct {
	Path string
}

// SetHostStateMsg updates the ConnectionState of a specific host alias in the UI.
type SetHostStateMsg struct {
	Alias string
	State sshconfig.ConnectionState
}

// ErrorMsg indicates a failure during host operations or config reload.
type ErrorMsg struct {
	Err error
}

// AcceptHostKeyMsg is dispatched when the user accepts a new host key in the
// first-connect dialog; the app writes it to known_hosts and proceeds.
type AcceptHostKeyMsg struct {
	Host sshconfig.HostEntry
	Key  knownhosts.ProbedKey
}

// AbortHostKeyMsg is dispatched when the user cancels the accept or
// changed-key dialog; the app aborts the pending connection.
type AbortHostKeyMsg struct {
	Host sshconfig.HostEntry
}

// UpdateHostKeyMsg is dispatched when the user explicitly updates a changed
// stored key; the app replaces the entry and reconnects.
type UpdateHostKeyMsg struct {
	Host   sshconfig.HostEntry
	Stored []knownhosts.Entry
	Key    knownhosts.ProbedKey
}

// RemoveKnownHostEntryMsg is dispatched when the user deletes a known_hosts
// entry from the entry manager.
type RemoveKnownHostEntryMsg struct {
	Host  sshconfig.HostEntry
	Entry knownhosts.Entry
}

// CopyFingerprintMsg is dispatched when the user copies a fingerprint to the
// clipboard.
type CopyFingerprintMsg struct {
	Fingerprint string
}

// KnownHostsLoadedMsg carries known_hosts entries loaded for one host.
type KnownHostsLoadedMsg struct {
	Host    sshconfig.HostEntry
	Entries []knownhosts.Entry
}

// HostKeyBadgesScannedMsg carries the async known/new badge classification
// results for all configured hosts (alias -> "known"/"new").
type HostKeyBadgesScannedMsg struct {
	Statuses map[string]string
}

func (e ErrorMsg) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}
