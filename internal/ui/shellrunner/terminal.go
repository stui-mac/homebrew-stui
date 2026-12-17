package shellrunner

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/atotto/clipboard"
	osc52 "github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"stui/internal/ssh/master"
	"stui/internal/ssh/shell"
)

// TerminalOutputMsg signals that new output has arrived from an embedded
// terminal (interactive shell or in-flight master connection).
// Consumers should re-render the terminal view and re-register the event listener.
type TerminalOutputMsg struct {
	Term *EmbeddedTerminal
}

// TerminalExitedMsg signals that the embedded shell process has terminated.
// Detached is true when the shell was explicitly detached via Detach (e.g. F12),
// which leaves the SSH master connection alive.
type TerminalExitedMsg struct {
	Host     string
	Shell    *EmbeddedShell
	Err      error
	Detached bool
}

// EmbeddedTerminal is a PTY-backed terminal view: it drains the master side of
// a PTY into a VT emulator (charmbracelet/x/vt), renders the emulated screen
// and forwards keyboard input back to the attached process.
//
// It is used both for interactive SSH shells (EmbeddedShell) and for displaying
// the in-flight OpenSSH master connection so the user can answer prompts
// (passwords, YubiKey touches, host key fingerprints) directly in the TUI.
type EmbeddedTerminal struct {
	// Host is the host alias the terminal is attached to.
	Host string

	mu        sync.Mutex
	emu       *vt.SafeEmulator
	master    *os.File
	cols      int
	rows      int
	exited    bool
	suspended bool // true while detached: process keeps running, input is not forwarded
	stopRead  bool // set by Close: the read loop winds down and closes the master fd
	observer  func([]byte)

	// Mouse text selection: inclusive cell coordinates of the drag anchor
	// (selX0/selY0) and its current end (selX1/selY1). Guarded by mu.
	// The mark is transient: it only exists while dragging and is cleared
	// on release, so a stale highlight can never linger over the screen.
	hasSelection bool
	selecting    bool
	selX0        int
	selY0        int
	selX1        int
	selY1        int

	events chan tea.Msg
}

// NewAttachedTerminal takes ownership of the master side of an already-sized
// PTY whose slave end is attached to a running process, and starts draining it
// into a VT emulator. The process lifecycle itself is not managed here; use
// this when the caller supervises the child (e.g. MasterSession) or when no
// exit notification is needed.
func NewAttachedTerminal(ptmx *os.File, host string, cols, rows int) *EmbeddedTerminal {
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	t := &EmbeddedTerminal{
		Host:   host,
		emu:    vt.NewSafeEmulator(cols, rows),
		master: ptmx,
		cols:   cols,
		rows:   rows,
		events: make(chan tea.Msg, 1),
	}

	go t.readLoop()
	go t.replyLoop()
	return t
}

// replyLoop drains the replies the emulator generates for host queries
// (device attributes, in-band resize notifications, ...) and forwards them to
// the child process via the PTY master. x/vt writes these replies into an
// io.Pipe that blocks until consumed: without this drain the first query
// (tmux sends DA on attach) deadlocks emu.Write while it holds the emulator
// mutex, freezing every subsequent render. The loop exits when the emulator
// is closed (read loop teardown delivers EOF) or the PTY master goes away.
func (t *EmbeddedTerminal) replyLoop() {
	buf := make([]byte, 4*1024)
	for {
		n, err := t.emu.Read(buf)
		if n > 0 {
			t.mu.Lock()
			m := t.master
			t.mu.Unlock()
			if m == nil {
				return
			}
			if _, werr := m.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// readLoop streams PTY output into the VT emulator and coalesces redraw
// notifications. Any registered output observer sees the raw bytes first
// (used e.g. to detect the STUI_READY token).
//
// The loop owns the master fd exclusively and is the only place it is closed:
// it waits for readability with a bounded poll timeout instead of blocking
// indefinitely in read(2). Closing an os.File while another goroutine is
// blocked reading it does not interrupt the read on macOS/BSD — the fd close
// is deferred until the read returns, which never happens while the PTY is
// alive, so the child never sees SIGHUP and Close() deadlocks the teardown.
// Polling with a stop flag makes Close cooperative and race-free.
func (t *EmbeddedTerminal) readLoop() {
	defer func() {
		t.closeMaster()
		// Unblock replyLoop: closing the emulator delivers EOF on its reply
		// pipe. Rendering is unaffected — only the reply pipe is closed.
		_ = t.emu.Close()
	}()

	buf := make([]byte, 32*1024)
	for {
		t.mu.Lock()
		m := t.master
		t.mu.Unlock()
		if m == nil || !t.waitReadable(m) {
			return
		}
		n, rerr := m.Read(buf)
		if n > 0 {
			t.mu.Lock()
			observer := t.observer
			t.mu.Unlock()
			if observer != nil {
				observer(buf[:n])
			}
			_, _ = t.emu.Write(buf[:n])
			select {
			case t.events <- TerminalOutputMsg{Term: t}:
			default: // a pending notification already forces a redraw
			}
		}
		if rerr != nil {
			t.markExited()
			return
		}
	}
}

// waitReadable blocks until the master fd becomes readable (data available,
// hangup or error — all of which make read(2) return promptly) or the reader
// is asked to stop. It returns false when the loop should exit.
func (t *EmbeddedTerminal) waitReadable(m *os.File) bool {
	rc, err := m.SyscallConn()
	if err != nil {
		return false
	}
	var rawfd uintptr
	_ = rc.Control(func(fd uintptr) { rawfd = fd })
	if rawfd == ^uintptr(0) {
		return false
	}
	const pollTimeoutMs = 100 // Close() latency bound
	pfs := []unix.PollFd{{Fd: int32(rawfd), Events: unix.POLLIN}}
	for {
		t.mu.Lock()
		stop := t.stopRead
		t.mu.Unlock()
		if stop {
			return false
		}
		n, err := unix.Poll(pfs, pollTimeoutMs)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return false // fd went away underneath us
		}
		if n == 0 {
			continue // timeout: re-check the stop flag
		}
		revents := pfs[0].Revents
		if revents&unix.POLLNVAL != 0 {
			return false
		}
		if revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 {
			return true // let Read surface the data or the EOF/EIO error
		}
	}
}

// closeMaster closes the PTY master fd exactly once. Only the read loop calls
// it (via defer), so it can never race with an in-flight read.
func (t *EmbeddedTerminal) closeMaster() {
	t.mu.Lock()
	m := t.master
	t.master = nil
	t.mu.Unlock()
	if m != nil {
		_ = m.Close()
	}
}

// Events returns the channel on which terminal messages are delivered.
// Messages are coalesced: while the channel is full, further output
// notifications are dropped since a pending message already forces a redraw.
func (t *EmbeddedTerminal) Events() <-chan tea.Msg {
	return t.events
}

// Exited reports whether the attached process has terminated (or the PTY
// reached EOF).
func (t *EmbeddedTerminal) Exited() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exited
}

// SetOutputObserver registers a callback invoked with every chunk of raw PTY
// output before it is fed into the emulator. Intended for token detection on
// streams that bypass the master session's built-in watcher.
func (t *EmbeddedTerminal) SetOutputObserver(fn func([]byte)) {
	t.mu.Lock()
	t.observer = fn
	t.mu.Unlock()
}

func (t *EmbeddedTerminal) markExited() {
	t.mu.Lock()
	t.exited = true
	t.mu.Unlock()
}

// Detached reports whether the terminal is currently suspended (detached).
func (t *EmbeddedTerminal) Detached() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.suspended
}

// WriteInput sends raw bytes to the attached process via the PTY. Input is
// ignored while the terminal is suspended (detached) so a backgrounded
// session stays idle.
func (t *EmbeddedTerminal) WriteInput(p []byte) {
	t.mu.Lock()
	exited := t.exited
	susp := t.suspended
	m := t.master
	t.mu.Unlock()
	if exited || susp || m == nil || len(p) == 0 {
		return
	}
	_, _ = m.Write(p)
}

// --- Mouse text selection -------------------------------------------------
//
// The embedded terminal renders into a TUI pane, so mouse events arrive as
// cell coordinates and never reach the process on the PTY. Selection is
// therefore handled locally, like in a desktop terminal emulator: drag to
// mark cells, copy the marked text on release, and paste the clipboard back
// into the PTY. This works for the plain shell and the tmux client alike,
// since the text is read from the rendered emulator grid — whatever is on
// screen (shell output, tmux panes, alternate-screen apps) can be marked.

// MousePress starts a selection anchored at cell (x, y), replacing any
// previous selection. Coordinates outside the screen are clamped.
func (t *EmbeddedTerminal) MousePress(x, y int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return
	}
	x, y = clampCell(t.emu.Width(), t.emu.Height(), x, y)
	t.selecting = true
	t.hasSelection = true
	t.selX0, t.selY0 = x, y
	t.selX1, t.selY1 = x, y
}

// MouseDrag extends the ongoing selection toward cell (x, y). It is a no-op
// when no selection is in progress (e.g. stray motion events after a release).
func (t *EmbeddedTerminal) MouseDrag(x, y int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.selecting {
		return
	}
	t.selX1, t.selY1 = clampCell(t.emu.Width(), t.emu.Height(), x, y)
}

// MouseRelease finishes the drag and returns the selected text ("" when the
// selection is empty). Like a GUI terminal's copy-on-select, the mark is
// transient: the highlight is removed as soon as the button is released, so
// no stale selection lingers while subsequent output or typing scrolls the
// screen.
func (t *EmbeddedTerminal) MouseRelease() string {
	t.mu.Lock()
	t.selecting = false
	t.mu.Unlock()
	// Extract first, then drop the mark: the highlight must be gone as soon
	// as the button is released.
	text := t.SelectedText()
	t.ClearSelection()
	return text
}

// ClearSelection drops the current selection and its highlight.
func (t *EmbeddedTerminal) ClearSelection() {
	t.mu.Lock()
	t.selecting = false
	t.hasSelection = false
	t.mu.Unlock()
}

// SelectedText returns the text inside the selection rectangle — one line per
// terminal row with trailing blanks trimmed — or "" when nothing can be
// selected. The text is extracted from a consistent snapshot of the emulator
// grid, so it matches exactly what View paints (including the highlight).
func (t *EmbeddedTerminal) SelectedText() string {
	base := t.emu
	w, h := base.Width(), base.Height()
	if w < 1 || h < 1 {
		return ""
	}

	t.mu.Lock()
	x0, y0 := t.selX0, t.selY0
	x1, y1 := t.selX1, t.selY1
	none := !t.hasSelection
	t.mu.Unlock()
	if none {
		return ""
	}

	// Normalize (drag direction may be reversed) and clamp to the screen.
	x0, x1 = min(x0, x1), max(x0, x1)
	y0, y1 = min(y0, y1), max(y0, y1)
	x0, x1 = max(x0, 0), min(x1, w-1)
	y0, y1 = max(y0, 0), min(y1, h-1)

	buf := uv.NewScreenBuffer(w, h)
	base.Draw(&buf, base.Bounds())

	lines := make([]string, 0, y1-y0+1)
	for y := y0; y <= y1; y++ {
		var sb strings.Builder
		for x := x0; x <= x1; x++ {
			if cell := buf.CellAt(x, y); cell != nil {
				sb.WriteString(cell.Content)
			}
		}
		lines = append(lines, strings.TrimRight(sb.String(), " \t"))
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// clampCell clamps a cell coordinate to the current screen size.
func clampCell(w, h, x, y int) (int, int) {
	return min(max(x, 0), max(w-1, 0)), min(max(y, 0), max(h-1, 0))
}

// highlightSelection paints the current mouse selection in reverse video so
// the marked region is visible while dragging.
func (t *EmbeddedTerminal) highlightSelection(buf uv.ScreenBuffer) {
	t.mu.Lock()
	x0, y0 := t.selX0, t.selY0
	x1, y1 := t.selX1, t.selY1
	none := !t.hasSelection
	t.mu.Unlock()
	if none {
		return
	}

	w, h := buf.Width(), buf.Height()
	if w < 1 || h < 1 {
		return
	}
	// Normalize and clamp the rectangle.
	lx, hx := min(x0, x1), max(x0, x1)
	ly, hy := min(y0, y1), max(y0, y1)
	lx, hx = max(lx, 0), min(hx, w-1)
	ly, hy = max(ly, 0), min(hy, h-1)

	for y := ly; y <= hy; y++ {
		for x := lx; x <= hx; x++ {
			cell := buf.CellAt(x, y)
			if cell == nil {
				continue
			}
			cell = cell.Clone()
			cell.Style.Attrs |= uv.AttrReverse
			buf.SetCell(x, y, cell)
		}
	}
}

// CopyTextToClipboard copies text to the local system clipboard, mirroring
// the strategy used elsewhere in stui: an OSC 52 sequence is emitted for
// tmux/screen integration and the native clipboard (pbcopy, xclip, ...) is
// written as well. Either success path is enough; failures are only logged.
func CopyTextToClipboard(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to copy")
	}

	oscSeq := osc52.New(text)
	if os.Getenv("TMUX") != "" {
		_, _ = oscSeq.Tmux().WriteTo(os.Stderr)
	} else if strings.HasPrefix(os.Getenv("TERM"), "screen") {
		_, _ = oscSeq.Screen().WriteTo(os.Stderr)
	} else {
		_, _ = oscSeq.WriteTo(os.Stderr)
	}

	if err := clipboard.WriteAll(text); err != nil {
		log.Printf("[shellrunner] Native clipboard write returned: %v (OSC 52 sequence was also sent)", err)
	}
	return nil
}

// ReadClipboardText returns the current system clipboard contents, or "" when
// the clipboard is unavailable or empty.
func ReadClipboardText() string {
	text, err := clipboard.ReadAll()
	if err != nil {
		log.Printf("[shellrunner] Clipboard read failed: %v", err)
		return ""
	}
	return text
}

// Resize updates both the PTY window size and the emulator dimensions.
func (t *EmbeddedTerminal) Resize(cols, rows int) {
	if cols < 2 || rows < 2 {
		return
	}
	t.mu.Lock()
	t.cols = cols
	t.rows = rows
	m := t.master
	t.mu.Unlock()
	if m != nil {
		_ = pty.Setsize(m, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
	}
	t.emu.Resize(cols, rows)
}

// Detach suspends the terminal without killing the process: the PTY master
// stays open, output keeps being drained into the emulator, and only input
// forwarding stops. Reattach resumes the same session.
func (t *EmbeddedTerminal) Detach() {
	t.mu.Lock()
	if t.exited {
		t.mu.Unlock()
		return
	}
	t.suspended = true
	t.mu.Unlock()
}

// Reattach resumes a suspended (detached) terminal, restoring input forwarding.
func (t *EmbeddedTerminal) Reattach() {
	t.mu.Lock()
	if t.exited {
		t.mu.Unlock()
		return
	}
	t.suspended = false
	t.mu.Unlock()
}

// Close terminates the terminal for good: it asks the read loop to wind down
// (which closes the PTY master, signalling SIGHUP to the attached process) and
// stops forwarding input. Use this on teardown, not for user-initiated detach.
func (t *EmbeddedTerminal) Close() {
	t.mu.Lock()
	if t.exited {
		t.mu.Unlock()
		return
	}
	t.stopRead = true
	t.suspended = true
	t.mu.Unlock()
	// NOTE: the master fd is deliberately NOT closed here. The read loop may
	// be blocked in read(2) on it, and closing an fd under a blocked read on
	// macOS/BSD defers the close until the read returns — which never happens
	// while the PTY is alive. The read loop notices stopRead within one poll
	// interval, exits, and closes the fd itself (see closeMaster).
}

// View renders the emulated terminal screen as an ANSI-styled string, with
// the terminal cursor drawn on top of the cell it currently sits on.
//
// x/vt's Emulator.Render() deliberately does not paint a cursor: full-screen
// apps like nano position the cursor but leave it to the host to render it.
// Without this overlay no cursor is ever visible, so nano (and vim, htop, ...)
// appear to have no cursor at all. We therefore snapshot the emulator into a
// fresh ultraviolet buffer, overlay a styled cell at the cursor position
// honoring the cursor's hidden flag and style (block/underline/bar), and
// render that.
//
// Blinking is intentionally ignored: the cursor is always drawn steady, which
// is friendlier inside an embedded pane than flickering on a redraw timer.
func (t *EmbeddedTerminal) View() string {
	base := t.emu
	w := base.Width()
	h := base.Height()

	// Snapshot the emulator into a local buffer. Draw is lock-protected by
	// SafeEmulator, so this is a consistent point-in-time copy and the
	// overlays below cannot race with the PTY reader goroutine.
	buf := uv.NewScreenBuffer(w, h)
	base.Draw(&buf, base.Bounds())

	// Mouse selection highlight (reverse video over the marked rectangle).
	t.highlightSelection(buf)

	if !base.CursorHidden() {
		if pos := base.CursorPosition(); pos.X >= 0 && pos.Y >= 0 && pos.X < w && pos.Y < h {
			cell := buf.CellAt(pos.X, pos.Y)
			if cell == nil {
				cell = &uv.Cell{}
			} else {
				cell = cell.Clone()
			}

			style, _ := base.CursorStyle()
			switch style {
			case vt.CursorBlock:
				// Block cursor: reverse video, exactly what a terminal does with
				// the DECSCUSR block style (and what nano's termcap uses).
				cell.Style.Attrs |= uv.AttrReverse
			case vt.CursorUnderline, vt.CursorBar:
				// A text grid cannot draw a sub-cell bar; approximate both with a
				// single underline so the cursor stays visible.
				cell.Style.Underline = uv.UnderlineStyleSingle
			}
			if cc := base.CursorColor(); cc != nil {
				if style == vt.CursorBlock {
					// With reverse video the cell's foreground is painted as the
					// background, so route the cursor color there.
					cell.Style.Fg = cc
				} else {
					cell.Style.UnderlineColor = cc
				}
			}

			buf.SetCell(pos.X, pos.Y, cell)
		}
	}
	return padToWidth(buf.Render(), w)
}

// padToWidth pads every line of a rendered screen out to cols display cells.
// The ultraviolet renderer skips trailing blank cells when emitting a line,
// so short output (e.g. a password prompt) would otherwise collapse the
// framed terminal view to the content width. ANSI escape sequences are
// zero-width, so appending plain spaces after the rendered line is safe.
func padToWidth(s string, cols int) string {
	if cols <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if pad := cols - ansi.StringWidth(l); pad > 0 {
			lines[i] = l + strings.Repeat(" ", pad)
		}
	}
	return strings.Join(lines, "\n")
}

// EmbeddedShell runs an interactive SSH shell attached to a PTY and emulates
// the terminal inside the TUI (via charmbracelet/x/vt) instead of yielding
// the terminal with tea.ExecProcess.
type EmbeddedShell struct {
	*EmbeddedTerminal
	cmd *exec.Cmd
}

// sessionShellConfig assembles a shell.Config from an active MasterSession.
// term is the terminal emulation type for the session ("" keeps the ambient TERM).
func sessionShellConfig(session *master.MasterSession, bundlePath, term string) shell.Config {
	cfg := shell.Config{
		BundlePath: bundlePath,
		SocketPath: session.SocketPath,
		Host:       session.Host,
		Term:       term,
	}
	if session.Bundle() != nil {
		cfg.BundlePath = session.Bundle().Root()
	}
	if session.SSHBinary() != "" {
		cfg.SSHBinary = session.SSHBinary()
	}
	if session.SKHelper() != "" {
		cfg.SKHelper = session.SKHelper()
	}
	if session.ConfigFile() != "" {
		cfg.ConfigFile = session.ConfigFile()
	}
	return cfg
}

// BuildEmbeddedShellFromSession starts an embedded interactive shell for an
// active MasterSession at the given size. term selects the terminal emulation
// type reported to the remote side (see shell.ResolveTerm).
func BuildEmbeddedShellFromSession(session *master.MasterSession, bundlePath, term string, cols, rows int) (*EmbeddedShell, error) {
	if session == nil {
		return nil, errors.New("cannot launch shell: nil master session")
	}
	return NewEmbeddedShell(sessionShellConfig(session, bundlePath, term), cols, rows)
}

// NewEmbeddedShell spawns the shell command attached to a new PTY and starts
// the output reader and process waiter goroutines.
func NewEmbeddedShell(cfg shell.Config, cols, rows int) (*EmbeddedShell, error) {
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	// pty.Open returns the master first and the slave second. The child
	// process must own the slave (so the line discipline applies: echo,
	// ONLCR, signals), while the embedded terminal keeps the master.
	ptmx, pts, err := pty.Open()
	if err != nil {
		return nil, err
	}
	cfg.Stdin = pts
	cfg.Stdout = pts
	cfg.Stderr = pts

	cmd, err := shell.BuildShellCmdWithConfig(cfg)
	if err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return nil, err
	}

	if err := pty.Setsize(pts, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)}); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return nil, err
	}

	// Make the child a session leader with the PTY slave as its controlling
	// terminal so the line discipline applies (echo, ONLCR) and Ctrl+C
	// generates SIGINT for the foreground process group. The slave is passed
	// via ExtraFiles; SysProcAttr.Ctty is an index into that list.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	cmd.SysProcAttr.Ctty = 0
	cmd.ExtraFiles = append(cmd.ExtraFiles, pts)

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return nil, err
	}
	// Child process keeps its own descriptor; drop ours so EOF/HUP are only
	// signalled through the master fd.
	_ = pts.Close()

	s := &EmbeddedShell{
		EmbeddedTerminal: NewAttachedTerminal(ptmx, cfg.Host, cols, rows),
		cmd:              cmd,
	}

	// Waiter goroutine: report process termination exactly once. The PTY
	// master fd is owned exclusively by the read loop (which observes EOF as
	// soon as the child releases the slave), so it is not closed here.
	go func() {
		werr := cmd.Wait()
		s.markExited()
		// Never block: the app may have stopped listening after a suspend
		// (detach), in which case evict one stale message and retry once.
		exitMsg := TerminalExitedMsg{Host: s.Host, Shell: s, Err: werr, Detached: s.Detached()}
		select {
		case s.events <- exitMsg:
		default:
			select {
			case <-s.events:
			default:
			}
			select {
			case s.events <- exitMsg:
			default:
			}
		}
	}()

	return s, nil
}

// KeyToBytes translates a Bubble Tea key event into the raw byte sequence an
// interactive shell expects on its PTY.
func KeyToBytes(msg tea.KeyMsg) []byte {
	// NOTE: no ESC (meta) prefix is emitted for Alt/AltGr combinations.
	// Terminals report AltGr-modified characters (e.g. the Swiss-German "/")
	// as ESC-prefixed key events, which Bubble Tea surfaces with Alt=true.
	// Prefixing ESC would make the shell's readline ignore the character,
	// so printable runes are always forwarded verbatim.
	var prefix []byte

	switch msg.Type {
	case tea.KeyEnter:
		return append(prefix, '\r')
	case tea.KeySpace:
		return append(prefix, ' ')
	case tea.KeyTab, tea.KeyShiftTab:
		return append(prefix, '\t')
	case tea.KeyBackspace:
		return append(prefix, 0x7f)
	case tea.KeyEsc:
		return []byte{0x1b}
	case tea.KeyUp:
		return append(prefix, "\x1b[A"...)
	case tea.KeyDown:
		return append(prefix, "\x1b[B"...)
	case tea.KeyRight:
		return append(prefix, "\x1b[C"...)
	case tea.KeyLeft:
		return append(prefix, "\x1b[D"...)
	case tea.KeyShiftUp:
		return append(prefix, "\x1b[1;2A"...)
	case tea.KeyShiftDown:
		return append(prefix, "\x1b[1;2B"...)
	case tea.KeyShiftRight:
		return append(prefix, "\x1b[1;2C"...)
	case tea.KeyShiftLeft:
		return append(prefix, "\x1b[1;2D"...)
	case tea.KeyCtrlUp:
		return append(prefix, "\x1b[1;5A"...)
	case tea.KeyCtrlDown:
		return append(prefix, "\x1b[1;5B"...)
	case tea.KeyCtrlRight:
		return append(prefix, "\x1b[1;5C"...)
	case tea.KeyCtrlLeft:
		return append(prefix, "\x1b[1;5D"...)
	case tea.KeyHome:
		return append(prefix, "\x1b[H"...)
	case tea.KeyEnd:
		return append(prefix, "\x1b[F"...)
	case tea.KeyPgUp:
		return append(prefix, "\x1b[5~"...)
	case tea.KeyPgDown:
		return append(prefix, "\x1b[6~"...)
	case tea.KeyInsert:
		return append(prefix, "\x1b[2~"...)
	case tea.KeyDelete:
		return append(prefix, "\x1b[3~"...)
	case tea.KeyF1:
		return append(prefix, "\x1bOP"...)
	case tea.KeyF2:
		return append(prefix, "\x1bOQ"...)
	case tea.KeyF3:
		return append(prefix, "\x1bOR"...)
	case tea.KeyF4:
		return append(prefix, "\x1bOS"...)
	case tea.KeyF5:
		return append(prefix, "\x1b[15~"...)
	case tea.KeyF6:
		return append(prefix, "\x1b[17~"...)
	case tea.KeyF7:
		return append(prefix, "\x1b[18~"...)
	case tea.KeyF8:
		return append(prefix, "\x1b[19~"...)
	case tea.KeyF9:
		return append(prefix, "\x1b[20~"...)
	case tea.KeyF10:
		return append(prefix, "\x1b[21~"...)
	case tea.KeyF11:
		return append(prefix, "\x1b[23~"...)
	case tea.KeyF12:
		return append(prefix, "\x1b[24~"...)
	case tea.KeyRunes:
		return append(prefix, []byte(string(msg.Runes))...)
	}

	// ctrl+<letter> key types (KeyCtrlA..KeyCtrlZ) map to ASCII control bytes.
	if msg.Type >= tea.KeyCtrlA && msg.Type <= tea.KeyCtrlZ {
		return []byte{byte(msg.Type - tea.KeyCtrlA + 1)}
	}

	// Fallbacks for named control keys and any other representations.
	s := msg.String()
	if strings.HasPrefix(s, "ctrl+") && len(s) == 6 {
		if b, ok := ctrlByte(rune(s[5])); ok {
			return []byte{b}
		}
	}
	if s == "" {
		return nil
	}
	return []byte(s)
}

// ctrlByte maps a letter rune to its ASCII control byte (ctrl+a => 0x01).
func ctrlByte(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r - 'a' + 1), true
	case r == '[': // ctrl+[ => escape
		return 0x1b, true
	case r == ' ': // ctrl+space => NUL
		return 0x00, true
	}
	return 0, false
}
