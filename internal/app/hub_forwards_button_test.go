package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/helpfooter"
	"stui/internal/ui/hostlist"
	"stui/internal/ui/sessionhub"
)

// connectedTestApp returns an app with one live master session, mirroring
// the setup of the other connection-flow tests.
func connectedTestApp(t *testing.T) *AppModel {
	t.Helper()
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	t.Cleanup(func() { _ = app.Shutdown() })
	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected}})
	return app
}

// assertForwardsTabActive checks the app landed on the Port Forwards tab
// with the forwards help footer.
func assertForwardsTabActive(t *testing.T, app *AppModel, from string) {
	t.Helper()
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("%s: expected host list screen, got %v", from, app.ActiveScreen)
	}
	if tab := app.HostList.ActiveTab(); tab != hostlist.TabForwards {
		t.Fatalf("%s: expected Port Forwards tab, got %v", from, tab)
	}
	if app.Footer.State() != helpfooter.ScreenForwards {
		t.Fatalf("%s: expected forwards footer, got %v", from, app.Footer.State())
	}
}

// TestHubForwardsHotkey verifies the "[P] Forwards" affordance on the
// session hub (tab 3): pressing p emits OpenForwardsMsg, which lands the
// app on the Port Forwards tab of the connected host with the forwards
// help footer.
func TestHubForwardsHotkey(t *testing.T) {
	app := connectedTestApp(t)

	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected session hub after connect, got screen %v", app.ActiveScreen)
	}

	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	if cmd == nil {
		t.Fatal("p from hub: expected a command")
	}
	msg := cmd()
	if ofm, ok := msg.(sessionhub.OpenForwardsMsg); !ok || ofm.Host != "prod-server" {
		t.Fatalf("p from hub: expected OpenForwardsMsg for prod-server, got %#v", msg)
	}
	// Bubble Tea feeds the command's message back through Update.
	_, _ = app.Update(msg)

	assertForwardsTabActive(t, app, "p from hub")
}

// TestHubForwardsMessageDirect verifies the message handler navigates to
// the forwards tab for the live host.
func TestHubForwardsMessageDirect(t *testing.T) {
	app := connectedTestApp(t)

	app.handleOpenForwardsMsg(sessionhub.OpenForwardsMsg{Host: "prod-server"})

	assertForwardsTabActive(t, app, "OpenForwardsMsg")
}

// TestHubForwardsUnknownHostIsNoop verifies the handler is inert for hosts
// without a live session.
func TestHubForwardsUnknownHostIsNoop(t *testing.T) {
	app := connectedTestApp(t)

	app.handleOpenForwardsMsg(sessionhub.OpenForwardsMsg{Host: "no-such-host"})

	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("unknown host must not navigate, got screen %v", app.ActiveScreen)
	}
}
