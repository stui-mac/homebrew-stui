package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/hostlist"
)

// leftPress at the given screen coordinates simulates a mouse click.
func leftPress(y int) tea.MouseMsg {
	return tea.MouseMsg{
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		X:      5,
		Y:      y,
	}
}

func newAppWithHosts(t *testing.T, hosts []sshconfig.HostEntry) *AppModel {
	t.Helper()
	app := New(AppConfig{ConfigPath: "/nonexistent-config"})
	t.Cleanup(func() { _ = app.Shutdown() })
	app.HostList.SetHosts(hosts)
	app.HostList.SetSize(app.Width, app.contentHeight())
	return app
}

func TestHostListMouseClickConnects(t *testing.T) {
	hosts := []sshconfig.HostEntry{
		{StrictHostKeyChecking: "no", Alias: "alpha", HostName: "1.2.3.4", User: "u1", Port: 22},
		{StrictHostKeyChecking: "no", Alias: "bravo", HostName: "1.2.3.4", User: "u1", Port: 22},
	}
	app := newAppWithHosts(t, hosts)
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected host list screen, got %v", app.ActiveScreen)
	}

	// Host row 1 ("bravo") sits below the header row and the list chrome:
	// header (1) + empty title line (1) + status bar (2) + first item (2).
	app.Update(leftPress(1 + 3 + 2))

	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected connecting screen after click, got %v", app.ActiveScreen)
	}
	if app.connectingHost != "bravo" {
		t.Errorf("connecting to %q, want %q", app.connectingHost, "bravo")
	}
}

func TestKeyListMouseClickOpensViewKeyDialog(t *testing.T) {
	keys := []sshkey.SSHKey{
		{Path: "/home/u/.ssh/id_ed25519", PubPath: "/home/u/.ssh/id_ed25519.pub", Type: "ssh-ed25519", Fingerprint: "SHA256:aaa"},
		{Path: "/home/u/.ssh/id_rsa", PubPath: "/home/u/.ssh/id_rsa.pub", Type: "ssh-rsa", Fingerprint: "SHA256:bbb"},
	}
	app := newAppWithHosts(t, nil)
	app.HostList.SetKeys(keys)
	app.HostList.SetActiveTab(hostlist.TabKeys)
	app.HostList.SetSize(app.Width, app.contentHeight())

	// Second key row: header (1) + chrome (3) + first item (2).
	app.Update(leftPress(1 + 3 + 2))

	if !app.HostList.IsDialogOpen() {
		t.Fatalf("expected view-key dialog to open on key click")
	}
	view := app.HostList.View()
	if !strings.Contains(view, "id_rsa.pub") {
		t.Errorf("expected view-key dialog to show the clicked key, got:\n%s", view)
	}
}

func TestKeyListMouseClickOnHostsTabDoesNothing(t *testing.T) {
	keys := []sshkey.SSHKey{
		{Path: "/home/u/.ssh/id_ed25519", Type: "ssh-ed25519", Fingerprint: "SHA256:aaa"},
	}
	app := newAppWithHosts(t, nil)
	app.HostList.SetKeys(keys)
	// Hosts tab stays active: the row under the pointer is a host row, and
	// with no hosts configured the click must be inert.
	app.Update(leftPress(1 + 3))

	if app.HostList.IsDialogOpen() {
		t.Fatalf("expected no dialog from a key click on the Hosts tab")
	}
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected to stay on host list, got %v", app.ActiveScreen)
	}
}

func TestHostListMouseClickOnChromeDoesNotConnect(t *testing.T) {
	hosts := []sshconfig.HostEntry{
		{StrictHostKeyChecking: "no", Alias: "alpha", HostName: "1.2.3.4", User: "u1", Port: 22},
	}
	app := newAppWithHosts(t, hosts)

	// Click the status-bar row inside the host list (screen row 2).
	app.Update(leftPress(2))

	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected to stay on host list, got %v", app.ActiveScreen)
	}
}

func TestHostListMouseClickIgnoredOffHostListScreen(t *testing.T) {
	hosts := []sshconfig.HostEntry{
		{StrictHostKeyChecking: "no", Alias: "alpha", HostName: "1.2.3.4", User: "u1", Port: 22},
	}
	app := newAppWithHosts(t, hosts)
	app.ActiveScreen = ScreenSessionHub

	app.Update(leftPress(4))

	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected no screen change off the host list, got %v", app.ActiveScreen)
	}
}
