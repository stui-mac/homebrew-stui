package app

import (
	"fmt"
	"log"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// ---------------------------------------------------------------------------
// Revival pipeline (runs after the master reconnect supervisor reports a
// successful automatic reconnect — MasterStateMsg with Revived=true).
//
// Ordered, each step best-effort with a per-step toast on failure:
//  1. On-login forwards — automatic (they ride the relaunched master command).
//  2. Runtime forwards — replayed via ForwardMgr.Enable ("N/M restored").
//  3. SFTP — re-opened over the new master if it was open at drop time.
//  4. StuiRestore command — run over a short-lived muxed ssh session.
//  5. Shell/tmux guidance — honest limitation toast.
//
// What revival deliberately does NOT do (documented in the drop toast):
// processes started in a dropped interactive shell cannot be resurrected —
// tmux (or the restore command) is the answer; interrupted transfers are not
// auto-resumed (retry is offered via the normal SFTP flow).
// ---------------------------------------------------------------------------

// handleRevivedMsg runs the revival pipeline for a session whose master
// connection was automatically re-established. The session (and its
// ActiveForwards set) stayed alive in m.Sessions across the blip.
func (m *AppModel) handleRevivedMsg(msg MasterStateMsg) []tea.Cmd {
	var cmds []tea.Cmd
	host := msg.Update.Host
	sess, ok := m.Sessions[host]
	if !ok || sess == nil || sess.MasterSession == nil {
		// Nothing to revive against (should not happen: the session object
		// is kept alive during reconnects). Fall back to a plain status sync.
		m.HostList.SetHostState(host, sshconfig.StateConnected)
		return cmds
	}

	downtime := msg.Update.Downtime
	if downtime <= 0 && !sess.DroppedAt.IsZero() {
		downtime = time.Since(sess.DroppedAt)
	}
	sess.ReconnectAttempts = msg.Update.Attempt
	sess.DroppedAt = time.Time{}

	m.HostList.SetHostState(host, sshconfig.StateConnected)
	log.Printf("[app] Revived connection to %q after %s (%d attempt(s))", host, downtime.Round(100*time.Millisecond), msg.Update.Attempt)
	cmds = append(cmds, m.setToast(
		fmt.Sprintf("✓ Reconnected to %s after %s (%d attempts)", host, formatDuration(downtime), msg.Update.Attempt),
		false, 4*time.Second))

	// 1+2. Runtime forwards: on-login rules already ride the master command;
	// replay the manual/runtime ones and report the tally.
	if hasRuntimeForwards(sess.ActiveForwards) {
		cmds = append(cmds, m.replayRuntimeForwardsCmd(host))
	}

	// 3. SFTP: re-open over the new master if it was live at drop time.
	if sess.SFTPWasOpen {
		sess.SFTPWasOpen = false
		cmds = append(cmds, m.setToast(
			fmt.Sprintf("Re-opening SFTP on %s…", host), false, 2*time.Second))
		cmds = append(cmds, m.launchSFTPCmd(host, sess.MasterSession.SocketPath, sess.MasterSession))
	}

	// 4. Restore command (declared intent — always run when configured, even
	// if forwards/SFTP were never used).
	entry := sshconfig.HostEntry{Alias: host}
	if h := findHost(m.HostList.Hosts(), host); h != nil {
		entry = *h
	}
	if cmd := strings.TrimSpace(entry.RestoreCommand); cmd != "" {
		cmds = append(cmds, m.runRestoreCmd(sess, cmd))
	} else if sess.TmuxSupported {
		// 5. Shell guidance: no restore command configured; point the user at
		// tmux, which survives what stui cannot.
		cmds = append(cmds, m.setToast(
			fmt.Sprintf("Shell sessions did not survive — tmux is available on %s ([T] to attach)", host),
			false, 5*time.Second))
	}

	// Keep the state listener chain alive for the next lifecycle event.
	cmds = append(cmds, m.listenSessionStateCmd(sess.MasterSession))
	return cmds
}

// handleReconnectingMsg reacts to a supervisor StateReconnecting event:
// badge progress, freeze SFTP for revival, and rate-limited toasts (quiet on
// every failed attempt except every third, to avoid spam during a long blip).
func (m *AppModel) handleReconnectingMsg(msg MasterStateMsg) []tea.Cmd {
	host := msg.Update.Host
	attempt := msg.Update.Attempt
	if attempt < 1 {
		attempt = 1
	}
	m.HostList.SetReconnectInfo(host, attempt, masterMaxReconnectAttempts())

	var cmds []tea.Cmd
	if attempt == 1 {
		// Dynamic-forward helpers died with the master; kill any leftovers so
		// no stale tunnel process survives the blip, and snapshot SFTP state
		// for the revival pipeline.
		m.ForwardMgr.KillHelpers(host)
		if sess, ok := m.Sessions[host]; ok && sess != nil {
			sess.SFTPWasOpen = sess.SFTPClient != nil
			if sess.SFTPClient != nil {
				_ = sess.SFTPClient.Close()
				sess.SFTPClient = nil
			}
			sess.DroppedAt = time.Now()
			sess.ReconnectAttempts = 0
		}
		cmds = append(cmds, m.setToast(
			fmt.Sprintf("Connection to %s lost — reconnecting… (press C to cancel)", host), true, 5*time.Second))
	} else if attempt%3 == 0 {
		cmds = append(cmds, m.setToast(
			fmt.Sprintf("Reconnect attempt %d for %s failed — still retrying", attempt, host), true, 4*time.Second))
	}

	// Keep the state listener chain alive: the supervisor will emit
	// StateConnected (Revived) or a terminal StateLost.
	if session, ok := m.MasterManager.GetSession(host); ok {
		cmds = append(cmds, m.listenSessionStateCmd(session))
	}
	return cmds
}

// hasRuntimeForwards reports whether any active forward needs runtime
// replay (on-login rules come back with the master command line itself).
func hasRuntimeForwards(active map[string]sshconfig.ForwardRule) bool {
	for _, r := range active {
		if !r.OnLogin {
			return true
		}
	}
	return false
}

// replayRuntimeForwardsCmd re-establishes the session's active non-on-login
// forwards on the revived master connection, off the UI loop.
func (m *AppModel) replayRuntimeForwardsCmd(host string) tea.Cmd {
	mgr := m.ForwardMgr
	return func() tea.Msg {
		sess, ok := m.Sessions[host]
		if !ok || sess == nil {
			return ReviveForwardsMsg{Host: host}
		}
		ms, ok := m.MasterManager.GetSession(host)
		if !ok || ms == nil || !ms.IsConnected() {
			return ReviveForwardsMsg{Host: host}
		}
		var restored, total int
		var errs []string
		for _, rule := range sess.ActiveForwards {
			if rule.OnLogin {
				continue // already established via the master command flags
			}
			total++
			if err := mgr.Enable(ms, rule); err != nil {
				log.Printf("[app] Revive: forward %s replay failed for %q: %v", rule.Key(), host, err)
				errs = append(errs, fmt.Sprintf("%s: %v", rule.Key(), err))
			} else {
				restored++
			}
		}
		return ReviveForwardsMsg{Host: host, Restored: restored, Total: total, Errs: errs}
	}
}

// handleReviveForwardsMsg reports the runtime-forward replay tally.
func (m *AppModel) handleReviveForwardsMsg(msg ReviveForwardsMsg) []tea.Cmd {
	if msg.Total == 0 {
		return nil
	}
	if len(msg.Errs) == 0 {
		return []tea.Cmd{m.setToast(
			fmt.Sprintf("✓ Reconnected — %d/%d forwards restored on %s", msg.Restored, msg.Total, msg.Host),
			false, 3*time.Second)}
	}
	return []tea.Cmd{m.setToast(
		fmt.Sprintf("Reconnected — %d/%d forwards restored on %s (%s)", msg.Restored, msg.Total, msg.Host,
			strings.Join(msg.Errs, "; ")),
		true, 6*time.Second)}
}

// runRestoreCmd executes the host's StuiRestore command over a short-lived
// muxed session on the revived master: `ssh -S <sock> [-F cfg] -o
// BatchMode=yes <host> '<command>'`. The command must be non-interactive;
// a non-zero exit is surfaced as a warning toast, never as a teardown.
func (m *AppModel) runRestoreCmd(sess *ServerSession, command string) tea.Cmd {
	alias := sess.Host.Alias
	return func() tea.Msg {
		ms := sess.MasterSession
		if ms == nil || !ms.IsConnected() {
			return RestoreResultMsg{Host: alias, Command: command, Err: fmt.Errorf("master connection not established")}
		}
		out, err := ms.RunMuxedCommand(command, 30*time.Second)
		if err != nil {
			err = fmt.Errorf("%v: %s", err, strings.TrimSpace(out))
		}
		return RestoreResultMsg{Host: alias, Command: command, Output: out, Err: err}
	}
}

// handleRestoreResultMsg reports a StuiRestore run: non-zero exits warn but
// never tear the session down (the connection itself is healthy).
func (m *AppModel) handleRestoreResultMsg(msg RestoreResultMsg) []tea.Cmd {
	if msg.Err == nil {
		return []tea.Cmd{m.setToast(
			fmt.Sprintf("✓ Restore command ran on %s", msg.Host), false, 3*time.Second)}
	}
	return []tea.Cmd{m.setToast(
		fmt.Sprintf("Restore command on %s failed: %v", msg.Host, msg.Err), true, 6*time.Second)}
}

// cancelReconnect cancels an in-flight reconnect loop for the contextual host
// (session hub/SFTP: the active host; host list: the selected host). Reports
// whether a loop was found and cancelled; the supervisor's StateLost event
// then drives the normal teardown.
func (m *AppModel) cancelReconnect() (tea.Cmd, bool) {
	alias := m.ActiveHost
	if m.ActiveScreen == ScreenHostList {
		if sel := m.HostList.SelectedHost(); sel != nil {
			alias = sel.Alias
		}
	}
	if alias == "" {
		return nil, false
	}
	sess, ok := m.MasterManager.GetSession(alias)
	if !ok || sess == nil || !sess.IsReconnecting() {
		return nil, false
	}
	sess.CancelReconnect()
	return m.setToast(fmt.Sprintf("Reconnecting to %s cancelled", alias), false, 3*time.Second), true
}

// masterMaxReconnectAttempts exposes the supervisor's configured attempt cap
// for badge rendering (falls back to the shipped default).
func masterMaxReconnectAttempts() int {
	return master.DefaultReconnectPolicy().MaxAttempts
}

// formatDuration renders a downtime for toasts: "4s", "1m12s", "2h5m".
func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	return d.Round(time.Second).String()
}
