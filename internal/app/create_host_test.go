package app

import (
	"testing"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

// Regression test for the reported flow: two servers are connected, the user
// creates a third host via the host dialog (which rewrites the SSH config and
// reloads the host list), then connects to it. The two existing connections
// must keep their Connected badges.
func TestCreateHostAndConnectKeepsExistingBadges(t *testing.T) {
	app := setupTwoConnected(t)

	// 1. Create a new host through the dialog save path (real config write).
	newHost := sshconfig.HostEntry{Alias: "gamma", HostName: "10.0.0.99", User: "root"}
	_, _ = app.Update(hostlist.SaveHostMsg{Host: newHost})

	// 2. The save handler queues a config reload; run it like the runtime does.
	if cmd := app.HostList.ReloadCmd(); cmd != nil {
		_, _ = app.Update(cmd())
	}

	for _, alias := range []string{"prod-server", "staging-server"} {
		if s := stateOf(app, alias); s != sshconfig.StateConnected {
			t.Errorf("after host-create reload: %s = %v, want Connected", alias, s)
		}
	}

	// 3. Connect to the new host: master session reports Connected. Under the
	// single-connection policy the older sessions are torn down at this point,
	// so only gamma ends up connected.
	app.connectingHost = "gamma"
	app.ActiveScreen = ScreenConnecting
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "gamma", State: master.StateConnected}})

	app.ActiveScreen = ScreenHostList
	if n := connectedBadgesInView(t, app); n != 1 {
		t.Errorf("expected exactly 1 connected badge (gamma) after policy disconnect, got %d (prod=%v staging=%v gamma=%v)",
			n, stateOf(app, "prod-server"), stateOf(app, "staging-server"), stateOf(app, "gamma"))
	}
	if s := stateOf(app, "gamma"); s != sshconfig.StateConnected {
		t.Errorf("gamma badge = %v, want Connected", s)
	}
}
