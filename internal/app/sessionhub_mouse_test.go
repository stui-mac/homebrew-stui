package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"stui/internal/sshconfig"
	"stui/internal/ui/sessionhub"
)

// clickAt simulates a left-button press at screen coordinates.
func clickAt(x, y int) tea.MouseMsg {
	return tea.MouseMsg{
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		X:      x,
		Y:      y,
	}
}

// locateInPane finds a label's view line and display column inside a rendered
// pane; screen coordinates add 1 for the application header row.
func locateInPane(t *testing.T, pane, label string) (x, y int) {
	t.Helper()
	for i, l := range strings.Split(pane, "\n") {
		if c := strings.Index(l, label); c >= 0 {
			return ansi.StringWidth(l[:c]) + 2, i + 1
		}
	}
	t.Fatalf("label %q not found in rendered pane", label)
	return 0, 0
}

func newAppOnSessionHub(t *testing.T) *AppModel {
	t.Helper()
	app := New(AppConfig{ConfigPath: "/nonexistent-config"})
	t.Cleanup(func() { _ = app.Shutdown() })
	app.ActiveScreen = ScreenSessionHub
	app.SessionHub = sessionhub.New(
		sshconfig.HostEntry{Alias: "web1", HostName: "10.0.0.1", User: "u", Port: 22},
		nil, app.Width, app.contentHeight(),
	)
	return app
}

func TestSessionHubMouseClickHostsButton(t *testing.T) {
	app := newAppOnSessionHub(t)

	x, y := locateInPane(t, app.SessionHub.View(), "[B] Hosts")
	_, cmd := app.Update(clickAt(x, y))
	if cmd == nil {
		t.Fatalf("expected a command from the Hosts button click")
	}
	// Feed the emitted message back, like the bubbletea runtime does.
	app.Update(cmd())

	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected host list after clicking Hosts, got %v", app.ActiveScreen)
	}
}

func TestSessionHubMouseClickCardDoesNothing(t *testing.T) {
	app := newAppOnSessionHub(t)

	// Row 3 is inside the summary card.
	app.Update(clickAt(5, 3))

	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected to stay on session hub, got %v", app.ActiveScreen)
	}
}

func TestSessionHubMouseClickIgnoredOffDashboard(t *testing.T) {
	app := newAppOnSessionHub(t)
	// The dashboard is not on screen outside the session hub.
	app.ActiveScreen = ScreenHostList

	x, y := locateInPane(t, app.SessionHub.View(), "[B] Hosts")
	app.Update(clickAt(x, y))

	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected no screen change off the session hub, got %v", app.ActiveScreen)
	}
}
