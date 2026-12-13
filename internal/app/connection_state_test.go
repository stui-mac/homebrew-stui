package app

import (
	"strings"
	"testing"

	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

func stateOf(app *AppModel, alias string) sshconfig.ConnectionState {
	for _, h := range app.HostList.Hosts() {
		if h.Alias == alias {
			return h.ConnectionState
		}
	}
	return sshconfig.StateDisconnected
}

func connectedBadgesInView(t *testing.T, app *AppModel) int {
	t.Helper()
	app.ActiveScreen = ScreenHostList
	return strings.Count(app.View(), "[✓] Connected")
}

// setupTwoConnected builds an app with two live connected sessions.
func setupTwoConnected(t *testing.T) *AppModel {
	t.Helper()
	cfgPath := createTestSSHConfig(t)
	app, err := New(AppConfig{ConfigPath: cfgPath, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	app.Sessions["prod-server"] = &ServerSession{Host: sshconfig.HostEntry{Alias: "prod-server"}}
	app.Sessions["staging-server"] = &ServerSession{Host: sshconfig.HostEntry{Alias: "staging-server"}}
	app.SessionOrder = []string{"prod-server", "staging-server"}
	app.ActiveHost = "staging-server"
	app.HostList.SetHostState("prod-server", sshconfig.StateConnected)
	app.HostList.SetHostState("staging-server", sshconfig.StateConnected)
	return app
}

// A config reload (reload 'r', host save/edit/delete) must not wipe the
// connection badges of live sessions: fresh config entries carry a zero-value
// ConnectionState which used to overwrite every badge with "Disconnected".
func TestHostBadgesSurviveConfigReload(t *testing.T) {
	app := setupTwoConnected(t)

	fresh := []sshconfig.HostEntry{
		{Alias: "prod-server", HostName: "192.168.1.100"},
		{Alias: "staging-server", HostName: "10.0.0.50"},
	}
	_, _ = app.HostList.Update(hostlist.HostsLoadedMsg{Hosts: fresh})
	_, _ = app.Update(hostlist.HostsLoadedMsg{Hosts: fresh})

	if n := connectedBadgesInView(t, app); n != 2 {
		t.Errorf("expected 2 connected badges after reload, got %d (prod=%v staging=%v)",
			n, stateOf(app, "prod-server"), stateOf(app, "staging-server"))
	}
}

// Badges are reconciled against the live session table after every message,
// so any drift (e.g. from an unrelated error path) is healed automatically.
func TestHostBadgesReconcileWithLiveSessions(t *testing.T) {
	app := setupTwoConnected(t)

	// Simulate drift: something wrongly reset the badges.
	app.HostList.SetHostState("prod-server", sshconfig.StateDisconnected)
	app.HostList.SetHostState("staging-server", sshconfig.StateDisconnected)

	// Any subsequent message re-syncs the badges from m.Sessions.
	_, _ = app.Update(struct{}{})

	if n := connectedBadgesInView(t, app); n != 2 {
		t.Errorf("expected badges to reconcile to 2 connected, got %d", n)
	}

	// Removing a session flips its badge back to disconnected.
	delete(app.Sessions, "prod-server")
	app.SessionOrder = []string{"staging-server"}
	_, _ = app.Update(struct{}{})

	if s := stateOf(app, "prod-server"); s != sshconfig.StateDisconnected {
		t.Errorf("prod-server should be Disconnected after session removal, got %v", s)
	}
	if s := stateOf(app, "staging-server"); s != sshconfig.StateConnected {
		t.Errorf("staging-server should stay Connected, got %v", s)
	}
}
