package app

import (
	"os"
	"path/filepath"
	"testing"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

// createLoopbackSSHConfig writes a config whose hosts all point at 127.0.0.1
// with a closed port, so any real ssh attempt fails fast without touching the
// network.
func createLoopbackSSHConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	content := `
Host alpha
    HostName 127.0.0.1
    User test
    Port 1

Host beta
    HostName 127.0.0.1
    User test
    Port 1
`
	if err := os.WriteFile(cfgPath, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test ssh config: %v", err)
	}
	return cfgPath
}

func TestSingleConnectionPolicyDisconnectsExistingSession(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: createLoopbackSSHConfig(t), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	// alpha comes up as a live session.
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "alpha", State: master.StateConnected}})
	if len(app.Sessions) != 1 {
		t.Fatalf("expected 1 session after connect, got %d", len(app.Sessions))
	}

	// Helper state check.
	badge := func(alias string) sshconfig.ConnectionState { return stateOf(app, alias) }
	if badge("alpha") != sshconfig.StateConnected {
		t.Fatalf("alpha badge = %v, want Connected", badge("alpha"))
	}

	// User picks beta from the host list: the existing alpha session must be
	// torn down before the new connection attempt starts.
	_, _ = app.Update(hostlist.ConnectMsg{Host: sshconfig.HostEntry{Alias: "beta", HostName: "127.0.0.1", Port: 1}})

	if _, ok := app.Sessions["alpha"]; ok {
		t.Errorf("alpha session survived a new ConnectMsg; single-connection policy violated")
	}
	if badge("alpha") != sshconfig.StateDisconnected {
		t.Errorf("alpha badge = %v, want Disconnected", badge("alpha"))
	}
	if app.ActiveScreen != ScreenConnecting || app.connectingHost != "beta" {
		t.Errorf("expected connecting screen for beta, got screen=%v host=%q", app.ActiveScreen, app.connectingHost)
	}
}

func TestDisconnectAllSessionsHelper(t *testing.T) {
	app := setupTwoConnected(t)

	cmd := app.disconnectAllSessions()
	if cmd == nil {
		t.Fatal("expected a background stop cmd, got nil")
	}
	if len(app.Sessions) != 0 || len(app.SessionOrder) != 0 {
		t.Errorf("expected sessions cleared, got %v / %v", app.Sessions, app.SessionOrder)
	}
	for _, alias := range []string{"prod-server", "staging-server"} {
		if s := stateOf(app, alias); s != sshconfig.StateDisconnected {
			t.Errorf("%s badge = %v after disconnectAllSessions, want Disconnected", alias, s)
		}
	}

	// Running the returned cmd must not panic (no real master sessions exist).
	cmd()

	// No sessions -> no-op.
	if cmd := app.disconnectAllSessions(); cmd != nil {
		t.Errorf("expected nil cmd when no sessions are active")
	}
}
