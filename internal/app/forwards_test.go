package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

// TestForwardsBackReturnsToSSHTab verifies esc/q on the Port Forwards tab
// returns to the host's SSH session tab instead of the Hosts list, and that
// esc inside the add/edit form only cancels the form (staying on the tab).
func TestForwardsBackReturnsToSSHTab(t *testing.T) {
	cfgPath := createTestSSHConfigWithForwards(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	_, _ = app.Update(hostlist.ConnectMsg{Host: sshconfig.HostEntry{Alias: "prod-server"}})
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected}})

	var idx int
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeForwards {
			idx = tab.Index
		}
	}
	if idx == 0 {
		t.Fatal("Port Forwards tab not offered for a live session")
	}
	_, _ = app.Update(SwitchToTabMsg{Index: idx})
	if app.HostList.ActiveTab() != hostlist.TabForwards {
		t.Fatalf("expected forwards tab active, got %d", app.HostList.ActiveTab())
	}

	// esc on the rule list returns to the host's SSH session tab.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.ActiveScreen != ScreenSessionHub || app.ActiveTabType != TabTypeSSHSession {
		t.Fatalf("esc on forwards tab: expected SSH session tab, got screen=%d tabType=%d", app.ActiveScreen, app.ActiveTabType)
	}

	// Re-enter the tab; q must behave identically.
	_, _ = app.Update(SwitchToTabMsg{Index: idx})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if app.ActiveScreen != ScreenSessionHub || app.ActiveTabType != TabTypeSSHSession {
		t.Fatalf("q on forwards tab: expected SSH session tab, got screen=%d tabType=%d", app.ActiveScreen, app.ActiveTabType)
	}

	// Inside the add/edit form, esc cancels the form and stays on the tab
	// (q there is typeable text).
	_, _ = app.Update(SwitchToTabMsg{Index: idx})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if !app.HostList.ForwardsFormOpen() {
		t.Fatal("expected add/edit form to open on 'a'")
	}
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.HostList.ActiveTab() != hostlist.TabForwards {
		t.Fatalf("esc in form should cancel back to the rule list, tab became %d", app.HostList.ActiveTab())
	}
	if app.HostList.ForwardsFormOpen() {
		t.Fatal("expected form to close back to the rule list")
	}
}

// TestSyncForwardsCancelsDeletedRule verifies that deleting an active rule
// schedules its cancellation using the rule's stored spec. The spec must come
// from the tracked active set, not the (now-empty) config: a zero-value rule
// would cancel nothing and leave the forward hanging.
func TestSyncForwardsCancelsDeletedRule(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	rule := sshconfig.ForwardRule{Remote: true, ListenPort: 9090, TargetHost: "localhost", TargetPort: 22}
	sess := &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
		ActiveForwards: map[string]sshconfig.ForwardRule{
			rule.Key(): rule,
		},
	}

	// The rule disappears from the config.
	cmds := app.syncForwardsCmds(sess, nil)

	var cancelled bool
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		if done, ok := cmd().(ForwardDoneMsg); ok {
			if done.Enable && done.Rule.Key() == rule.Key() {
				t.Fatalf("unexpected establish for deleted rule: %+v", done)
			}
			if !done.Enable && done.Rule.Key() == rule.Key() {
				// The cmd failed in the test env (no real master session),
				// but the key proves the full rule spec reached the action.
				cancelled = true
			}
		}
	}
	if !cancelled {
		t.Fatalf("no cancellation scheduled for deleted forward %s (got %d cmd(s))", rule.Key(), len(cmds))
	}
}

// TestSyncForwardsKeepsOnLoginRule verifies a still-wanted on-login rule is
// left alone (no redundant cancel/establish) when rules are re-saved.
func TestSyncForwardsKeepsOnLoginRule(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	rule := sshconfig.ForwardRule{Remote: true, ListenPort: 9090, TargetHost: "localhost", TargetPort: 22, OnLogin: true}
	sess := &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
		ActiveForwards: map[string]sshconfig.ForwardRule{
			rule.Key(): rule,
		},
	}

	cmds := app.syncForwardsCmds(sess, []sshconfig.ForwardRule{rule})
	if len(cmds) != 0 {
		t.Fatalf("expected no reconcile commands for an untouched on-login rule, got %d", len(cmds))
	}
}
