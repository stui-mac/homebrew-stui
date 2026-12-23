package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/forwardview"
	"stui/internal/ui/hostlist"
)

// createTestSSHConfigWithForwards writes a config whose prod-server host has
// one remote forwarding rule.
func createTestSSHConfigWithForwards(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	content := `
Host prod-server
    HostName 192.168.1.100
    User admin
    Port 2222
    IgnoreUnknown StuiForward
    StuiForward remote manual 9090 localhost:22
`
	if err := os.WriteFile(cfgPath, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test ssh config: %v", err)
	}
	return cfgPath
}

// TestForwardsActiveStateRefreshesInPlace verifies the Port Forwards tab's ● / ○ state
// refreshes in place when a forward is established or cancelled, without
// requiring the user to leave and re-enter the tab.
func TestForwardsActiveStateRefreshesInPlace(t *testing.T) {
	cfgPath := createTestSSHConfigWithForwards(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	cfg, err := sshconfig.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	host, err := sshconfig.FindHost(cfg, "prod-server")
	if err != nil {
		t.Fatalf("find host: %v", err)
	}
	if len(host.Forwards) != 1 {
		t.Fatalf("expected 1 rule in test config, got %d", len(host.Forwards))
	}
	rule := host.Forwards[0]

	_, _ = app.Update(hostlist.ConnectMsg{Host: *host})
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected}})

	var idx int
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeForwards {
			idx = tab.Index
		}
	}
	_, _ = app.Update(SwitchToTabMsg{Index: idx})
	app.ToastMessage = ""

	if view := app.View(); strings.Contains(view, "●") {
		t.Fatalf("rule should start inactive, got:\\n%s", view)
	}

	// Real keypress path: Enter on the selected rule must emit ToggleMsg.
	app.ToastMessage = ""
	_, enterCmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if enterCmd == nil {
		t.Fatalf("enter on forwards tab emitted no command")
	}
	toggle, ok := enterCmd().(forwardview.ToggleMsg)
	if !ok {
		t.Fatalf("enter emitted %T, want ToggleMsg", enterCmd())
	}
	t.Logf("ToggleMsg: %+v", toggle)
	if toggle.Rule.Key() != rule.Key() || !toggle.Enable {
		t.Fatalf("unexpected ToggleMsg: %+v", toggle)
	}
	// Route the ToggleMsg: without a real master session this yields a
	// ForwardDoneMsg with an error, proving the routing works.
	_, toggleCmd := app.Update(toggle)
	if toggleCmd == nil {
		t.Fatalf("ToggleMsg produced no action command")
	}

	// Establish the forward (success path).
	_, _ = app.Update(ForwardDoneMsg{Host: "prod-server", Rule: rule, Enable: true})
	if view := app.View(); !strings.Contains(view, "●") {
		t.Fatalf("active dot missing after establish:\\n%s", view)
	}

	// Cancel it again.
	_, _ = app.Update(ForwardDoneMsg{Host: "prod-server", Rule: rule, Enable: false})
	if view := app.View(); strings.Contains(view, "●") {
		t.Fatalf("active dot still present after cancel:\\n%s", view)
	}
}
