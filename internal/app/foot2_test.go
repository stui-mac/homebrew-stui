package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

// TestForwardsFooterState verifies the app footer shows the Port Forwards
// list bindings on the forwards tab and switches to the add/edit rule form
// bindings while the rule dialog is open.
func TestForwardsFooterState(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()
	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected}})

	// Switch to the Port Forwards tab.
	var idx int
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeForwards {
			idx = tab.Index
		}
	}
	_, _ = app.Update(SwitchToTabMsg{Index: idx})

	app.ToastMessage = "" // clear the connect toast so the footer renders bindings
	listFooter := app.renderFooter()
	if !strings.Contains(listFooter, "add rule") {
		t.Fatalf("forwards list footer missing 'add rule' binding, got: %q", listFooter)
	}
	if strings.Contains(listFooter, "save rule") {
		t.Fatalf("forwards list footer should not show form bindings, got: %q", listFooter)
	}

	// Open the add-rule dialog.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	formFooter := app.renderFooter()
	for _, want := range []string{"save rule", "cancel", "field"} {
		if !strings.Contains(formFooter, want) {
			t.Fatalf("form footer missing %q, got: %q", want, formFooter)
		}
	}
	if strings.Contains(formFooter, "add rule") {
		t.Fatalf("form footer should not show list bindings, got: %q", formFooter)
	}

	// esc cancels the form and restores the list footer.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	backFooter := app.renderFooter()
	if !strings.Contains(backFooter, "add rule") {
		t.Fatalf("footer did not return to list bindings after esc, got: %q", backFooter)
	}
}
