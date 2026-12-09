package connecting

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/creack/pty"

	"stui/internal/sshconfig"
	"stui/internal/ui/shellrunner"
)

func TestConnectingModel_Init(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "web-prod", HostName: "192.168.1.10", User: "deploy", Port: 2222}
	m := New(host, 80, 24)

	cmd := m.Init()
	if cmd == nil {
		t.Fatal("expected Init to return non-nil cmd")
	}

	view := m.View()
	if !strings.Contains(view, "web-prod") {
		t.Errorf("expected view to contain host alias, got %q", view)
	}
	if !strings.Contains(view, "192.168.1.10") {
		t.Errorf("expected view to contain hostname, got %q", view)
	}
	if !strings.Contains(view, "deploy@") {
		t.Errorf("expected view to contain user, got %q", view)
	}
	if !strings.Contains(view, ":2222") {
		t.Errorf("expected view to contain port, got %q", view)
	}
}

func TestConnectingModel_WindowResize(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "bastion"}
	m := New(host, 80, 24)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if m.Width != 120 || m.Height != 40 {
		t.Errorf("expected dimensions 120x40, got %dx%d", m.Width, m.Height)
	}
}

func TestConnectingModel_CancelKeyFallback(t *testing.T) {
	// Without an attached terminal (e.g. startup still pending), esc cancels.
	host := sshconfig.HostEntry{Alias: "bastion"}
	m := New(host, 80, 24)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected cancel cmd on Esc")
	}

	msg := cmd()
	cancelMsg, ok := msg.(CancelConnectMsg)
	if !ok || cancelMsg.Host != "bastion" {
		t.Fatalf("expected CancelConnectMsg for bastion, got %#v", msg)
	}
}

func TestConnectingModel_QuitKeyCancels(t *testing.T) {
	// On the connecting screen q means "back to hosts" (cancel), not quit.
	host := sshconfig.HostEntry{Alias: "bastion"}
	m := New(host, 80, 24)

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("expected cancel cmd on q")
	}
	msg := cmd()
	cancelMsg, ok := msg.(CancelConnectMsg)
	if !ok || cancelMsg.Host != "bastion" {
		t.Fatalf("expected CancelConnectMsg for bastion, got %#v", msg)
	}
}

// newTestTerminal spins up a PTY-backed terminal running `cat`, so key
// forwarding can be verified end to end (input is echoed back into the view).
func newTestTerminal(t *testing.T, host string) *shellrunner.EmbeddedTerminal {
	t.Helper()

	// pty.Open returns the master first and the slave second: the child
	// owns the slave, the terminal keeps the master.
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open failed: %v", err)
	}
	_ = pty.Setsize(pts, &pty.Winsize{Rows: 10, Cols: 40})

	cmd := exec.Command("cat")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start failed: %v", err)
	}
	_ = pts.Close()

	return shellrunner.NewAttachedTerminal(ptmx, host, 40, 10)
}

func TestConnectingModel_TerminalInputForwarding(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "bastion"}
	m := New(host, 80, 24)

	term := newTestTerminal(t, host.Alias)
	m, _ = m.Update(TerminalReadyMsg{Host: host.Alias, Term: term})
	if m.Term == nil {
		t.Fatal("expected terminal to be attached via TerminalReadyMsg")
	}

	// Keys must go to the PTY now, not trigger the cancel fallback.
	time.Sleep(300 * time.Millisecond) // let cat attach to the pty first
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd != nil {
		t.Error("expected no cmd when forwarding keys to the terminal")
	}
	// Submit the line so `cat` flushes it back (canonical-mode tty buffers
	// partial lines until Enter).
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Error("expected no cmd when forwarding Enter to the terminal")
	}

	deadline := time.After(3 * time.Second)
	for {
		if strings.Contains(term.View(), "y") {
			return
		}
		select {
		case <-term.Events():
		case <-deadline:
			t.Fatalf("timed out waiting for echoed input, view:\n%s", term.View())
		}
	}
}

func TestConnectingModel_TerminalRenderedInView(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "bastion"}
	m := New(host, 80, 24)

	term := newTestTerminal(t, host.Alias)
	m, _ = m.Update(TerminalReadyMsg{Host: host.Alias, Term: term})

	view := m.View()
	if strings.Contains(view, "Starting OpenSSH master connection") {
		t.Error("expected placeholder to be replaced by terminal view")
	}
	if !strings.Contains(view, "Ctrl+C") {
		t.Errorf("expected interrupt hint in view, got %q", view)
	}
}
