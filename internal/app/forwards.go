package app

import (
	"fmt"
	"log"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshconfig"
	"stui/internal/ui/forwardview"
	"stui/internal/ui/shellrunner"
)

// ---------------------------------------------------------------------------
// Port forwarding management
// ---------------------------------------------------------------------------

// forwardSession resolves the live server session for a host that currently
// has an established master connection, reporting whether one exists.
func (m *AppModel) forwardSession(host string) (*ServerSession, bool) {
	sess, ok := m.Sessions[host]
	if !ok || sess == nil || sess.MasterSession == nil || !sess.MasterSession.IsConnected() {
		return nil, false
	}
	return sess, true
}

// seedOnLoginForwards marks every on-login rule as active on a freshly
// established master connection: those rules ride the master command itself
// as -L/-R flags and are therefore already established.
func seedOnLoginForwards(rules []sshconfig.ForwardRule) map[string]sshconfig.ForwardRule {
	active := make(map[string]sshconfig.ForwardRule, len(rules))
	for _, r := range rules {
		if r.OnLogin {
			active[r.Key()] = r
		}
	}
	return active
}

// forwardActiveKeys reduces the active-rule set to the boolean key map the
// Port Forwards tab renders with.
func forwardActiveKeys(active map[string]sshconfig.ForwardRule) map[string]bool {
	keys := make(map[string]bool, len(active))
	for k := range active {
		keys[k] = true
	}
	return keys
}

// handleSaveForwardsMsg persists edited forwarding rules and reconciles them
// against the live master connection: removed rules are cancelled and newly
// added on-login rules are established.
func (m *AppModel) handleSaveForwardsMsg(msg forwardview.SavedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	alias := msg.Host.Alias
	log.Printf("[app] Saving %d port forwarding rule(s) for %q", len(msg.Host.Forwards), alias)

	saved, err := sshconfig.SaveHostEntry(m.Config.ConfigPath, msg.Host, alias)
	if err != nil {
		log.Printf("[app] Error saving forwards for %q: %v", alias, err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to save forwards: %v", err), true, 4*time.Second))
		return cmds
	}

	cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Forwards saved for %s", alias), false, 3*time.Second))
	cmds = append(cmds, m.HostList.ReloadCmd())

	// Reconcile against the live connection, if any.
	if sess, ok := m.forwardSession(alias); ok {
		cmds = append(cmds, m.syncForwardsCmds(sess, saved.Forwards)...)
	}
	return cmds
}

// syncForwardsCmds reconciles the session's active forward set with the new
// rule set: actives whose rule was removed (or is no longer on-login) are
// cancelled, and new on-login rules that are not active yet are established.
func (m *AppModel) syncForwardsCmds(sess *ServerSession, rules []sshconfig.ForwardRule) []tea.Cmd {
	var cmds []tea.Cmd
	if sess.ActiveForwards == nil {
		sess.ActiveForwards = make(map[string]sshconfig.ForwardRule)
	}
	alias := sess.Host.Alias

	desired := make(map[string]sshconfig.ForwardRule, len(rules))
	for _, r := range rules {
		desired[r.Key()] = r
	}

	// Cancel actives whose rule disappeared or is no longer on-login. The
	// stored rule provides the spec needed to cancel even after the rule was
	// deleted from the config. `ssh -O cancel` also removes forwards that
	// were registered as master command-line arguments at connect time.
	for key, r := range sess.ActiveForwards {
		if nr, exists := desired[key]; exists && nr.OnLogin {
			continue // Still wanted, still on-login: nothing to do.
		}
		cmds = append(cmds, m.forwardActionCmd(alias, r, false))
	}

	// Establish new on-login rules that are not active yet.
	for _, r := range rules {
		if r.OnLogin {
			if _, active := sess.ActiveForwards[r.Key()]; !active {
				cmds = append(cmds, m.forwardActionCmd(alias, r, true))
			}
		}
	}
	return cmds
}

// forwardActionCmd runs an enable/disable action off the UI loop.
func (m *AppModel) forwardActionCmd(host string, rule sshconfig.ForwardRule, enable bool) tea.Cmd {
	mgr := m.ForwardMgr
	return func() tea.Msg {
		sess, ok := m.MasterManager.GetSession(host)
		if !ok || sess == nil {
			return ForwardDoneMsg{Host: host, Rule: rule, Enable: enable, Err: fmt.Errorf("no master session")}
		}
		var err error
		if enable {
			err = mgr.Enable(sess, rule)
		} else {
			err = mgr.Disable(sess, rule)
		}
		return ForwardDoneMsg{Host: host, Rule: rule, Enable: enable, Err: err}
	}
}

// handleCopyProxyMsg copies the SOCKS proxy usage snippet of a dynamic rule
// to the clipboard: `export HTTPS_PROXY=socks5h://host:port`. socks5h makes
// DNS resolve through the proxy too, which is the point of the tunnel.
func (m *AppModel) handleCopyProxyMsg(msg forwardview.CopyProxyMsg) []tea.Cmd {
	host := msg.Rule.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	text := fmt.Sprintf("export HTTPS_PROXY=socks5h://%s:%d", host, msg.Rule.ListenPort)
	if err := shellrunner.CopyTextToClipboard(text); err != nil {
		return []tea.Cmd{m.setToast(fmt.Sprintf("Failed to copy proxy usage: %v", err), true, 4*time.Second)}
	}
	return []tea.Cmd{m.setToast("✓ Copied: "+text, false, 3*time.Second)}
}

// handleToggleForwardMsg runs the view's establish/cancel request against the
// host's live master connection.
func (m *AppModel) handleToggleForwardMsg(msg forwardview.ToggleMsg) []tea.Cmd {
	alias := msg.Host
	sess, ok := m.forwardSession(alias)
	if !ok {
		return []tea.Cmd{m.setToast(
			fmt.Sprintf("Host %s is not connected — connect first to manage forwards at runtime", alias), true, 4*time.Second)}
	}
	if sess.ActiveForwards == nil {
		sess.ActiveForwards = make(map[string]sshconfig.ForwardRule)
	}
	_, active := sess.ActiveForwards[msg.Rule.Key()]
	if active == msg.Enable {
		return []tea.Cmd{m.setToast(
			fmt.Sprintf("Forward %s is already %s", msg.Rule.Key(), map[bool]string{true: "active", false: "inactive"}[msg.Enable]), false, 3*time.Second)}
	}
	return []tea.Cmd{m.forwardActionCmd(alias, msg.Rule, msg.Enable)}
}

// handleForwardDoneMsg reports the outcome of an enable/disable action and
// updates the active-forward tracking plus the open forwarding view.
func (m *AppModel) handleForwardDoneMsg(msg ForwardDoneMsg) []tea.Cmd {
	var cmds []tea.Cmd
	action := "established"
	if !msg.Enable {
		action = "cancelled"
	}

	sess := m.Sessions[msg.Host]
	if msg.Err != nil {
		log.Printf("[app] Forward %s %v failed for %q: %v", msg.Rule.Key(), action, msg.Host, msg.Err)
		cmds = append(cmds, m.setToast(
			fmt.Sprintf("Failed to %s forward %s: %v", action, msg.Rule.Key(), msg.Err), true, 5*time.Second))
		return cmds
	}

	if sess != nil {
		if sess.ActiveForwards == nil {
			sess.ActiveForwards = make(map[string]sshconfig.ForwardRule)
		}
		if msg.Enable {
			sess.ActiveForwards[msg.Rule.Key()] = msg.Rule
		} else {
			delete(sess.ActiveForwards, msg.Rule.Key())
		}
		// The Port Forwards tab picks the updated active set up through
		// syncHostStates -> SetForwardContext on the next cycle.
	}

	cmds = append(cmds, m.setToast(
		fmt.Sprintf("✓ Forward %s %s on %s", msg.Rule.Key(), action, msg.Host), false, 3*time.Second))
	return cmds
}
