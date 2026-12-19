package hostlist

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestValidateHostAlias(t *testing.T) {
	valid := []string{"prod-server", "web1", "server.example.com", " user1 ", "host_2"}
	for _, a := range valid {
		if err := ValidateHostAlias(a); err != nil {
			t.Errorf("ValidateHostAlias(%q) = %v, want nil", a, err)
		}
	}

	invalid := []string{"", "   ", "server loadbalancer", "two\twords", "a\nb"}
	for _, a := range invalid {
		if err := ValidateHostAlias(a); err == nil {
			t.Errorf("ValidateHostAlias(%q) = nil, want error", a)
		}
	}
}

func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = updated
	}
	return m
}

// Entering an alias with spaces must not save anything; instead an error
// dialog is shown and dismissing it returns to the form with input intact.
func TestHostFormSpaceAliasShowsErrorDialog(t *testing.T) {
	m := New(nil, "", 100, 30)

	// Open the add-host dialog.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated
	if m.activeDialog != DialogHostForm {
		t.Fatalf("activeDialog = %v, want DialogHostForm", m.activeDialog)
	}

	// Type an alias containing a space and press Enter.
	m = typeText(t, m, "server loadbalancer")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated
	if cmd != nil {
		msg := cmd()
		if _, ok := msg.(SaveHostMsg); ok {
			t.Fatal("space-containing alias produced a SaveHostMsg, want none")
		}
	}

	if m.activeDialog != DialogError {
		t.Fatalf("activeDialog = %v, want DialogError", m.activeDialog)
	}
	view := m.View()
	if !strings.Contains(view, "cannot contain spaces") {
		t.Errorf("error dialog view missing validation message:\n%s", view)
	}

	// Dismiss the error dialog: back to the form with the input preserved.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated
	if m.activeDialog != DialogHostForm {
		t.Fatalf("activeDialog after dismiss = %v, want DialogHostForm", m.activeDialog)
	}
	if got := m.hostDialog.AliasInput.Value(); got != "server loadbalancer" {
		t.Errorf("alias input = %q, want %q (form state must survive error dialog)", got, "server loadbalancer")
	}

	// Fix the alias and save for real.
	// Move to end of input isn't necessary: replace via select-all + retype is
	// fiddly, so just assert a valid alias saves by resetting the input.
	m.hostDialog.AliasInput.SetValue("server-loadbalancer")
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated
	if cmd == nil {
		t.Fatal("valid alias produced no command")
	}
	msg := cmd()
	save, ok := msg.(SaveHostMsg)
	if !ok {
		t.Fatalf("cmd produced %T, want SaveHostMsg", msg)
	}
	if save.Host.Alias != "server-loadbalancer" {
		t.Errorf("saved alias = %q, want %q", save.Host.Alias, "server-loadbalancer")
	}
	if m.activeDialog != DialogNone {
		t.Errorf("activeDialog = %v, want DialogNone", m.activeDialog)
	}
}
