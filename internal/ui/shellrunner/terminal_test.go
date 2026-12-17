package shellrunner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"stui/internal/ssh/shell"
)

func TestEmbeddedShell_Lifecycle(t *testing.T) {
	// Use /bin/echo as a fake "ssh" binary: it prints its args into the PTY
	// and exits immediately.
	cfg := shell.Config{
		SSHBinary: "/bin/echo",
		Host:      "test-host",
	}

	s, err := NewEmbeddedShell(cfg, 80, 24)
	if err != nil {
		t.Fatalf("NewEmbeddedShell failed: %v", err)
	}

	var (
		sawOutput bool
		exitMsg   TerminalExitedMsg
	)
	deadline := time.After(3 * time.Second)
drain:
	for {
		select {
		case msg := <-s.Events():
			switch m := msg.(type) {
			case TerminalOutputMsg:
				sawOutput = true
			case TerminalExitedMsg:
				exitMsg = m
				break drain
			}
		case <-deadline:
			t.Fatalf("timed out waiting for embedded shell messages")
		}
	}

	// Output notifications are coalesced on a capacity-1 channel and the exit
	// message may evict a pending one, so the output may or may not surface as
	// a TerminalOutputMsg. What must hold: the echoed args made it through the
	// PTY into the rendered view (the reader can lag slightly behind exit).
	if !sawOutput {
		viewDeadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(s.View(), "test-host") && time.Now().Before(viewDeadline) {
			select {
			case <-s.Events():
			default:
				time.Sleep(5 * time.Millisecond)
			}
		}
		if !strings.Contains(s.View(), "test-host") {
			t.Errorf("expected terminal output (message or rendered view), got: %q", s.View())
		}
	}
	if exitMsg.Host != "test-host" {
		t.Errorf("expected exit msg host %q, got %q", "test-host", exitMsg.Host)
	}
	if exitMsg.Detached {
		t.Error("expected non-detached exit")
	}
	if !s.Exited() {
		t.Error("expected shell to report Exited")
	}

	view := s.View()
	if !strings.Contains(view, "test-host") {
		t.Errorf("expected terminal view to contain echoed host, got: %q", view)
	}
}

func TestEmbeddedShell_SuspendResume(t *testing.T) {
	// Fake "ssh" binary: an infinite echo loop that ignores its args and
	// stays alive until the PTY master is closed.
	script := writeFakeShellScript(t)

	cfg := shell.Config{
		SSHBinary: script,
		Host:      "test-host",
	}
	s, err := NewEmbeddedShell(cfg, 80, 24)
	if err != nil {
		t.Fatalf("NewEmbeddedShell failed: %v", err)
	}

	// Wait for the first output so the shell is up.
	waitForOutput(t, s)

	// Suspend: the process must keep running.
	s.Detach()
	if !s.Detached() {
		t.Fatal("expected shell to report Detached")
	}
	if s.Exited() {
		t.Fatal("shell must not exit on detach; connection should stay alive")
	}

	// Input while suspended is ignored.
	s.WriteInput([]byte("suspended-line\r"))

	// Resume the same session.
	s.Reattach()
	if s.Detached() {
		t.Fatal("expected shell to no longer be Detached after Reattach")
	}
	s.WriteInput([]byte("resumed-line\r"))

	// The resumed line must reach the (still-running) shell.
	waitForViewContains(t, s, "resumed-line")
	if s.Exited() {
		t.Fatal("shell exited unexpectedly during suspend/resume cycle")
	}

	// Close terminates for good.
	s.Close()
	waitForExit(t, s)
	if !s.Exited() {
		t.Fatal("expected Exited after Close")
	}
}

func TestEmbeddedShell_RendersCursor(t *testing.T) {
	// Full-screen apps like nano rely on the host to draw the cursor: x/vt
	// tracks the cursor position but Emulator.Render() never paints it. The
	// embedded shell must overlay it, or nano appears cursor-less.
	script := writeFakeShellScript(t)
	s, err := NewEmbeddedShell(shell.Config{SSHBinary: script, Host: "test-host"}, 80, 24)
	if err != nil {
		t.Fatalf("NewEmbeddedShell failed: %v", err)
	}
	defer s.Close()
	waitForOutput(t, s)

	// A visible block cursor is rendered with reverse video (SGR param 7).
	// The renderer may combine it with other SGR params (e.g. colors), so
	// match both the standalone and combined forms.
	hasReverse := func(v string) bool {
		return strings.Contains(v, "\x1b[7m") || strings.Contains(v, ";7m")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !hasReverse(s.View()) {
		if time.Now().After(deadline) {
			t.Fatal("expected reverse-video cursor sequence in View()")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A program hiding the cursor (e.g. before drawing its own UI) must
	// suppress the overlay, otherwise a phantom cursor would flicker.
	if _, err := s.emu.Write([]byte("\x1b[?25l")); err != nil {
		t.Fatalf("failed to hide cursor: %v", err)
	}
	if !s.emu.CursorHidden() {
		t.Fatal("expected cursor to be hidden after DEC cursor-hide sequence")
	}
	if v := s.View(); hasReverse(v) {
		t.Fatal("cursor overlay must not render while the cursor is hidden")
	}

	// And reappears when the program shows it again.
	if _, err := s.emu.Write([]byte("\x1b[?25h")); err != nil {
		t.Fatalf("failed to show cursor: %v", err)
	}
	if v := s.View(); !hasReverse(v) {
		t.Fatal("expected cursor overlay to reappear after DEC cursor-show sequence")
	}
}

func writeFakeShellScript(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-ssh.sh")
	body := "#!/bin/sh\necho fake-shell-ready\nwhile :; do read -r line 2>/dev/null || exit 0; echo \"shell: $line\"; done\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("failed to write fake shell script: %v", err)
	}
	return path
}

func waitForOutput(t *testing.T, s *EmbeddedShell) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case msg := <-s.Events():
			if _, ok := msg.(TerminalOutputMsg); ok {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for shell output")
		}
	}
}

func waitForViewContains(t *testing.T, s *EmbeddedShell, want string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if strings.Contains(s.View(), want) {
			return
		}
		select {
		case <-s.Events():
		case <-deadline:
			t.Fatalf("timed out waiting for view to contain %q, view:\n%s", want, s.View())
		}
	}
}

func waitForExit(t *testing.T, s *EmbeddedShell) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if s.Exited() {
			return
		}
		select {
		case <-s.Events():
		case <-deadline:
			t.Fatal("timed out waiting for shell exit")
		}
	}
}

func TestKeyToBytes(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyMsg
		want string
	}{
		{"runes", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi")}, "hi"},
		{"enter", tea.KeyMsg{Type: tea.KeyEnter}, "\r"},
		{"space", tea.KeyMsg{Type: tea.KeySpace}, " "},
		{"tab", tea.KeyMsg{Type: tea.KeyTab}, "\t"},
		{"backspace", tea.KeyMsg{Type: tea.KeyBackspace}, "\x7f"},
		{"up", tea.KeyMsg{Type: tea.KeyUp}, "\x1b[A"},
		{"pgup", tea.KeyMsg{Type: tea.KeyPgUp}, "\x1b[5~"},
		{"ctrl+c", tea.KeyMsg{Type: tea.KeyCtrlC}, "\x03"},
		{"ctrl+d", tea.KeyMsg{Type: tea.KeyCtrlD}, "\x04"},
		{"f12", tea.KeyMsg{Type: tea.KeyF12}, "\x1b[24~"},
		// AltGr-modified runes (e.g. Swiss "/" reported as Alt+/) must be
		// forwarded verbatim, without an ESC prefix.
		{"altgr+slash", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/"), Alt: true}, "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(KeyToBytes(tt.msg))
			if got != tt.want {
				t.Errorf("KeyToBytes(%v) = %q, want %q", tt.msg, got, tt.want)
			}
		})
	}
}

// TestEmbeddedTerminal_DeviceAttributesReply guards against a deadlock: x/vt
// answers host queries (tmux sends a DA query on attach) by writing the reply
// into an io.Pipe that blocks until consumed. The terminal must drain those
// replies back into the PTY master, or the first query freezes emu.Write —
// and with it the whole UI, which renders under the same emulator mutex.
func TestEmbeddedTerminal_DeviceAttributesReply(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}

	// The child captures everything it receives on stdin. Raw mode is
	// required: in canonical mode the line discipline would buffer the
	// newline-less DA reply instead of delivering it to the reader.
	out := filepath.Join(t.TempDir(), "reply.bin")
	cmd := exec.Command("/bin/sh", "-c", "stty raw -echo; cat > \"$1\"", "sh", out)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = pts.Close()
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	term := NewAttachedTerminal(ptmx, "test-host", 80, 24)
	t.Cleanup(term.Close)

	// Feeding a DA query must not block while the reply is drained.
	done := make(chan struct{})
	go func() {
		_, _ = term.emu.Write([]byte("\x1b[c"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emu.Write blocked on DA query: emulator replies are not drained")
	}

	// The reply must reach the child process via the PTY master.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(out); strings.Contains(string(data), "\x1b[?") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, _ := os.ReadFile(out)
	t.Fatalf("child never received a DA reply, got: %q", data)
}

// TestEmbeddedTerminal_ViewPaddedToWidth guards against the framed terminal
// view collapsing to the content width: the ultraviolet renderer trims
// trailing blank cells, so short output (e.g. an SSH password prompt) used to
// render only as wide as the prompt. View must pad every line out to the
// emulator width so the surrounding box keeps a stable size.
func TestEmbeddedTerminal_ViewPaddedToWidth(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	const cols, rows = 100, 20
	if err := pty.Setsize(pts, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		t.Fatalf("Setsize: %v", err)
	}

	cmd := exec.Command("/bin/sh", "-c", "printf 'user@host password: '; sleep 2")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = pts.Close()

	term := NewAttachedTerminal(ptmx, "test-host", cols, rows)
	t.Cleanup(term.Close)

	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(term.View(), "password:") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	view := term.View()
	lines := strings.Split(view, "\n")
	if len(lines) != rows {
		t.Errorf("expected %d rendered lines, got %d", rows, len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != cols {
			t.Errorf("line %d: expected display width %d, got %d (%q)", i, cols, w, l)
		}
	}
}

func TestEmbeddedTerminal_MouseSelection(t *testing.T) {
	// Drive an attached terminal directly through a PTY pair: feed known
	// lines into the emulator, then verify mouse drag/copy semantics on the
	// rendered grid.
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open failed: %v", err)
	}
	defer ptmx.Close()
	defer pts.Close()

	term := NewAttachedTerminal(ptmx, "test-host", 20, 5)
	defer term.Close()

	if _, err := pts.WriteString("hello\r\nworld\r\n"); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(term.View(), "hello") {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for output, view:\n%s", term.View())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Without a selection there is no highlight and no text.
	if got := term.SelectedText(); got != "" {
		t.Errorf("expected empty selection, got %q", got)
	}

	// Drag bottom-up from (4,1) to (0,0) — the order on purpose, to exercise
	// normalization. Selection follows document order (stream semantics):
	// the top point's row runs from its column to end-of-line ("hello"), the
	// bottom point's row from start-of-line to its column ("world" — col 4
	// is the last letter, so the whole word).
	term.MousePress(4, 1)
	term.MouseDrag(0, 0)
	got := term.MouseRelease()
	if got != "hello\nworld" {
		t.Errorf("SelectedText = %q, want %q", got, "hello\nworld")
	}

	// While dragging, the marked rectangle is highlighted.
	before := term.View()
	term.MousePress(0, 0)
	term.MouseDrag(4, 1)
	if marked := term.View(); !hasReverseAnsi(marked) || marked == before {
		t.Error("expected the marked region to be highlighted while dragging")
	}

	// Releasing copies the text and drops the mark at once: no stale
	// highlight may linger over subsequent output or typing.
	if text := term.MouseRelease(); text != "hello\nworld" {
		t.Errorf("release text = %q, want %q", text, "hello\nworld")
	}
	if v := term.View(); v != before {
		t.Error("expected the selection highlight to be gone after release")
	}
	if got := term.SelectedText(); got != "" {
		t.Errorf("expected empty selection after release, got %q", got)
	}

	// A single-row drag trims trailing blanks.
	term.MousePress(4, 0)
	term.MouseDrag(19, 0)
	if got := term.MouseRelease(); got != "o" {
		t.Errorf("single-cell selection = %q, want %q", got, "o")
	}
}

// hasReverseAnsi reports whether s contains a reverse-video SGR sequence.
func hasReverseAnsi(s string) bool {
	return strings.Contains(s, "\x1b[7m") || strings.Contains(s, ";7m")
}
