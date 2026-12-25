package shellrunner

import (
	"bytes"
	"errors"
	"fmt"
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

// ClipboardCopyMsg carries text captured from an OSC 52 clipboard sequence
// emitted by the attached program (tmux copies completed mouse selections
// this way). Consumers copy the text to the local clipboard.
type ClipboardCopyMsg struct {
	Host string
	Text string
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

	// Mouse text selection: inclusive cell columns of the drag anchor
	// (selX0/selDY0) and its current end (selX1/selDY1). Rows are stored as
	// the distance from the bottom of the merged (scrollback + live screen)
	// buffer, so a mark stays glued to its text even while new output pushes
	// it upward. Guarded by mu.
	// The mark is transient: it only exists while dragging and is cleared
	// on release, so a stale highlight can never linger over the screen.
	hasSelection bool
	selecting    bool
	selX0        int
	selDY0       int
	selX1        int
	selDY1       int

	// scrollUp is the number of lines the viewport is scrolled back from the
	// bottom of the merged (scrollback + live screen) buffer. 0 pins the view
	// to live output. Guarded by mu.
	scrollUp int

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

// pushEvent delivers a message that must not be dropped (unlike coalesced
// output notifications): if the channel is full it evicts one pending
// notification and retries once.
func (t *EmbeddedTerminal) pushEvent(msg tea.Msg) {
	select {
	case t.events <- msg:
	default:
		select {
		case <-t.events:
		default:
		}
		select {
		case t.events <- msg:
		default:
		}
	}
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
// session stays idle. Forwarding input pins the viewport back to live
// output, like a GUI terminal does when you type while scrolled up.
func (t *EmbeddedTerminal) WriteInput(p []byte) {
	t.mu.Lock()
	exited := t.exited
	susp := t.suspended
	m := t.master
	t.mu.Unlock()
	if exited || susp || m == nil || len(p) == 0 {
		return
	}
	t.ScrollToBottom()
	_, _ = m.Write(p)
}

// --- Scrollback viewport ---------------------------------------------------
//
// The VT emulator records every line that scrolls off the top of the live
// screen into its scrollback ring buffer. The methods below move a viewport
// window through that merged (scrollback + screen) history; the terminal
// keeps rendering into the same pane, only the part of the history shown
// changes. Scrolling never touches the PTY: the attached process keeps
// running and its output keeps flowing, exactly like a GUI terminal's
// scrollback. (tmux manages its own history instead — its client renders
// copy-mode itself, so the app forwards wheel events to the PTY there.)

// AltScreenActive reports whether the attached program currently renders on
// the terminal's alternate screen — the signal every full-screen TUI uses
// (vim, nano, htop, claude code, ...). While it is true the scrollback
// viewport is disabled: the alternate screen produces no history of its own,
// so scrolling would only overlay stale main-screen lines on top of the
// running application's UI.
func (t *EmbeddedTerminal) AltScreenActive() bool {
	return t.emu.IsAltScreen()
}

// ScrollUp moves the viewport n lines back into the scrollback, clamped to
// the oldest recorded line. It is a no-op — and snaps the viewport back to
// live output — while a full-screen app owns the alternate screen.
func (t *EmbeddedTerminal) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	t.mu.Lock()
	if t.emu.IsAltScreen() {
		t.scrollUp = 0
		t.mu.Unlock()
		return
	}
	t.scrollUp = min(t.scrollUp+n, t.emu.ScrollbackLen())
	t.mu.Unlock()
}

// ScrollDown moves the viewport n lines toward live output, clamped at the
// bottom (scrollUp == 0).
func (t *EmbeddedTerminal) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	t.mu.Lock()
	t.scrollUp = max(t.scrollUp-n, 0)
	t.mu.Unlock()
}

// ScrollToBottom pins the viewport back to live output.
func (t *EmbeddedTerminal) ScrollToBottom() {
	t.mu.Lock()
	t.scrollUp = 0
	t.mu.Unlock()
}

// ScrollTop jumps the viewport to the oldest line in the scrollback. Like
// ScrollUp it is disabled while a full-screen app owns the alternate screen.
func (t *EmbeddedTerminal) ScrollTop() {
	t.mu.Lock()
	if t.emu.IsAltScreen() {
		t.scrollUp = 0
		t.mu.Unlock()
		return
	}
	t.scrollUp = t.emu.ScrollbackLen()
	t.mu.Unlock()
}

// ScrolledUp reports whether the viewport is detached from live output.
func (t *EmbeddedTerminal) ScrolledUp() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scrollUp > 0
}

// ScrollOffset returns the number of lines the viewport is scrolled back
// from the bottom of the merged buffer.
func (t *EmbeddedTerminal) ScrollOffset() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scrollUp
}

// distFromBottomLocked maps a viewport row to its distance from the bottom
// of the merged (scrollback + screen) buffer. Callers must hold t.mu.
func (t *EmbeddedTerminal) distFromBottomLocked(row int) int {
	sbLen := t.emu.ScrollbackLen()
	h := t.emu.Height()
	top := max(sbLen-t.scrollUp, 0)
	abs := min(top+row, sbLen+h-1)
	return sbLen + h - 1 - abs
}

// selRow is one selected buffer row: a merged-buffer index (scrollback +
// screen) with its inclusive column span.
type selRow struct {
	abs    int
	x0, x1 int
}

// selectionRowsLocked resolves the current two-point mark into the stream of
// selected rows, oldest first, with stream semantics: the topmost point's row
// runs from its column to end-of-line, the bottommost point's row runs from
// start-of-line to its column, and every row in between is selected in full.
// A single-row selection is a plain column span between the two columns.
// Callers must hold t.mu.
func (t *EmbeddedTerminal) selectionRowsLocked(w int) []selRow {
	h := t.emu.Height()
	total := t.emu.ScrollbackLen() + h
	if w < 1 || total < 1 {
		return nil
	}
	// Convert the bottom-anchored rows to merged indices. Whichever point is
	// on top starts the stream (its column to end-of-line) and whichever is
	// below ends it (start-of-line to its column); each point keeps its own
	// column regardless of the drag direction.
	aIdx := total - 1 - t.selDY0
	eIdx := total - 1 - t.selDY1
	topIdx, botIdx := aIdx, eIdx
	topX, botX := t.selX0, t.selX1
	if aIdx > eIdx {
		topIdx, botIdx = eIdx, aIdx
		topX, botX = t.selX1, t.selX0
	}
	topIdx = max(topIdx, 0)
	botIdx = min(botIdx, total-1)

	rows := make([]selRow, 0, botIdx-topIdx+1)
	for abs := topIdx; abs <= botIdx; abs++ {
		var x0, x1 int
		switch {
		case abs == topIdx && abs == botIdx:
			// Single row: span between the two columns.
			x0, x1 = min(topX, botX), max(topX, botX)
		case abs == topIdx:
			// Top row: from the point's column to end-of-line.
			x0, x1 = topX, w-1
		case abs == botIdx:
			// Bottom row: from start-of-line to the point's column.
			x0, x1 = 0, botX
		default:
			// Everything in between: the whole line.
			x0, x1 = 0, w-1
		}
		rows = append(rows, selRow{abs: abs, x0: max(x0, 0), x1: min(x1, w-1)})
	}
	return rows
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

// MousePress starts a selection anchored at viewport cell (x, y), replacing
// any previous selection. Coordinates outside the viewport are clamped. The
// anchor row is stored bottom-relative, so the mark follows its text through
// scrollback scrolling and new output.
//
// Selections use stream semantics (like most desktop terminals): whatever
// point is on top marks its row from that column to end-of-line, the point
// below from start-of-line to its column, and every row in between is marked
// in full — a multi-line mark is a stream of text, not a rectangle, and the
// drag direction does not change the shape.
func (t *EmbeddedTerminal) MousePress(x, y int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return
	}
	x, y = clampCell(t.emu.Width(), t.emu.Height(), x, y)
	t.selecting = true
	t.hasSelection = true
	t.selX0 = x
	t.selDY0 = t.distFromBottomLocked(y)
	t.selX1, t.selDY1 = x, t.selDY0
}

// MouseDrag extends the ongoing selection toward viewport cell (x, y). It is
// a no-op when no selection is in progress (e.g. stray motion events after a
// release).
//
// Dragging past the top or bottom edge of the viewport auto-scrolls it (one
// step per out-of-range row) and extends the selection to the edge, so
// selections taller than the window can be built by dragging beyond it —
// like a GUI terminal. This only moves the local scrollback viewport; while
// a tmux client is attached the app additionally forwards wheel sequences so
// tmux scrolls its own history (see the app's motion handler).
func (t *EmbeddedTerminal) MouseDrag(x, y int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.selecting {
		return
	}
	h := t.emu.Height()
	// Dragging above the viewport: scroll the viewport back into the
	// scrollback until the phantom row comes into view (or history runs
	// out, in which case the selection simply pins to the top row).
	// Disabled while a full-screen app owns the alternate screen: there is
	// no history to scroll into, and moving the viewport would distort the
	// running application's UI.
	altScreen := t.emu.IsAltScreen()
	for y < 0 && !altScreen && t.scrollUp < t.emu.ScrollbackLen() {
		t.scrollUp++
		y++
	}
	// Dragging below the viewport: scroll back toward live output; the
	// phantom row lands on the bottom row.
	for y >= h && t.scrollUp > 0 {
		t.scrollUp--
		y = h - 1
	}
	x, y = clampCell(t.emu.Width(), h, x, y)
	t.selX1 = x
	t.selDY1 = t.distFromBottomLocked(y)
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

// SelectedText returns the text inside the selection — one line per buffer
// row with trailing blanks trimmed — or "" when nothing can be selected.
// Rows follow stream semantics (see selectionRowsLocked): multi-line marks
// include every line between the anchor and the end point, in full. The
// selection spans the merged (scrollback + live screen) history, so it
// reaches back into the scrollback while the viewport is scrolled up.
// Text is extracted from a consistent snapshot of the emulator, so it matches
// exactly what View paints (including the highlight).
func (t *EmbeddedTerminal) SelectedText() string {
	base := t.emu
	w, h := base.Width(), base.Height()
	if w < 1 || h < 1 {
		return ""
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasSelection {
		return ""
	}
	rows := t.selectionRowsLocked(w)
	if len(rows) == 0 {
		return ""
	}
	sbLen := base.ScrollbackLen()

	// Screen snapshot for the live-screen part of the selection; scrollback
	// lines are read cell-by-cell through the emulator's safe API.
	buf := uv.NewScreenBuffer(w, h)
	base.Draw(&buf, base.Bounds())

	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		var sb strings.Builder
		if r.abs < sbLen {
			for x := r.x0; x <= r.x1; x++ {
				if cell := base.ScrollbackCellAt(x, r.abs); cell != nil {
					sb.WriteString(cell.Content)
				} else {
					sb.WriteByte(' ')
				}
			}
		} else {
			row := r.abs - sbLen
			for x := r.x0; x <= r.x1; x++ {
				if cell := buf.CellAt(x, row); cell != nil {
					sb.WriteString(cell.Content)
				}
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
// the marked region is visible while dragging, following the same stream
// geometry as SelectedText (selectionRowsLocked). The selection spans the
// merged (scrollback + screen) history; only the part intersecting the
// current viewport is painted.
func (t *EmbeddedTerminal) highlightSelection(buf uv.ScreenBuffer) {
	base := t.emu
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasSelection {
		return
	}

	w, h := buf.Width(), buf.Height()
	if w < 1 || h < 1 {
		return
	}
	sbLen := base.ScrollbackLen()
	top := max(sbLen-t.scrollUp, 0)

	for _, r := range t.selectionRowsLocked(w) {
		vrow := r.abs - top
		if vrow < 0 || vrow >= h {
			continue
		}
		for x := r.x0; x <= r.x1; x++ {
			var cell *uv.Cell
			if r.abs < sbLen {
				// ScrollbackCellAt already returns a private clone.
				cell = base.ScrollbackCellAt(x, r.abs)
			} else if c := buf.CellAt(x, vrow); c != nil {
				cell = c.Clone()
			}
			if cell == nil {
				cell = &uv.Cell{}
			}
			cell.Style.Attrs |= uv.AttrReverse
			buf.SetCell(x, vrow, cell)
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

	// Scrollback viewport: when scrolled back, overwrite the top rows with
	// history lines from the emulator's scrollback ring; the live screen
	// keeps rendering the remaining bottom rows. The live cursor is not
	// drawn while detached from the live screen.
	t.mu.Lock()
	up := t.scrollUp
	t.mu.Unlock()
	sbLen := base.ScrollbackLen()
	// A full-screen app on the alternate screen owns the whole grid: never
	// overlay main-screen history on it, and drop any scroll offset left
	// over from before the app started so returning to the shell resumes
	// cleanly.
	if base.IsAltScreen() {
		if up > 0 {
			t.mu.Lock()
			t.scrollUp = 0
			t.mu.Unlock()
		}
		up = 0
	}
	scrolled := up > 0 && sbLen > 0
	if scrolled {
		top := max(sbLen-up, 0)
		for row := 0; row < h && top+row < sbLen; row++ {
			abs := top + row
			blank := &uv.Cell{}
			for x := 0; x < w; x++ {
				cell := base.ScrollbackCellAt(x, abs) // returns a clone
				if cell == nil {
					cell = blank
				}
				buf.SetCell(x, row, cell)
			}
		}
	}

	// Mouse selection highlight (reverse video over the marked rectangle).
	t.highlightSelection(buf)

	if !scrolled && !base.CursorHidden() {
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

// WheelScrollLines is how many lines one wheel notch (or one trackpad scroll
// event) moves the embedded-terminal scrollback viewport. Terminals commonly
// use three lines per notch; trackpads emit many small events, which then
// scrolls smoothly line by line.
const WheelScrollLines = 3

// AltScreenWheelSeq returns the cursor key sequence used for alternate-screen
// scrolling (the xterm alternate-scroll mode). When an alternate-screen app
// (vim, nano, htop, less, ...) runs on the terminal, wheel/touchpad scroll
// notches are translated into up or down cursor key presses so the application
// scrolls its view.
func AltScreenWheelSeq(up bool, lines int) []byte {
	if lines <= 0 {
		return nil
	}
	seq := "\x1b[B" // cursor down
	if up {
		seq = "\x1b[A" // cursor up
	}
	return bytes.Repeat([]byte(seq), lines)
}

// SGRWheelSeq returns an SGR (1006) mouse wheel sequence — button 64 is
// wheel-up, 65 wheel-down — with 1-based cell coordinates. tmux parses these
// natively when its "mouse" option is on and scrolls pane history through
// its own copy-mode, entering and leaving it automatically at the edges.
func SGRWheelSeq(up bool, x, y int) []byte {
	btn := 65
	if up {
		btn = 64
	}
	return []byte(fmt.Sprintf("\x1b[<%d;%d;%dM", btn, max(x, 0)+1, max(y, 0)+1))
}

// SGRMousePress, SGRMouseDrag and SGRMouseRelease return SGR (1006) mouse
// sequences for the left button at 0-based cell coordinates. tmux parses
// them natively with its "mouse" option on and drives its own selection
// across pane history — auto-scrolling while a drag reaches the pane edges —
// copying the result via OSC 52 on release (see Osc52Watcher).
func SGRMousePress(x, y int) []byte   { return sgrMouseSeq(0, 'M', x, y) }
func SGRMouseDrag(x, y int) []byte    { return sgrMouseSeq(32, 'M', x, y) }
func SGRMouseRelease(x, y int) []byte { return sgrMouseSeq(0, 'm', x, y) }

func sgrMouseSeq(button int, final byte, x, y int) []byte {
	return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", button, max(x, 0)+1, max(y, 0)+1, final))
}
