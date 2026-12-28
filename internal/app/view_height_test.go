package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The full View (header + content + footer) must never exceed the terminal
// height: overflow makes the terminal scroll and the tab bar scroll out of
// sight. Regression test for the Hosts tab rendering its "SSH config: ..."
// line without shrinking the list, which overflows on every render.
func TestAppViewFitsTerminalOnAllLocalTabs(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer app.Shutdown()

	const termH = 30
	_, _ = app.Update(tea.WindowSizeMsg{Width: 100, Height: termH})

	check := func(label string) {
		t.Helper()
		lines := strings.Split(app.View(), "\n")
		if len(lines) > termH {
			t.Errorf("%s: view is %d lines, exceeds terminal height %d (tab bar would scroll off)", label, len(lines), termH)
		}
	}

	check("Hosts tab")

	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("tab")})
	check("Keys tab")
}
