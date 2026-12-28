package hostlist

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// vim j/k must move the cursor in both list tabs ("k" is free there now that
// known hosts is bound to "o").
func TestVimJKNavigation(t *testing.T) {
	m := New(sampleHosts(), "", 100, 30)

	if sel := m.SelectedHost(); sel == nil || sel.Alias != "prod-web" {
		t.Fatalf("expected initial selection 'prod-web', got %v", sel)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if sel := m.SelectedHost(); sel.Alias != "staging-db" {
		t.Errorf("expected 'staging-db' after j, got %q", sel.Alias)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if sel := m.SelectedHost(); sel.Alias != "prod-web" {
		t.Errorf("expected 'prod-web' after k, got %q", sel.Alias)
	}

	// k at the top must stay clamped.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if sel := m.SelectedHost(); sel.Alias != "prod-web" {
		t.Errorf("expected selection to clamp at top, got %q", sel.Alias)
	}
}
