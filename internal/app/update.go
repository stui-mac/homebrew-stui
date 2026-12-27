package app

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/connecting"
	"stui/internal/ui/forwardview"
	"stui/internal/ui/helpfooter"
	"stui/internal/ui/hostlist"
	"stui/internal/ui/sessionhub"
	"stui/internal/ui/sftpview"
	"stui/internal/ui/shellrunner"
)

// Update handles top-level routing of messages across screens.
func (m *AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	app := model.(*AppModel)
	app.syncHostStates()
	return app, cmd
}

// update dispatches a message to its handler. Handlers come in three flavors:
//
//   - fallthrough handlers return []tea.Cmd whose commands are appended and
//     the message continues to delegateToScreen (the default Bubble Tea
//     pattern, e.g. MasterStateMsg);
//   - "mixed" handlers return ([]tea.Cmd, bool): the bool reports an early
//     return, in which case the batch of cmds is returned directly and screen
//     delegation is skipped;
//   - always-early handlers (mouse, always-returning keys, tab switches)
//     return a single tea.Cmd and update() returns it immediately.
func (m *AppModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width = msg.Width
		m.Height = msg.Height
		m.Footer.SetWidth(msg.Width)
		m.updateLayoutSizes()
		m.HostList.SetHosts(m.HostList.Hosts())
		m.syncActivePointers()

	case SetToastMsg:
		cmds = append(cmds, m.setToast(msg.Message, msg.IsError, msg.Timeout))

	case ClearToastMsg:
		if time.Now().After(m.ToastExpiry) {
			m.ToastMessage = ""
		}

	case MasterStateMsg:
		cmds = append(cmds, m.handleMasterStateMsg(msg)...)

	case connecting.ConnectionFailedMsg:
		cmds = append(cmds, m.handleConnectionFailedMsg(msg)...)

	case connecting.TerminalReadyMsg:
		cmds = append(cmds, m.handleTerminalReadyMsg(msg)...)

	case hostlist.ConnectMsg:
		sub, early := m.handleConnectMsg(msg)
		if early {
			if len(sub) == 0 {
				return m, nil
			}
			return m, tea.Batch(sub...)
		}
		cmds = append(cmds, sub...)

	case hostKeyProbedMsg:
		cmds = append(cmds, m.handleHostKeyProbedMsg(msg)...)

	case hostlist.AcceptHostKeyMsg:
		cmds = append(cmds, m.handleAcceptHostKeyMsg(msg)...)

	case hostlist.UpdateHostKeyMsg:
		cmds = append(cmds, m.handleUpdateHostKeyMsg(msg)...)

	case hostlist.AbortHostKeyMsg:
		cmds = append(cmds, m.handleAbortHostKeyMsg(msg)...)

	case hostlist.RemoveKnownHostEntryMsg:
		cmds = append(cmds, m.handleRemoveKnownHostEntryMsg(msg)...)

	case hostlist.CopyFingerprintMsg:
		cmds = append(cmds, m.handleCopyFingerprintMsg(msg)...)

	case forwardview.SavedMsg:
		cmds = append(cmds, m.handleSaveForwardsMsg(msg)...)

	case forwardview.ToggleMsg:
		cmds = append(cmds, m.handleToggleForwardMsg(msg)...)

	case forwardview.CopyProxyMsg:
		cmds = append(cmds, m.handleCopyProxyMsg(msg)...)

	case ForwardDoneMsg:
		cmds = append(cmds, m.handleForwardDoneMsg(msg)...)

	case ReviveForwardsMsg:
		cmds = append(cmds, m.handleReviveForwardsMsg(msg)...)

	case RestoreResultMsg:
		cmds = append(cmds, m.handleRestoreResultMsg(msg)...)

	case hostlist.SaveHostMsg:
		cmds = append(cmds, m.handleSaveHostMsg(msg)...)

	case hostlist.AssignIdentityMsg:
		cmds = append(cmds, m.handleAssignIdentityMsg(msg)...)

	case hostlist.DeleteHostMsg:
		cmds = append(cmds, m.handleDeleteHostMsg(msg)...)

	case hostlist.GenerateKeyMsg:
		sub, early := m.handleGenerateKeyMsg(msg)
		if early {
			return m, tea.Batch(sub...)
		}
		cmds = append(cmds, sub...)

	case hostlist.ImportYubiKeyMsg:
		sub, early := m.handleImportYubiKeyMsg(msg)
		if early {
			return m, tea.Batch(sub...)
		}
		cmds = append(cmds, sub...)

	case ImportYubiKeyFinishedMsg:
		cmds = append(cmds, m.handleImportYubiKeyFinishedMsg(msg)...)

	case KeyGenFinishedMsg:
		cmds = append(cmds, m.handleKeyGenFinishedMsg(msg)...)

	case hostlist.DeleteKeyMsg:
		cmds = append(cmds, m.handleDeleteKeyMsg(msg)...)

	case hostlist.CopyPublicKeyMsg:
		cmds = append(cmds, m.handleCopyPublicKeyMsg(msg)...)

	case hostlist.LoadKeyToAgentMsg:
		cmds = append(cmds, m.handleLoadKeyToAgentMsg(msg)...)

	case connecting.CancelConnectMsg:
		cmds = append(cmds, m.handleCancelConnectMsg(msg)...)

	case sessionhub.OpenShellMsg:
		return m, m.handleOpenShellMsg(msg)

	case sessionhub.OpenTmuxMsg:
		return m, m.handleOpenTmuxMsg(msg)

	case sessionhub.OpenForwardsMsg:
		return m, m.handleOpenForwardsMsg(msg)

	case tmuxTickMsg:
		cmds = append(cmds, m.handleTmuxTickMsg()...)

	case shellrunner.TmuxSessionsMsg:
		cmds = append(cmds, m.handleTmuxSessionsMsg(msg)...)

	case shellrunner.TmuxActionResultMsg:
		cmds = append(cmds, m.handleTmuxActionResultMsg(msg)...)

	case shellrunner.TmuxAvailableMsg:
		cmds = append(cmds, m.handleTmuxAvailableMsg(msg)...)

	case shellrunner.TerminalOutputMsg:
		cmds = append(cmds, m.handleTerminalOutputMsg(msg)...)

	case shellrunner.ClipboardCopyMsg:
		cmds = append(cmds, m.handleClipboardCopyMsg(msg))

	case shellrunner.TerminalExitedMsg:
		cmds = append(cmds, m.handleTerminalExitedMsg(msg)...)

	case shellrunner.ShellFinishedMsg:
		cmds = append(cmds, m.handleShellFinishedMsg(msg)...)

	case shellrunner.ShellDropDetectedMsg:
		cmds = append(cmds, m.handleShellDropDetectedMsg(msg)...)

	case sessionhub.LaunchSFTPMsg:
		sub, early := m.handleLaunchSFTPMsg(msg)
		if early {
			if len(sub) == 0 {
				return m, nil
			}
			return m, tea.Batch(sub...)
		}
		cmds = append(cmds, sub...)

	case sftpview.SwitchToSSHPaneMsg:
		cmds = append(cmds, m.handleSwitchToSSHPaneMsg(msg)...)

	case sftpview.OpenShellFromSFTPMsg:
		return m, m.handleOpenShellFromSFTPMsg(msg)

	case SFTPClientReadyMsg:
		cmds = append(cmds, m.handleSFTPClientReadyMsg(msg)...)

	case SFTPClientErrorMsg:
		cmds = append(cmds, m.handleSFTPClientErrorMsg(msg)...)

	case sftpview.CloseSFTPMsg:
		cmds = append(cmds, m.handleCloseSFTPMsg(msg)...)

	case sessionhub.DisconnectMsg:
		cmds = append(cmds, m.handleDisconnectMsg(msg)...)

	case sessionhub.BackToHostListMsg:
		cmds = append(cmds, m.handleBackToHostListMsg()...)

	case NextScreenMsg, sessionhub.NextScreenMsg, sftpview.NextScreenMsg:
		return m, m.NextTab()

	case PrevScreenMsg, sessionhub.PrevScreenMsg, sftpview.PrevScreenMsg:
		return m, m.PrevTab()

	case SwitchToTabMsg:
		tabs := m.Tabs()
		for _, t := range tabs {
			if t.Index == msg.Index {
				return m, m.SwitchToTab(t)
			}
		}
		if msg.Index >= 0 && msg.Index < len(tabs) {
			return m, m.SwitchToTab(tabs[msg.Index])
		}

	case SwitchToHostScreenMsg:
		if msg.Screen == ScreenHostList {
			m.ActiveScreen = ScreenHostList
			m.Footer.SetState(helpfooter.ScreenHostList)
			return m, nil
		}
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
			m.ActiveHost = msg.Host
			m.ActiveScreen = msg.Screen
			sess.LastScreen = msg.Screen
			m.syncActivePointers()
			if msg.Screen == ScreenSFTP {
				m.Footer.SetState(helpfooter.ScreenSFTP)
			} else {
				m.Footer.SetState(helpfooter.ScreenSessionHub)
			}
		}

	case tea.MouseMsg:
		return m, m.handleMouseMsg(msg)

	case tea.KeyMsg:
		if cmd, early := m.handleKeyMsg(msg); early {
			return m, cmd
		}
	}

	cmds = append(cmds, m.delegateToScreen(msg)...)
	return m, tea.Batch(cmds...)
}

// delegateToScreen forwards the message to the sub-model of the active screen.
// Window-resize messages are translated to the content-area size the active
// sub-model renders into.
func (m *AppModel) delegateToScreen(msg tea.Msg) []tea.Cmd {
	var cmds []tea.Cmd
	appendCmd := func(cmd tea.Cmd) {
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	resized := m.sizeMsg(msg)

	switch m.ActiveScreen {
	case ScreenHostList:
		// While the Port Forwards tab is active, esc/q closes the embedded
		// view (the host list then falls back to its Hosts tab). Send the
		// user back to that host's SSH session tab instead, so the forwards
		// tab behaves like the other per-session screens; the Hosts-tab
		// fallback stands when no SSH session tab exists.
		wasForwards := m.ActiveTabType == TabTypeForwards && m.HostList.ActiveTab() == hostlist.TabForwards
		fwAlias, _ := m.connectedForwardHost()
		var cmd tea.Cmd
		m.HostList, cmd = m.HostList.Update(resized)
		appendCmd(cmd)
		if wasForwards && m.HostList.ActiveTab() != hostlist.TabForwards {
			for _, t := range m.Tabs() {
				if t.Type == TabTypeSSHSession && t.Host == fwAlias {
					appendCmd(m.SwitchToTab(t))
					break
				}
			}
		}

	case ScreenConnecting:
		var cmd tea.Cmd
		m.Connecting, cmd = m.Connecting.Update(resized)
		appendCmd(cmd)

	case ScreenSessionHub:
		var cmd tea.Cmd
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			sess.SessionHub, cmd = sess.SessionHub.Update(resized)
			m.SessionHub = sess.SessionHub
		} else {
			m.SessionHub, cmd = m.SessionHub.Update(resized)
		}
		appendCmd(cmd)

	case ScreenSFTP:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			var cmd tea.Cmd
			sess.SFTPView, cmd = sess.SFTPView.Update(resized)
			appendCmd(cmd)
		}
	}
	return cmds
}

// sizeMsg converts a terminal resize into the content-area size for embedded
// sub-models, passing every other message through unchanged.
func (m *AppModel) sizeMsg(msg tea.Msg) tea.Msg {
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()}
	}
	return msg
}

// trackSessionOrder appends hostAlias to SessionOrder unless it is already
// tracked there.
func (m *AppModel) trackSessionOrder(alias string) {
	for _, a := range m.SessionOrder {
		if a == alias {
			return
		}
	}
	m.SessionOrder = append(m.SessionOrder, alias)
}

// ---------------------------------------------------------------------------
// Connection lifecycle
// ---------------------------------------------------------------------------

// handleMasterStateMsg reacts to ControlMaster lifecycle transitions.
func (m *AppModel) handleMasterStateMsg(msg MasterStateMsg) []tea.Cmd {
	var cmds []tea.Cmd
	hostAlias := msg.Update.Host
	log.Printf("[app] MasterStateMsg: host=%q state=%v err=%v", hostAlias, msg.Update.State, msg.Update.Err)

	if msg.Update.State == master.StateConnected && msg.Update.Revived {
		// Automatic reconnect succeeded: the session object survived the
		// blip, so run the revival pipeline instead of creating a session.
		cmds = append(cmds, m.handleRevivedMsg(msg)...)
	} else if msg.Update.State == master.StateConnected {
		// Single-connection policy (defense in depth): if a session for a
		// different host somehow came up while another is live, drop the
		// older one so exactly one connection remains.
		if _, isCurrent := m.Sessions[hostAlias]; !isCurrent && len(m.Sessions) > 0 {
			if cmd := m.disconnectAllSessions(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		m.HostList.SetHostState(hostAlias, sshconfig.StateConnected)

		// Find host entry (alias matching is case-insensitive, consistent
		// with matchHost).
		hostEntry := sshconfig.HostEntry{Alias: hostAlias}
		if h := findHost(m.HostList.Hosts(), hostAlias); h != nil {
			hostEntry = *h
		} else if m.SelectedHost != nil && strings.EqualFold(m.SelectedHost.Alias, hostAlias) {
			hostEntry = *m.SelectedHost
		}

		session, _ := m.MasterManager.GetSession(hostAlias)
		contentH := m.contentHeight()
		hub := sessionhub.New(hostEntry, session, m.Width, contentH)
		sess := &ServerSession{
			Host:          hostEntry,
			MasterSession: session,
			SessionHub:    hub,
			LastScreen:    ScreenSessionHub,
		}
		m.Sessions[hostAlias] = sess
		m.trackSessionOrder(hostAlias)

		// On-login forwarding rules rode the master command as -L/-R flags,
		// so they count as established from the start.
		sess.ActiveForwards = seedOnLoginForwards(hostEntry.Forwards)

		m.ActiveHost = hostAlias
		m.ActiveScreen = ScreenSessionHub
		m.ActiveTabType = TabTypeSSHSession
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSessionHub)
		cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Connected to %s", hostAlias), false, 3*time.Second))
		if session != nil {
			cmds = append(cmds, m.listenSessionStateCmd(session))
			// Probe the host for tmux in the background; the result gates
			// the tmux tab and the hub's [T] action.
			bundlePath := ""
			if m.Bundle != nil {
				bundlePath = m.Bundle.Root()
			}
			cmds = append(cmds, shellrunner.DetectTmux(session, bundlePath))
		}
	} else if msg.Update.State == master.StateLost || msg.Update.State == master.StateDisconnected {
		m.HostList.SetHostState(hostAlias, sshconfig.StateDisconnected)
		// Dynamic forwards live in muxed helper ssh clients owned by the
		// master: kill any leftovers so no tunnel process survives the
		// disconnect.
		m.ForwardMgr.KillHelpers(hostAlias)
		if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
			if sess.SFTPClient != nil {
				_ = sess.SFTPClient.Close()
				sess.SFTPClient = nil
			}
		}
		// If the session was already removed (e.g. a deliberate disconnect
		// as part of the single-connection policy), the late state event is
		// just teardown noise — no user-facing error.
		_, wasTracked := m.Sessions[hostAlias]
		m.removeSession(hostAlias)
		if m.ActiveScreen == ScreenConnecting && m.connectingHost == hostAlias {
			// The attempt is over: leave the connecting screen instead of
			// stranding the user on a dead spinner with no way out.
			m.leaveConnectingScreen()
			if m.takeHostKeyBanner(hostAlias) {
				// OpenSSH rejected the server's host key (changed banner):
				// probe the server and open the changed-key dialog with
				// old-vs-new fingerprints instead of a dead-end toast.
				hostEntry := sshconfig.HostEntry{Alias: hostAlias}
				if h := findHost(m.HostList.Hosts(), hostAlias); h != nil {
					hostEntry = *h
				} else if m.SelectedHost != nil && strings.EqualFold(m.SelectedHost.Alias, hostAlias) {
					hostEntry = *m.SelectedHost
				}
				cmds = append(cmds, m.probeHostKeysCmd(hostEntry))
			} else {
				errMsg := "Connection dropped"
				if msg.Update.Err != nil {
					errMsg = msg.Update.Err.Error()
				}
				cmds = append(cmds, m.setToast(fmt.Sprintf("Connection failed: %s", errMsg), true, 5*time.Second))
			}
		} else if wasTracked {
			// Give-up/cancel/auth escalation from the reconnect supervisor
			// lands here too: StateLost is only emitted once the supervisor
			// has stopped retrying, so this remains the single teardown UX.
			toastMsg := fmt.Sprintf("Connection lost to %s", hostAlias)
			switch {
			case errors.Is(msg.Update.Err, master.ErrReconnectCancelled):
				toastMsg = fmt.Sprintf("Reconnecting to %s cancelled", hostAlias)
			case errors.Is(msg.Update.Err, master.ErrAuthRequired):
				toastMsg = fmt.Sprintf("Reconnect to %s needs interactive authentication — reconnect manually", hostAlias)
			}
			cmds = append(cmds, m.setToast(toastMsg, true, 5*time.Second))
		}
	} else if msg.Update.State == master.StateReconnecting {
		// The supervisor is retrying: keep the session object (and its
		// forward set) alive, freeze the SFTP client, and show progress.
		cmds = append(cmds, m.handleReconnectingMsg(msg)...)
	} else {
		// Intermediate states (e.g. Connecting): keep the state listener
		// chain alive, otherwise the following StateConnected would never
		// be consumed and the app would hang on the connecting screen.
		if session, ok := m.MasterManager.GetSession(hostAlias); ok {
			cmds = append(cmds, m.listenSessionStateCmd(session))
		}
	}
	return cmds
}

// handleConnectionFailedMsg reports a connect attempt that failed before the
// master process even started (bad ssh binary, session creation error, ...).
// Without this the message was silently dropped and the connecting screen
// spun forever.
func (m *AppModel) handleConnectionFailedMsg(msg connecting.ConnectionFailedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Connection to %q failed to start: %v", msg.Host, msg.Err)
	m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
	errMsg := "connection failed"
	if msg.Err != nil {
		errMsg = msg.Err.Error()
	}
	if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host {
		m.leaveConnectingScreen()
	}
	cmds = append(cmds, m.setToast(fmt.Sprintf("Connection failed: %s", errMsg), true, 5*time.Second))
	return cmds
}

// handleTerminalReadyMsg attaches the terminal of an in-flight connection.
func (m *AppModel) handleTerminalReadyMsg(msg connecting.TerminalReadyMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Terminal attached for in-flight connection to %q", msg.Host)
	if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host {
		m.Connecting.SetTerminal(msg.Term)
		cmds = append(cmds, m.listenTerminalEvents(msg.Term))
		if session, ok := m.MasterManager.GetSession(msg.Host); ok {
			cmds = append(cmds, m.listenSessionStateCmd(session))
		}
	}
	return cmds
}

// handleConnectMsg starts (or joins) a connection attempt for a host picked
// from the host list. The bool reports an early return.
func (m *AppModel) handleConnectMsg(msg hostlist.ConnectMsg) ([]tea.Cmd, bool) {
	log.Printf("[app] User selected host to connect: %s", msg.Host.Alias)
	var cmds []tea.Cmd
	// An attempt for this host is already in flight: stay on the
	// connecting screen instead of restarting it. Restarting would
	// cancel the in-progress ssh and fail with ErrAlreadyRunning.
	if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host.Alias {
		return nil, true
	}
	// If host is already connected, switch to its active screen directly
	if sess, ok := m.Sessions[msg.Host.Alias]; ok && sess != nil {
		m.ActiveHost = msg.Host.Alias
		targetScreen := sess.LastScreen
		if targetScreen != ScreenSFTP || sess.SFTPClient == nil {
			targetScreen = ScreenSessionHub
		}
		m.ActiveScreen = targetScreen
		m.syncActivePointers()
		if targetScreen == ScreenSFTP {
			m.Footer.SetState(helpfooter.ScreenSFTP)
		} else {
			m.Footer.SetState(helpfooter.ScreenSessionHub)
		}
		cmds = append(cmds, m.setToast(fmt.Sprintf("Switched to active session for %s", msg.Host.Alias), false, 2*time.Second))
		return cmds, true
	}

	// Known-hosts gate (advisory): unknown hosts get a keyscan probe and an
	// in-TUI accept dialog before connecting; hosts with stored keys proceed
	// as today. Probe failures never block the connect.
	if gate := m.hostKeyGate(msg.Host); gate != nil {
		h := msg.Host
		m.SelectedHost = &h
		return []tea.Cmd{gate}, true
	}

	cmds = append(cmds, m.beginConnect(msg.Host)...)
	return cmds, false
}

// beginConnect tears down any live session (single-connection policy) and
// moves to the connecting screen with a fresh master connection attempt.
func (m *AppModel) beginConnect(host sshconfig.HostEntry) []tea.Cmd {
	var cmds []tea.Cmd
	if cmd := m.disconnectAllSessions(); cmd != nil {
		cmds = append(cmds, cmd)
	}

	h := host
	m.SelectedHost = &h
	m.connectingHost = host.Alias
	m.ActiveScreen = ScreenConnecting
	m.Connecting = connecting.New(host, m.Width, m.contentHeight())
	m.Footer.SetState(helpfooter.ScreenConnecting)
	cmds = append(cmds, m.Connecting.Init(), m.startConnectCmd(host))
	return cmds
}

// handleCancelConnectMsg aborts an in-flight connection attempt.
func (m *AppModel) handleCancelConnectMsg(msg connecting.CancelConnectMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] User canceled connecting to host: %s", msg.Host)
	m.mu.Lock()
	if cancel, ok := m.connectCancels[msg.Host]; ok {
		// Cancelling the context kills the ssh process via
		// exec.CommandContext; this never blocks.
		cancel()
		delete(m.connectCancels, msg.Host)
	}
	m.mu.Unlock()

	// MasterManager.Stop waits for process termination and can block for
	// seconds on a hung ssh; run it off the UI loop so esc/q feels instant.
	if msg.Host != "" {
		mgr := m.MasterManager
		host := msg.Host
		cmds = append(cmds, func() tea.Msg {
			_ = mgr.Stop(host)
			return nil
		})
	}

	m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
	m.leaveConnectingScreen()
	cmds = append(cmds, m.setToast("Connection cancelled", false, 2*time.Second))
	return cmds
}

// handleDisconnectMsg tears down the master connection for a host.
func (m *AppModel) handleDisconnectMsg(msg sessionhub.DisconnectMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Disconnecting from host %q", msg.Host)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		if sess.SFTPClient != nil {
			_ = sess.SFTPClient.Close()
			sess.SFTPClient = nil
			// Stop any in-flight transfer jobs before the session goes away.
			sess.SFTPView.TerminateTransfers()
		}
	}
	_ = m.MasterManager.Stop(msg.Host)
	m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
	m.removeSession(msg.Host)
	cmds = append(cmds, m.setToast(fmt.Sprintf("Disconnected from %s", msg.Host), false, 3*time.Second))
	return cmds
}

// handleShellDropDetectedMsg flags a host whose master connection was lost
// after its interactive shell exited.
func (m *AppModel) handleShellDropDetectedMsg(msg shellrunner.ShellDropDetectedMsg) []tea.Cmd {
	log.Printf("[app] Drop detected after shell exit for host %q: %v", msg.Host, msg.Err)
	m.HostList.SetHostState(msg.Host, sshconfig.StateLost)
	return []tea.Cmd{m.setToast(fmt.Sprintf("Master connection to %s dropped", msg.Host), true, 5*time.Second)}
}

// ---------------------------------------------------------------------------
// Host list: config & key management
// ---------------------------------------------------------------------------

func (m *AppModel) handleSaveHostMsg(msg hostlist.SaveHostMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Saving host entry %q (original=%q)", msg.Host.Alias, msg.OriginalAlias)
	// The host form does not edit port forwarding rules: carry the existing
	// rules over so saving a host never wipes its forwards.
	if len(msg.Host.Forwards) == 0 {
		if orig := findHost(m.HostList.Hosts(), msg.OriginalAlias); orig != nil {
			msg.Host.Forwards = orig.Forwards
		}
	}
	saved, err := sshconfig.SaveHostEntry(m.Config.ConfigPath, msg.Host, msg.OriginalAlias)
	if err != nil {
		log.Printf("[app] Error saving host %q: %v", msg.Host.Alias, err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to save host: %v", err), true, 4*time.Second))
	} else {
		cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Host %q saved", saved.Alias), false, 3*time.Second))
		cmds = append(cmds, m.HostList.ReloadCmd())
	}
	return cmds
}

func (m *AppModel) handleAssignIdentityMsg(msg hostlist.AssignIdentityMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Assigning identity %q to host %q", msg.IdentityPath, msg.Alias)
	var err error
	if msg.IdentityPath == "" {
		cfg, loadErr := sshconfig.LoadConfig(m.Config.ConfigPath)
		if loadErr != nil {
			err = loadErr
		} else if h, _ := sshconfig.FindHost(cfg, msg.Alias); h != nil {
			h.IdentityFiles = nil
			_, err = sshconfig.SaveHostEntry(m.Config.ConfigPath, *h, msg.Alias)
		}
	} else {
		err = sshconfig.AssignIdentityToHost(m.Config.ConfigPath, msg.Alias, msg.IdentityPath)
	}
	if err != nil {
		log.Printf("[app] Error assigning identity to host %q: %v", msg.Alias, err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to assign identity: %v", err), true, 4*time.Second))
	} else {
		if msg.IdentityPath == "" {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Cleared identity file for %s", msg.Alias), false, 3*time.Second))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Assigned %s to %s", msg.IdentityPath, msg.Alias), false, 3*time.Second))
		}
		cmds = append(cmds, m.HostList.ReloadCmd())
	}
	return cmds
}

func (m *AppModel) handleDeleteHostMsg(msg hostlist.DeleteHostMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Deleting host entry %q", msg.Alias)
	err := sshconfig.DeleteHostEntry(m.Config.ConfigPath, msg.Alias)
	if err != nil {
		log.Printf("[app] Error deleting host %q: %v", msg.Alias, err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to delete host: %v", err), true, 4*time.Second))
	} else {
		cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Host %q deleted", msg.Alias), false, 3*time.Second))
		cmds = append(cmds, m.HostList.ReloadCmd())
	}
	return cmds
}

// handleGenerateKeyMsg generates an SSH key. Security-key (-sk) types need an
// interactive terminal (physical touch, possibly PIN entry), so the TTY is
// handed over to ssh-keygen and the app resumes on KeyGenFinishedMsg. The
// bool reports the early ExecProcess return.
func (m *AppModel) handleGenerateKeyMsg(msg hostlist.GenerateKeyMsg) ([]tea.Cmd, bool) {
	log.Printf("[app] Generating SSH key (type=%s, file=%s)", msg.Options.Type, msg.Options.Filename)
	bundleRoot := m.bundlePath()
	var cmds []tea.Cmd
	// Memory hygiene: drop the reference to the passphrase as soon as the
	// generation has been dispatched (Go strings are immutable; this only
	// releases stui's own copy of the reference, hence best-effort).
	defer func() { msg.Options.Passphrase = "" }()

	if sshkey.IsFIDOKeyType(msg.Options.Type) {
		cmd, buildErr := sshkey.BuildKeyGenShellCmd(msg.Options, bundleRoot)
		if buildErr != nil {
			log.Printf("[app] Error building interactive keygen command: %v", buildErr)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Key generation failed: %v", buildErr), true, 5*time.Second))
			return cmds, false
		}
		return []tea.Cmd{tea.ExecProcess(cmd, func(err error) tea.Msg {
			return KeyGenFinishedMsg{Err: err, Options: msg.Options}
		})}, true
	}

	key, err := sshkey.GenerateKey(msg.Options, bundleRoot)
	if err != nil {
		log.Printf("[app] Error generating key: %v", err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Key generation failed: %v", err), true, 5*time.Second))
	} else {
		cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Generated %s key: %s", key.ShortType, key.Path), false, 4*time.Second))
		cmds = append(cmds, m.HostList.ReloadKeysCmd())
	}
	return cmds, false
}

// handleImportYubiKeyMsg launches the interactive YubiKey import shell. The
// bool reports the early ExecProcess return.
func (m *AppModel) handleImportYubiKeyMsg(msg hostlist.ImportYubiKeyMsg) ([]tea.Cmd, bool) {
	log.Printf("[app] Importing SSH keys from YubiKey in shell (mode=%s, targetDir=%s)", msg.Options.Mode, msg.Options.TargetDir)
	bundleRoot := m.bundlePath()
	var cmds []tea.Cmd
	cmd, err := sshkey.BuildImportYubiKeyShellCmd(msg.Options, bundleRoot)
	if err != nil {
		log.Printf("[app] Error building YubiKey import shell command: %v", err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to launch import shell: %v", err), true, 5*time.Second))
		return cmds, false
	}
	return []tea.Cmd{tea.ExecProcess(cmd, func(err error) tea.Msg {
		return ImportYubiKeyFinishedMsg{Err: err}
	})}, true
}

func (m *AppModel) handleImportYubiKeyFinishedMsg(msg ImportYubiKeyFinishedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] YubiKey import shell finished (err=%v)", msg.Err)
	cmds = append(cmds, m.HostList.ReloadKeysCmd())
	if msg.Err != nil {
		cmds = append(cmds, m.setToast(fmt.Sprintf("YubiKey import finished: %v", msg.Err), true, 4*time.Second))
	} else {
		cmds = append(cmds, m.setToast("✓ YubiKey import finished", false, 4*time.Second))
	}
	return cmds
}

func (m *AppModel) handleKeyGenFinishedMsg(msg KeyGenFinishedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Interactive security key generation finished (err=%v)", msg.Err)
	// Memory hygiene: release the passphrase reference carried by the message.
	msg.Options.Passphrase = ""
	cmds = append(cmds, m.HostList.ReloadKeysCmd())
	if msg.Err != nil {
		cmds = append(cmds, m.setToast(fmt.Sprintf("Security key generation failed: %v", msg.Err), true, 5*time.Second))
	} else {
		cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Generated %s key: %s", sshkey.FormatShortType(msg.Options.Type), msg.Options.Filename), false, 4*time.Second))
	}
	return cmds
}

func (m *AppModel) handleDeleteKeyMsg(msg hostlist.DeleteKeyMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Deleting SSH key %q", msg.Path)
	err := sshkey.DeleteKey(msg.Path)
	if err != nil {
		log.Printf("[app] Error deleting key %q: %v", msg.Path, err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to delete key: %v", err), true, 4*time.Second))
	} else {
		cmds = append(cmds, m.setToast("✓ Key deleted", false, 3*time.Second))
		cmds = append(cmds, m.HostList.ReloadKeysCmd())
	}
	return cmds
}

func (m *AppModel) handleCopyPublicKeyMsg(msg hostlist.CopyPublicKeyMsg) []tea.Cmd {
	log.Printf("[app] Copying public key to clipboard for %q", msg.Key.Path)
	pubKeyStr := sshkey.GetPublicKeyForInsertion(msg.Key)
	if pubKeyStr == "" {
		return []tea.Cmd{m.setToast("No public key found for key", true, 3*time.Second)}
	}
	if err := sshkey.CopyToClipboard(pubKeyStr); err != nil {
		log.Printf("[app] Error copying public key to clipboard: %v", err)
		return []tea.Cmd{m.setToast(fmt.Sprintf("Failed to copy public key: %v", err), true, 4*time.Second)}
	}
	return []tea.Cmd{m.setToast(fmt.Sprintf("✓ Copied %s public key to clipboard", msg.Key.ShortType), false, 3*time.Second)}
}

func (m *AppModel) handleLoadKeyToAgentMsg(msg hostlist.LoadKeyToAgentMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Loading SSH key %q to agent", msg.Path)
	err := sshkey.AddKeyToAgent(msg.Path, m.bundlePath())
	if err != nil {
		log.Printf("[app] Error loading key to agent: %v", err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("ssh-add error: %v", err), true, 4*time.Second))
	} else {
		cmds = append(cmds, m.setToast("✓ Key loaded into ssh-agent", false, 3*time.Second))
		cmds = append(cmds, m.HostList.ReloadKeysCmd())
	}
	return cmds
}

// ---------------------------------------------------------------------------
// Embedded shell & tmux
// ---------------------------------------------------------------------------

func (m *AppModel) handleOpenShellMsg(msg sessionhub.OpenShellMsg) tea.Cmd {
	log.Printf("[app] Opening embedded shell for host %q (socket=%s)", msg.Host, msg.SocketPath)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		return m.openEmbeddedShell(sess)
	}
	return nil
}

func (m *AppModel) handleOpenTmuxMsg(msg sessionhub.OpenTmuxMsg) tea.Cmd {
	log.Printf("[app] Opening embedded tmux for host %q (socket=%s)", msg.Host, msg.SocketPath)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		return m.openTmuxShell(sess)
	}
	return nil
}

// handleOpenForwardsMsg jumps to the Port Forwards tab of the connected
// host, triggered by the "[P] Forwards" button/hotkey on the session hub.
// The tab is only offered while a master connection is live (see Tabs);
// this hub button is the shortcut from the connection info view.
func (m *AppModel) handleOpenForwardsMsg(msg sessionhub.OpenForwardsMsg) tea.Cmd {
	log.Printf("[app] Opening Port Forwards tab from session hub for host %q", msg.Host)
	if sess, ok := m.Sessions[msg.Host]; !ok || sess == nil {
		return nil
	}
	for _, t := range m.Tabs() {
		if t.Type == TabTypeForwards && t.Host == msg.Host {
			return m.SwitchToTab(t)
		}
	}
	return nil
}

func (m *AppModel) handleOpenShellFromSFTPMsg(msg sftpview.OpenShellFromSFTPMsg) tea.Cmd {
	hostAlias := msg.Host
	if hostAlias == "" {
		hostAlias = m.ActiveHost
	}
	log.Printf("[app] Opening embedded shell directly from SFTP pane for host %q", hostAlias)
	if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
		return m.openEmbeddedShell(sess)
	}
	return nil
}

// handleTmuxTickMsg performs the periodic refresh of the remote tmux session
// list. The ticker stops itself once no session has a live tmux client
// anymore; opening a tmux tab re-arms it via ensureTmuxTicker.
func (m *AppModel) handleTmuxTickMsg() []tea.Cmd {
	var cmds []tea.Cmd
	active := false
	for _, sess := range m.Sessions {
		if sess != nil && sess.Tmux != nil && !sess.Tmux.Exited() {
			active = true
			cmds = append(cmds, shellrunner.ListTmuxSessions(sess.MasterSession, m.bundlePath()))
		}
	}
	if active {
		cmds = append(cmds, m.tmuxTickCmd())
	} else {
		m.tmuxTickerOn = false
	}
	return cmds
}

func (m *AppModel) handleTmuxSessionsMsg(msg shellrunner.TmuxSessionsMsg) []tea.Cmd {
	var cmds []tea.Cmd
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		if msg.Err != nil {
			log.Printf("[app] Failed to list tmux sessions on %q: %v", msg.Host, msg.Err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("tmux session list failed: %v", msg.Err), true, 4*time.Second))
		} else {
			sess.TmuxSessions = msg.Sessions
			// Keep the menu highlight inside a possibly shrunk list.
			if m.tmuxMenu && m.tmuxMenuIdx >= len(msg.Sessions) && len(msg.Sessions) > 0 {
				m.tmuxMenuIdx = len(msg.Sessions) - 1
			}
			// Self-heal the tracked current session: if it vanished
			// (closed outside stui), fall back to the first entry.
			found := false
			for _, s := range msg.Sessions {
				if s == sess.TmuxCurrent {
					found = true
					break
				}
			}
			if !found && len(msg.Sessions) > 0 {
				sess.TmuxCurrent = msg.Sessions[0]
			}
		}
	}
	return cmds
}

func (m *AppModel) handleTmuxActionResultMsg(msg shellrunner.TmuxActionResultMsg) []tea.Cmd {
	var cmds []tea.Cmd
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		if msg.Err != nil {
			log.Printf("[app] tmux action failed on %q: %v", msg.Host, msg.Err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("tmux: %v", msg.Err), true, 4*time.Second))
		} else if msg.Current != "" {
			sess.TmuxCurrent = msg.Current
		}
		// Refresh the session row after every action.
		cmds = append(cmds, shellrunner.ListTmuxSessions(sess.MasterSession, m.bundlePath()))
	}
	return cmds
}

func (m *AppModel) handleTmuxAvailableMsg(msg shellrunner.TmuxAvailableMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] tmux probe result for host %q: available=%v", msg.Host, msg.Available)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		sess.TmuxSupported = msg.Available
		sess.SessionHub.SetTmuxSupported(msg.Available)
		if m.ActiveHost == msg.Host {
			m.syncActivePointers()
			m.syncFooterState()
		}
		if msg.Available {
			cmds = append(cmds, m.setToast(fmt.Sprintf("tmux detected on %s — press T for a persistent session", msg.Host), false, 4*time.Second))
		}
	}
	return cmds
}

func (m *AppModel) handleTerminalOutputMsg(msg shellrunner.TerminalOutputMsg) []tea.Cmd {
	// Terminal content changed; the next View render picks it up.
	return []tea.Cmd{m.listenTerminalEvents(msg.Term)}
}

// handleClipboardCopyMsg copies text captured from an OSC 52 sequence emitted
// by an embedded terminal program (tmux copies completed mouse selections
// this way) to the local clipboard and re-registers the terminal's event
// listener.
func (m *AppModel) handleClipboardCopyMsg(msg shellrunner.ClipboardCopyMsg) tea.Cmd {
	var listen tea.Cmd
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		for _, sh := range []*shellrunner.EmbeddedShell{sess.Tmux, sess.Shell} {
			if sh != nil && !sh.Exited() {
				listen = m.listenShellCmd(sh)
				break
			}
		}
	}
	if strings.TrimSpace(msg.Text) == "" {
		return listen
	}
	if err := shellrunner.CopyTextToClipboard(msg.Text); err != nil {
		log.Printf("[app] OSC 52 clipboard copy failed on host %q: %v", msg.Host, err)
		return tea.Batch(listen, m.setToast(err.Error(), true, 2*time.Second))
	}
	log.Printf("[app] OSC 52 mouse-copied %d chars from tmux on host %q", len([]rune(msg.Text)), msg.Host)
	cmd := m.setToast(fmt.Sprintf("Copied %d characters to clipboard", len([]rune(msg.Text))), false, 2*time.Second)
	return tea.Batch(listen, cmd)
}

func (m *AppModel) handleTerminalExitedMsg(msg shellrunner.TerminalExitedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Embedded shell finished for host %q (detached=%v, err=%v)", msg.Host, msg.Detached, msg.Err)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		if sess.Shell == msg.Shell {
			sess.Shell = nil
		}
		if sess.Tmux == msg.Shell {
			sess.Tmux = nil
			sess.TmuxSessions = nil
		}
	}
	if m.ActiveHost == msg.Host && (m.ActiveTabType == TabTypeSSHShell || m.ActiveTabType == TabTypeTmux) {
		m.ActiveTabType = TabTypeSSHSession
		m.Footer.SetState(helpfooter.ScreenSessionHub)
	}
	if msg.Detached {
		cmds = append(cmds, m.setToast(fmt.Sprintf("Detached from shell on %s", msg.Host), false, 2*time.Second))
	} else {
		session := m.masterSessionFor(msg.Host)
		bundlePath := ""
		if session != nil && session.Bundle() != nil {
			bundlePath = session.Bundle().Root()
		} else if m.Bundle != nil {
			bundlePath = m.Bundle.Root()
		}
		checkCmd := shellrunner.HandleShellFinished(
			shellrunner.ShellFinishedMsg{Host: msg.Host, Err: msg.Err},
			session, bundlePath,
		)
		if checkCmd != nil {
			cmds = append(cmds, checkCmd)
		}
	}
	return cmds
}

func (m *AppModel) handleShellFinishedMsg(msg shellrunner.ShellFinishedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] Interactive shell finished for host %q (err=%v)", msg.Host, msg.Err)
	m.ActiveTabType = TabTypeSSHSession
	session := m.masterSessionFor(msg.Host)
	bundlePath := ""
	if session != nil && session.Bundle() != nil {
		bundlePath = session.Bundle().Root()
	} else if m.Bundle != nil {
		bundlePath = m.Bundle.Root()
	}
	if checkCmd := shellrunner.HandleShellFinished(msg, session, bundlePath); checkCmd != nil {
		cmds = append(cmds, checkCmd)
	}
	return cmds
}

// ---------------------------------------------------------------------------
// SFTP
// ---------------------------------------------------------------------------

// handleLaunchSFTPMsg launches or switches to the SFTP view. The bool reports
// an early return when an existing client is merely re-focused.
func (m *AppModel) handleLaunchSFTPMsg(msg sessionhub.LaunchSFTPMsg) ([]tea.Cmd, bool) {
	log.Printf("[app] Launching/Switching SFTP session for host %q (socket=%s)", msg.Host, msg.SocketPath)
	if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
		m.ActiveHost = msg.Host
		sess.LastScreen = ScreenSFTP
		if sess.SFTPClient != nil {
			m.ActiveScreen = ScreenSFTP
			m.syncActivePointers()
			m.Footer.SetState(helpfooter.ScreenSFTP)
			return nil, true
		}
	}
	return []tea.Cmd{m.launchSFTPCmd(msg.Host, msg.SocketPath, msg.Session)}, false
}

func (m *AppModel) handleSFTPClientReadyMsg(msg SFTPClientReadyMsg) []tea.Cmd {
	var cmds []tea.Cmd
	log.Printf("[app] SFTP client ready for host %q", msg.Host)
	sess, ok := m.Sessions[msg.Host]
	if !ok || sess == nil {
		sess = &ServerSession{
			Host:       sshconfig.HostEntry{Alias: msg.Host},
			LastScreen: ScreenSFTP,
		}
		m.Sessions[msg.Host] = sess
		m.trackSessionOrder(msg.Host)
	}
	sess.SFTPClient = msg.Client
	sess.SFTPView = sftpview.New(msg.Client.Client, msg.Host, "", "", m.Width, m.contentHeight())
	if m.Prefs != nil {
		sess.SFTPView.SetPrefs(m.Prefs)
	}
	sess.HasSFTP = true
	sess.LastScreen = ScreenSFTP

	m.ActiveHost = msg.Host
	m.ActiveScreen = ScreenSFTP
	m.ActiveTabType = TabTypeSFTP
	m.syncActivePointers()
	m.Footer.SetState(helpfooter.ScreenSFTP)
	cmds = append(cmds, sess.SFTPView.Init())
	return cmds
}

func (m *AppModel) handleSFTPClientErrorMsg(msg SFTPClientErrorMsg) []tea.Cmd {
	log.Printf("[app] SFTP client error for host %q: %v", msg.Host, msg.Err)
	return []tea.Cmd{m.setToast(fmt.Sprintf("Failed to launch SFTP: %v", msg.Err), true, 5*time.Second)}
}

func (m *AppModel) handleCloseSFTPMsg(msg sftpview.CloseSFTPMsg) []tea.Cmd {
	hostAlias := msg.Host
	if hostAlias == "" {
		hostAlias = m.ActiveHost
	}
	log.Printf("[app] Closing SFTP view for host %q", hostAlias)
	if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
		if sess.SFTPClient != nil {
			_ = sess.SFTPClient.Close()
			sess.SFTPClient = nil
			// Stop any in-flight transfer jobs before the session goes away.
			sess.SFTPView.TerminateTransfers()
		}
		sess.HasSFTP = false
		sess.LastScreen = ScreenSessionHub
	}
	m.ActiveScreen = ScreenSessionHub
	m.ActiveTabType = TabTypeSSHSession
	m.syncActivePointers()
	m.Footer.SetState(helpfooter.ScreenSessionHub)
	return nil
}

func (m *AppModel) handleSwitchToSSHPaneMsg(msg sftpview.SwitchToSSHPaneMsg) []tea.Cmd {
	hostAlias := msg.Host
	if hostAlias == "" {
		hostAlias = m.ActiveHost
	}
	log.Printf("[app] Switching to SSH session pane from SFTP for host %q", hostAlias)
	m.ActiveHost = hostAlias
	m.ActiveScreen = ScreenSessionHub
	m.ActiveTabType = TabTypeSSHSession
	if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
		sess.LastScreen = ScreenSessionHub
	}
	m.syncActivePointers()
	m.Footer.SetState(helpfooter.ScreenSessionHub)
	return nil
}

func (m *AppModel) handleBackToHostListMsg() []tea.Cmd {
	log.Printf("[app] Returning to host list view")
	m.ActiveScreen = ScreenHostList
	// Land on the Hosts tab explicitly: without this the host list would
	// keep whichever management tab (e.g. Keys) was active before the SSH
	// session was opened, so "q" on the SSH tab sometimes surfaced Keys.
	m.HostList.SetActiveTab(hostlist.TabHosts)
	m.ActiveTabType = TabTypeHosts
	m.Footer.SetState(helpfooter.ScreenHostList)
	return nil
}

// ---------------------------------------------------------------------------
// Input: mouse & keyboard
// ---------------------------------------------------------------------------

// handleMouseMsg routes pointer events; it always consumes the message.
func (m *AppModel) handleMouseMsg(msg tea.MouseMsg) tea.Cmd {
	// Left-click on the header row (y == 0) activates the tab beneath the
	// pointer. The header is never part of the embedded terminal pane
	// (which starts below it), so the event does not fall through.
	if msg.Y == 0 && msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		if tab, ok := m.headerTabAt(msg.X); ok && !tab.IsActive {
			log.Printf("[app] mouse-selected tab %d (%s) on host %q", tab.Index, tab.Title, m.ActiveHost)
			return m.SwitchToTab(tab)
		}
		return nil
	}
	// Left-click on the tmux session bar (the row directly below the
	// header on the tmux tab) attaches the embedded client to the clicked
	// session. The terminal pane starts below the bar, so the event never
	// falls through.
	if m.ActiveTabType == TabTypeTmux && msg.Y == tmuxBarRow &&
		msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		if !m.tmuxMenu && !m.tmuxDialog {
			if sess := m.Sessions[m.ActiveHost]; sess != nil && sess.Tmux != nil {
				if name, ok := m.tmuxBarSessionAt(sess, msg.X); ok && name != sess.TmuxCurrent {
					log.Printf("[app] mouse-attached to tmux session %q on host %q", name, sess.Host.Alias)
					return tea.Batch(
						shellrunner.SwitchTmuxSession(sess.MasterSession, m.bundlePath(), name),
						m.listenShellCmd(sess.Tmux),
					)
				}
			}
			return nil
		}
	}
	// Left-clicks on the host-list screen act directly on the row under the
	// pointer, mirroring the keyboard bindings of the active tab: a host row
	// connects, a key row opens the public-key viewer. The header occupies
	// row 0, so the host-list view starts at row 1.
	if m.ActiveScreen == ScreenHostList &&
		msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		if host, ok := m.HostList.HostAtPoint(msg.Y - 1); ok {
			log.Printf("[app] mouse-clicked host %q on host list, connecting", host.Alias)
			cmds, _ := m.handleConnectMsg(hostlist.ConnectMsg{Host: host})
			return tea.Batch(cmds...)
		}
		if key, ok := m.HostList.KeyAtPoint(msg.Y - 1); ok {
			log.Printf("[app] mouse-clicked key %q on keys list, opening viewer", key.Path)
			m.HostList.OpenViewKeyDialogFor(key)
			return nil
		}
	}

	// Left-click on an action button of the session hub dashboard — the pane
	// shown once the master connection is up — runs that operation, mirroring
	// the keyboard hotkeys. The header occupies row 0, so the hub view starts
	// at row 1.
	if m.ActiveScreen == ScreenSessionHub && m.sessionHubDashboardVisible() &&
		msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		hub := &m.SessionHub
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			hub = &sess.SessionHub
		}
		if cmd, ok := hub.ClickActionAt(msg.X, msg.Y-1); ok {
			log.Printf("[app] mouse-clicked session hub action button")
			return cmd
		}
	}

	// Left-clicks in the SFTP dual-pane manager act on the item under the
	// pointer: the "[ ]"/"[x]" box toggles the mark, a folder (or "..")
	// navigates into it, files are a no-op for now. The app header occupies
	// row 0, so the SFTP view starts at row 1.
	if m.ActiveScreen == ScreenSFTP &&
		msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			if cmd, ok := sess.SFTPView.HandleClick(msg.X, msg.Y-1); ok {
				return cmd
			}
		}
	}

	// handleTerminalMouse operates on the receiver (pointer) and always
	// returns m, so only its command is propagated.
	_, cmd := m.handleTerminalMouse(msg)
	return cmd
}

// sessionHubDashboardVisible reports whether the session hub dashboard is the
// pane currently on screen. It mirrors the ScreenSessionHub branch of View():
// an embedded shell, a live tmux client, the tmux menu or the tmux name dialog
// all take the pane over from the dashboard.
func (m *AppModel) sessionHubDashboardVisible() bool {
	if m.tmuxMenu || m.tmuxDialog {
		return false
	}
	sess, ok := m.Sessions[m.ActiveHost]
	if !ok || sess == nil {
		return true
	}
	if m.ActiveTabType == TabTypeSSHShell && sess.Shell != nil && !sess.Shell.Exited() {
		return false
	}
	if m.ActiveTabType == TabTypeTmux && sess.Tmux != nil && !sess.Tmux.Exited() {
		return false
	}
	return true
}

// handleKeyMsg routes keyboard input. The bool reports whether the key was
// fully consumed (early return); unconsumed keys fall through to screen
// delegation so sub-models can see them.
func (m *AppModel) handleKeyMsg(msg tea.KeyMsg) (tea.Cmd, bool) {
	// While a secret-paste confirmation is pending it owns the keyboard:
	// nothing reaches the embedded terminal or the global shortcuts.
	if cmd, handled := m.pasteWarnKey(msg); handled {
		return cmd, true
	}
	// While the "new tmux session" name dialog is open it owns all
	// keyboard input — nothing reaches the embedded terminal or the
	// global shortcuts.
	if m.tmuxDialog {
		return m.tmuxDialogKey(msg), true
	}
	// While the tmux session menu (F5) is open, navigation keys move the
	// highlight and Enter attaches; nothing reaches the embedded terminal.
	if m.tmuxMenu {
		return m.tmuxMenuKey(msg), true
	}
	// When an embedded terminal (shell or tmux) is focused, route all keys
	// to the PTY. F12 detaches it (leaving the SSH master connection alive).
	if cmd, consumed := m.embeddedTerminalKey(msg); consumed {
		return cmd, true
	}
	return m.globalKeyMsg(msg)
}

func (m *AppModel) tmuxDialogKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.closeTmuxNameDialog()
		return nil
	case "enter":
		cmd, _ := m.submitTmuxNameDialog(m.Sessions[m.ActiveHost])
		return cmd
	}
	var cmd tea.Cmd
	m.tmuxInput, cmd = m.tmuxInput.Update(msg)
	return cmd
}

func (m *AppModel) tmuxMenuKey(msg tea.KeyMsg) tea.Cmd {
	sess := m.Sessions[m.ActiveHost]
	switch msg.String() {
	case "esc", "q", "f5":
		m.tmuxMenu = false
		if sess != nil && sess.Tmux != nil {
			return m.listenShellCmd(sess.Tmux)
		}
		return nil
	case "w", "up", "a", "left":
		m.tmuxMenuMove(sess, -1)
		return nil
	case "s", "down", "d", "right":
		m.tmuxMenuMove(sess, 1)
		return nil
	case "enter":
		m.tmuxMenu = false
		if sess == nil {
			return nil
		}
		name := m.tmuxMenuSelection(sess)
		if name == "" || name == sess.TmuxCurrent || sess.Tmux == nil {
			return nil
		}
		return tea.Batch(
			shellrunner.SwitchTmuxSession(sess.MasterSession, m.bundlePath(), name),
			m.listenShellCmd(sess.Tmux),
		)
	}
	return nil
}

// embeddedTerminalKey feeds keys to the focused embedded shell/tmux client.
// The bool reports whether an embedded terminal consumed the key.
func (m *AppModel) embeddedTerminalKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	sess, sh, ok := m.activeEmbeddedShell()
	if !ok {
		return nil, false
	}
	if msg.String() == "f12" {
		log.Printf("[app] F12 pressed: suspending embedded terminal for host %q", m.ActiveHost)
		sh.Detach()
		// Jump straight to this host's SSH session tab (the one shown
		// as tab 3 in the header). The terminal keeps running in the
		// background; re-entering its tab resumes it.
		for _, t := range m.Tabs() {
			if t.Type == TabTypeSSHSession && t.Host == m.ActiveHost {
				cmd := m.setToast(fmt.Sprintf("Detached from %s — session kept alive", sess.Host.Alias), false, 3*time.Second)
				return tea.Batch(cmd, m.SwitchToTab(t)), true
			}
		}
		return m.setToast(fmt.Sprintf("Detached from %s — session kept alive", sess.Host.Alias), false, 3*time.Second), true
	}
	// The tmux tab intercepts the session-switcher keys before they
	// reach the remote tmux client.
	if m.ActiveTabType == TabTypeTmux {
		switch msg.String() {
		case "f5":
			return m.openTmuxMenu(sess), true
		case "f6":
			if sess.TmuxCurrent != "" {
				return m.openTmuxNameDialog(sess.TmuxCurrent), true
			}
			return nil, true
		case "f7":
			return tea.Batch(m.tmuxSwitchBy(sess, -1), m.listenShellCmd(sh)), true
		case "f8":
			return m.openTmuxNameDialog(""), true
		case "f9":
			return tea.Batch(m.tmuxSwitchBy(sess, 1), m.listenShellCmd(sh)), true
		case "f10":
			return tea.Batch(m.tmuxCloseCurrent(sess), m.listenShellCmd(sh)), true
		}
	}
	if b := shellrunner.KeyToBytes(msg); len(b) > 0 {
		sh.WriteInput(b)
	}
	return m.listenShellCmd(sh), true
}

// globalKeyMsg applies application-level key bindings. The bool reports an
// early return; otherwise the key is left for screen delegation.
func (m *AppModel) globalKeyMsg(msg tea.KeyMsg) (tea.Cmd, bool) {
	// While the Port Forwards tab is active, keys belong to the embedded
	// forwarding view; quit shortcuts still apply. Global bindings that
	// would swallow typed text are disabled only while the add/edit rule
	// form is open (see forwardsForm below).
	forwardsTab := m.ActiveScreen == ScreenHostList && m.HostList.ActiveTab() == hostlist.TabForwards
	// While the add/edit rule form is open, every key belongs to the form's
	// text fields (typing "localhost", port "9000"), so global bindings that
	// would swallow them are disabled. In the rule list view no text input
	// happens, so normal navigation (digits, help) keeps working.
	forwardsForm := forwardsTab && m.HostList.ForwardsFormOpen()

	switch msg.String() {
	case "ctrl+c":
		_ = m.Shutdown()
		return tea.Quit, true

	case "q":
		// "q" is not a global binding: it only quits from the Hosts and
		// Keys tabs (QuitTab). Everywhere else it means "back" and is owned
		// by the active screen — session hub (BackToList), SFTP (SFTPClose),
		// and the Port Forwards rule list (which returns to the host's SSH
		// tab, see delegateToScreen) — so the key falls through here
		// untouched and is delegated.
		if m.ActiveScreen == ScreenHostList && !m.HostList.IsDialogOpen() && !forwardsTab {
			_ = m.Shutdown()
			return tea.Quit, true
		}

	case "C":
		// Cancel an in-flight automatic reconnect (→ Lost teardown). Only
		// consumes the key when a supervisor loop is actually running.
		if cmd, consumed := m.cancelReconnect(); consumed {
			return cmd, true
		}

	case "?", "h", "H":
		if !forwardsForm &&
			((m.ActiveScreen == ScreenHostList && !m.HostList.IsDialogOpen() && !m.HostList.IsFiltering()) || m.ActiveScreen == ScreenSessionHub) {
			m.Footer.ToggleShowAll()
			m.updateLayoutSizes()
			return nil, true
		}

	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		// Direct tab navigation by number (e.g. '1' -> Hosts, '5' -> SFTP).
		if !forwardsForm && !m.isModalActive() && (m.ActiveScreen != ScreenHostList || !m.HostList.IsFiltering()) {
			tabNum := int(msg.Runes[0] - '0')
			tabs := m.Tabs()
			for _, t := range tabs {
				if t.Index == tabNum {
					return m.SwitchToTab(t), true
				}
			}
		}
	}
	return nil, false
}
