package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/ui/hostlist"
)

// tabCenterX returns the x coordinate of the middle of tab i's rendered
// button, mirroring the layout produced by renderHeader.
func tabCenterX(t *testing.T, m *AppModel, i int) int {
	t.Helper()
	segments := m.tabHeaderSegments()
	if i >= len(segments) {
		t.Fatalf("tab index %d out of range (have %d tabs)", i, len(segments))
	}
	offset := 0
	for j := 0; j < i; j++ {
		offset += lipgloss.Width(segments[j])
	}
	// The button has Padding(0, 2); aim at the label itself, well inside.
	return offset + lipgloss.Width(segments[i])/2
}

func TestHeaderTabAt_HitsEachTabCenter(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	tabs := app.Tabs()
	if len(tabs) < 2 {
		t.Fatalf("expected at least the Hosts and Keys tabs, got %d", len(tabs))
	}

	for i, want := range tabs {
		x := tabCenterX(t, app, i)
		got, ok := app.headerTabAt(x)
		if !ok {
			t.Errorf("tab %d (%s): click at x=%d missed all tabs", i, want.Title, x)
			continue
		}
		if got.Type != want.Type {
			t.Errorf("tab %d (%s): click at x=%d hit tab type %d", i, want.Title, x, got.Type)
		}
	}
}

func TestHeaderTabAt_MissesMarginsAndPastEnd(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	// Past the right edge of the last tab.
	segments := app.tabHeaderSegments()
	end := 0
	for _, seg := range segments {
		end += lipgloss.Width(seg)
	}
	if _, ok := app.headerTabAt(end + 5); ok {
		t.Errorf("click past the last tab should miss, hit something")
	}
	// The 1-column right margin between tabs belongs to no tab.
	if _, ok := app.headerTabAt(lipgloss.Width(segments[0]) - 1); ok {
		t.Errorf("click on a tab's right margin should miss, hit something")
	}
}

func TestUpdate_MouseClickOnHeaderSwitchesTab(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	if app.ActiveScreen != ScreenHostList || app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Fatalf("expected to start on the Hosts tab")
	}

	// Click the Keys tab (second tab).
	_, _ = app.Update(tea.MouseMsg{
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		X:      tabCenterX(t, app, 1),
		Y:      0,
	})

	if app.ActiveScreen != ScreenHostList {
		t.Errorf("expected to stay on the host list screen, got %d", app.ActiveScreen)
	}
	if app.HostList.ActiveTab() != hostlist.TabKeys {
		t.Errorf("expected the Keys tab to be active after the click")
	}
}

func TestUpdate_MouseClickOnHeaderMissDoesNotSwitch(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	_, _ = app.Update(tea.MouseMsg{
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		X:      100000, // far past the last tab
		Y:      0,
	})

	if app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Errorf("expected the Hosts tab to stay active after a missed click")
	}
}
