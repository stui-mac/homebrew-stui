package app

import (
	"fmt"
	"log"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/helpfooter"
	"stui/internal/ui/hostlist"
)

// Known-hosts awareness (TASK-known-hosts-awareness): stui classifies hosts
// as known/new/changed before connecting, gates first connects behind an
// in-TUI fingerprint dialog, catches changed-key failures post-hoc from the
// OpenSSH banner, and lets the user manage entries from the host list ("k").
//
// The mode is advisory by default: OpenSSH keeps doing the actual enforcement
// with its own configured StrictHostKeyChecking; stui's dialogs only add
// visibility and recovery paths. Hosts the user configured
// StrictHostKeyChecking no/off for stay completely quiet.

// hostKeyProbedMsg carries the result of an async ssh-keyscan probe.
type hostKeyProbedMsg struct {
	Host sshconfig.HostEntry
	Keys []knownhosts.ProbedKey
	Err  error
}

// hostKeyGate returns the tea.Cmd to run before connecting to host, or nil to
// proceed immediately. It classifies the host from local known_hosts state
// and, for unknown hosts, kicks off an async keyscan probe that will open
// the accept dialog (probe failure degrades to a plain connect).
func (m *AppModel) hostKeyGate(host sshconfig.HostEntry) tea.Cmd {
	shc := strings.ToLower(strings.TrimSpace(host.StrictHostKeyChecking))
	if shc == "no" || shc == "off" {
		// The user opted out of host key checking for this host: no stui
		// dialogs, no regression of their workflow.
		return nil
	}

	files := m.knownHostsFilesFor(host)
	entries, err := knownhosts.Lookup(host.KnownHostName(), host.Port, files)
	if err != nil {
		log.Printf("[app] known_hosts lookup for %q failed: %v", host.Alias, err)
		return nil // never block a connect on lookup errors
	}
	if len(entries) > 0 {
		m.HostList.SetHostKeyStatus(host.Alias, "known")
		return nil
	}

	// Unknown to stui: probe the server's keys so the accept dialog can show
	// real fingerprints. Failure/timout degrades to the OpenSSH default flow.
	m.HostList.SetHostKeyStatus(host.Alias, "new")
	return m.probeHostKeysCmd(host)
}

// knownHostsFilesFor resolves the known_hosts files for a host, honoring the
// test override.
func (m *AppModel) knownHostsFilesFor(host sshconfig.HostEntry) []string {
	if m.hostKeyFilesOverride != nil {
		return m.hostKeyFilesOverride
	}
	return knownhosts.DefaultFiles(host.KnownHostsFile, host.GlobalKnownHostsFile)
}

// knownHostsUserFile resolves the file accepted/updated keys are written to,
// honoring the test override.
func (m *AppModel) knownHostsUserFile(host sshconfig.HostEntry) string {
	if m.hostKeyFilesOverride != nil && len(m.hostKeyFilesOverride) > 0 {
		return m.hostKeyFilesOverride[0]
	}
	return knownhosts.UserKnownHostsPath(host.KnownHostsFile)
}

// probeHostKeysCmd runs ssh-keyscan off the UI loop with a bounded timeout.
func (m *AppModel) probeHostKeysCmd(host sshconfig.HostEntry) tea.Cmd {
	bundlePath := ""
	if m.Bundle != nil {
		bundlePath = m.Bundle.Root()
	}
	return func() tea.Msg {
		keys, err := knownhosts.ProbeHost(host.KnownHostName(), host.Port, bundlePath, knownhosts.DefaultProbeTimeout)
		log.Printf("[app] keyscan probe for %q: %d keys (err=%v)", host.Alias, len(keys), err)
		return hostKeyProbedMsg{Host: host, Keys: keys, Err: err}
	}
}

// handleHostKeyProbedMsg routes a probe result: a changed-key failure (banner
// seen during a failed connect) opens the changed dialog; a first-connect
// probe opens the accept dialog; a failed probe lets the connect through
// untouched (passthrough = current UX).
func (m *AppModel) handleHostKeyProbedMsg(msg hostKeyProbedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	host := msg.Host

	if m.takeHostKeyBanner(host.Alias) {
		// Post-hoc path: OpenSSH already failed with the changed-key banner.
		stored := m.storedEntries(host)
		if msg.Err == nil && len(msg.Keys) > 0 && len(stored) > 0 {
			m.HostList.SetHostKeyStatus(host.Alias, "changed")
			m.HostList.OpenHostKeyChangedDialog(host, stored, msg.Keys[0])
			if m.ActiveScreen != ScreenHostList {
				m.ActiveScreen = ScreenHostList
				m.Footer.SetState(helpfooter.ScreenHostList)
				m.syncActivePointers()
			}
			return cmds
		}
		cmds = append(cmds, m.setToast("Host key verification failed and the probe could not complete", true, 5*time.Second))
		return cmds
	}

	if msg.Err != nil || len(msg.Keys) == 0 {
		// Degrade gracefully: no fingerprint, plain OpenSSH behavior.
		cmds = append(cmds, m.setToast(fmt.Sprintf("Could not probe host key for %s — using OpenSSH defaults", host.Alias), false, 3*time.Second))
		cmds = append(cmds, m.beginConnect(host)...)
		return cmds
	}

	// First connect to an unknown host: show the accept dialog. The connect
	// proceeds (via AcceptHostKeyMsg) only after explicit acceptance.
	m.HostList.SetHostKeyStatus(host.Alias, "new")
	m.HostList.OpenHostKeyAcceptDialog(host, msg.Keys)
	if m.ActiveScreen != ScreenHostList {
		m.ActiveScreen = ScreenHostList
		m.Footer.SetState(helpfooter.ScreenHostList)
		m.syncActivePointers()
	}
	return cmds
}

// storedEntries loads the effective (non-CA, non-ignored) stored entries for
// a host.
func (m *AppModel) storedEntries(host sshconfig.HostEntry) []knownhosts.Entry {
	files := m.knownHostsFilesFor(host)
	entries, err := knownhosts.Lookup(host.KnownHostName(), host.Port, files)
	if err != nil {
		log.Printf("[app] stored entry lookup for %q failed: %v", host.Alias, err)
		return nil
	}
	var effective []knownhosts.Entry
	for _, e := range entries {
		if e.Ignored || e.IsCA {
			continue
		}
		effective = append(effective, e)
	}
	return effective
}

// handleAcceptHostKeyMsg saves an accepted host key and proceeds with the
// connect. Acceptance writes to the user's known_hosts file (hashed-aware).
func (m *AppModel) handleAcceptHostKeyMsg(msg hostlist.AcceptHostKeyMsg) []tea.Cmd {
	host, key := msg.Host, msg.Key
	file := m.knownHostsUserFile(host)
	if err := knownhosts.AppendEntry(file, host.KnownHostName(), host.Port, key.KeyType, key.Key, host.HashKnownHosts); err != nil {
		log.Printf("[app] failed to save host key for %q: %v", host.Alias, err)
		return []tea.Cmd{m.setToast(fmt.Sprintf("Could not save host key: %v", err), true, 5*time.Second)}
	}
	log.Printf("[app] Saved host key for %q (%s %s) to %s", host.Alias, key.KeyType, key.Fingerprint, file)
	m.HostList.SetHostKeyStatus(host.Alias, "known")
	return m.beginConnect(host)
}

// handleUpdateHostKeyMsg replaces a changed stored key with the verified new
// one and reconnects. Never reached without explicit u+confirm in the dialog.
func (m *AppModel) handleUpdateHostKeyMsg(msg hostlist.UpdateHostKeyMsg) []tea.Cmd {
	host, key := msg.Host, msg.Key
	file := m.knownHostsUserFile(host)
	if err := knownhosts.ReplaceEntry(file, host.KnownHostName(), host.Port, msg.Stored, key.KeyType, key.Key, host.HashKnownHosts); err != nil {
		log.Printf("[app] failed to update host key for %q: %v", host.Alias, err)
		return []tea.Cmd{m.setToast(fmt.Sprintf("Could not update host key: %v", err), true, 5*time.Second)}
	}
	log.Printf("[app] Updated stored host key for %q to %s", host.Alias, key.Fingerprint)
	m.HostList.SetHostKeyStatus(host.Alias, "known")
	return m.beginConnect(host)
}

// handleAbortHostKeyMsg is the Esc path of the accept/changed dialogs: abort
// the pending connection, leave known_hosts untouched.
func (m *AppModel) handleAbortHostKeyMsg(msg hostlist.AbortHostKeyMsg) []tea.Cmd {
	log.Printf("[app] Host key dialog cancelled for %q", msg.Host.Alias)
	m.HostList.SetHostKeyStatus(msg.Host.Alias, "new")
	return []tea.Cmd{m.setToast(fmt.Sprintf("Connection to %s cancelled (host key not accepted)", msg.Host.Alias), false, 3*time.Second)}
}

// handleRemoveKnownHostEntryMsg deletes a known_hosts entry and refreshes the
// host's badge.
func (m *AppModel) handleRemoveKnownHostEntryMsg(msg hostlist.RemoveKnownHostEntryMsg) []tea.Cmd {
	if err := knownhosts.RemoveEntry(msg.Entry); err != nil {
		return []tea.Cmd{m.setToast(fmt.Sprintf("Failed to remove entry: %v", err), true, 4*time.Second)}
	}
	status := "new"
	if len(m.storedEntries(msg.Host)) > 0 {
		status = "known"
	}
	m.HostList.SetHostKeyStatus(msg.Host.Alias, status)
	return []tea.Cmd{m.setToast("Removed known_hosts entry", false, 2*time.Second)}
}

// handleCopyFingerprintMsg copies a fingerprint via the OSC 52 + system
// clipboard path.
func (m *AppModel) handleCopyFingerprintMsg(msg hostlist.CopyFingerprintMsg) []tea.Cmd {
	if err := sshkey.CopyToClipboard(msg.Fingerprint); err != nil {
		return []tea.Cmd{m.setToast(fmt.Sprintf("Copy failed: %v", err), true, 3*time.Second)}
	}
	return []tea.Cmd{m.setToast("Fingerprint copied to clipboard", false, 2*time.Second)}
}

// noteHostKeyBanner records that OpenSSH printed its changed-key warning (or
// the generic verification-failure line) on a host's connect PTY.
func (m *AppModel) noteHostKeyBanner(alias string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hostKeyBanner == nil {
		m.hostKeyBanner = map[string]bool{}
	}
	m.hostKeyBanner[strings.ToLower(alias)] = true
}

// takeHostKeyBanner atomically reads and clears the banner flag.
func (m *AppModel) takeHostKeyBanner(alias string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hostKeyBanner == nil {
		return false
	}
	v := m.hostKeyBanner[strings.ToLower(alias)]
	delete(m.hostKeyBanner, strings.ToLower(alias))
	return v
}

// looksLikeHostKeyFailure scans a PTY output chunk for OpenSSH's host key
// verification failure signatures.
func looksLikeHostKeyFailure(chunk string) bool {
	return strings.Contains(chunk, "REMOTE HOST IDENTIFICATION HAS CHANGED") ||
		strings.Contains(chunk, "Host key verification failed")
}
