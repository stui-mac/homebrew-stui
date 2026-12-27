package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The secret-paste confirmation owns the keyboard while pending: y/Enter
// confirms, n/Esc cancels, and every other key is swallowed so nothing
// reaches the embedded terminal or global shortcuts (TASK-secrets-hygiene.md
// Part 4). The shell pointer is nil here (no PTY in unit tests), which the
// confirm path handles gracefully.
func TestPasteWarningKeyHandling(t *testing.T) {
	secret := "-----BEGIN OPENSSH PRIVATE KEY-----\nZmFrZQ==\n-----END OPENSSH PRIVATE KEY-----"

	// Cancel path.
	m := &AppModel{pasteWarnText: secret}
	cmd, handled := m.pasteWarnKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if !handled {
		t.Fatal("paste warning must consume keys while pending")
	}
	if m.pasteWarnText != "" || m.pasteWarnShell != nil {
		t.Fatal("cancel must clear the pending paste state")
	}
	if cmd == nil {
		t.Fatal("cancel should set a toast")
	}

	// Esc also cancels.
	m = &AppModel{pasteWarnText: secret}
	m.pasteWarnKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.pasteWarnText != "" {
		t.Fatal("esc must cancel the pending paste")
	}

	// Confirm with no live shell: the paste is dropped, state cleared.
	m = &AppModel{pasteWarnText: secret}
	m.pasteWarnKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.pasteWarnText != "" {
		t.Fatal("confirm must clear the pending paste state")
	}

	// Unrelated keys are swallowed while the warning is up.
	m = &AppModel{pasteWarnText: secret}
	_, handled = m.pasteWarnKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if !handled {
		t.Fatal("unrelated keys must be swallowed while the warning is pending")
	}
	if m.pasteWarnText != secret {
		t.Fatal("unrelated key must not resolve the warning")
	}

	// Inactive warning does not consume keys.
	m = &AppModel{}
	if _, handled := m.pasteWarnKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")}); handled {
		t.Fatal("inactive paste warning must not consume keys")
	}
}

// The warning banner is rendered while a secret-looking paste is pending and
// gone after resolution.
func TestPasteWarningBannerRender(t *testing.T) {
	m := &AppModel{Width: 80, pasteWarnText: "password=hunter2"}
	if !strings.Contains(m.View(), "looks like a secret") {
		t.Error("expected secret-paste warning banner in view")
	}
	m.pasteWarnText = ""
	if strings.Contains(m.View(), "looks like a secret") {
		t.Error("warning banner must disappear once resolved")
	}
}
