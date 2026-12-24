package sessionhub

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"stui/internal/sshconfig"
)

func TestSessionHub_NavigationAndHotkeys(t *testing.T) {
	host := sshconfig.HostEntry{
		Alias:    "app-server",
		HostName: "10.0.0.5",
		User:     "ubuntu",
		Port:     22,
	}

	m := New(host, nil, 80, 24)

	// Check initial state
	if m.ActiveButton != ButtonShell {
		t.Fatalf("expected initial button to be Shell, got %d", m.ActiveButton)
	}

	view := m.View()
	if !strings.Contains(view, "app-server") {
		t.Errorf("expected view to contain host alias, got %q", view)
	}
	if !strings.Contains(view, "10.0.0.5") {
		t.Errorf("expected view to contain hostname, got %q", view)
	}
	if !strings.Contains(view, "ubuntu") {
		t.Errorf("expected view to contain user, got %q", view)
	}

	// Test Tab navigation
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ActiveButton != ButtonSFTP {
		t.Fatalf("expected button after Tab to be SFTP, got %d", m.ActiveButton)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ActiveButton != ButtonForwards {
		t.Fatalf("expected button after Tab to be Forwards, got %d", m.ActiveButton)
	}

	// Test Hotkey 's'
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 's' hotkey")
	}
	msg := cmd()
	if shellMsg, ok := msg.(OpenShellMsg); !ok || shellMsg.Host != "app-server" {
		t.Fatalf("expected OpenShellMsg for app-server, got %#v", msg)
	}

	// Test Hotkey 'f'
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'f' hotkey")
	}
	msg = cmd()
	if sftpMsg, ok := msg.(LaunchSFTPMsg); !ok || sftpMsg.Host != "app-server" {
		t.Fatalf("expected LaunchSFTPMsg for app-server, got %#v", msg)
	}

	// Test Hotkey 'd'
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'd' hotkey")
	}
	msg = cmd()
	if discMsg, ok := msg.(DisconnectMsg); !ok || discMsg.Host != "app-server" {
		t.Fatalf("expected DisconnectMsg for app-server, got %#v", msg)
	}

	// Test Hotkey 'b'
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 'b' hotkey")
	}
	msg = cmd()
	if _, ok := msg.(BackToHostListMsg); !ok {
		t.Fatalf("expected BackToHostListMsg, got %#v", msg)
	}

}

func TestSessionHub_DashboardView(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "prod-db"}
	m := New(host, nil, 80, 24)

	view := m.View()
	if strings.Contains(view, "Connected Session Dashboard") {
		t.Errorf("expected view not to contain dashboard header, got %q", view)
	}
	if !strings.Contains(view, "prod-db") {
		t.Errorf("expected view to contain host alias, got %q", view)
	}
	if !strings.Contains(view, "[S] Shell") {
		t.Errorf("expected view to contain shell action button, got %q", view)
	}
}

func TestSessionHub_TmuxSupport(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server"}
	m := New(host, nil, 80, 24)

	// Without tmux support: no [T] button, hotkey is inert, navigation skips it.
	if strings.Contains(m.View(), "[T] Tmux") {
		t.Errorf("expected no tmux button when tmux is unsupported, got %q", m.View())
	}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if cmd != nil {
		t.Fatalf("expected nil cmd for 't' hotkey when tmux unsupported, got %#v", cmd())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // Shell -> SFTP
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // SFTP -> Forwards
	if m.ActiveButton != ButtonForwards {
		t.Fatalf("expected navigation Shell -> SFTP -> Forwards, got %d", m.ActiveButton)
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // Forwards -> Disconnect
	if m.ActiveButton != ButtonDisconnect {
		t.Fatalf("expected navigation to skip tmux button (… -> Forwards -> Disconnect), got %d", m.ActiveButton)
	}

	// With tmux support: button renders, hotkey fires OpenTmuxMsg, navigation
	// includes the tmux button.
	m.SetTmuxSupported(true)
	if !strings.Contains(m.View(), "[T] Tmux") {
		t.Errorf("expected tmux button when tmux is supported, got %q", m.View())
	}
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if cmd == nil {
		t.Fatal("expected non-nil cmd for 't' hotkey when tmux supported")
	}
	if tmuxMsg, ok := cmd().(OpenTmuxMsg); !ok || tmuxMsg.Host != "app-server" {
		t.Fatalf("expected OpenTmuxMsg for app-server, got %#v", tmuxMsg)
	}

	m.ActiveButton = ButtonSFTP
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ActiveButton != ButtonTmux {
		t.Fatalf("expected navigation to include tmux button (SFTP -> Tmux), got %d", m.ActiveButton)
	}

	// Revoking support while the tmux button is focused moves focus to Shell.
	m.SetTmuxSupported(false)
	if m.ActiveButton != ButtonShell {
		t.Fatalf("expected focus to fall back to Shell when tmux support is revoked, got %d", m.ActiveButton)
	}
}

func TestSessionHub_WindowResize(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server"}
	m := New(host, nil, 80, 24)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.Width != 100 || m.Height != 30 {
		t.Errorf("expected dimensions 100x30, got %dx%d", m.Width, m.Height)
	}
}

// TestSummaryCardFullWidth verifies the summary card stretches to the full
// terminal width (like the Port Forwards box) instead of leaving a gap at
// the right edge.
func TestSummaryCardFullWidth(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server", HostName: "10.0.0.5", User: "ubuntu", Port: 22}
	for _, width := range []int{80, 120, 160} {
		m := New(host, nil, width, 30)
		view := m.View()
		// The card's top border is the first ╭ line in the view; the action
		// buttons below also start with ╭ but are intentionally narrower.
		var cardBorder string
		for _, l := range strings.Split(view, "\n") {
			if strings.HasPrefix(l, "╭") {
				cardBorder = l
				break
			}
		}
		if cardBorder == "" {
			t.Fatalf("width %d: card top border not found in view", width)
		}
		if w := ansi.StringWidth(cardBorder); w != width {
			t.Errorf("width %d: card border is %d wide, want full %d", width, w, width)
		}
	}
}
