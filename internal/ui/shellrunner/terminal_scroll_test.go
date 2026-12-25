package shellrunner

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestScrollbackViewport(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	const cols, rows = 40, 5
	term := NewAttachedTerminal(ptmx, "testhost", cols, rows)
	t.Cleanup(term.Close)

	// Generate more output than fits on screen so lines scroll into history.
	go func() {
		for i := 0; i < 50; i++ {
			fmt.Fprintf(pts, "line-%02d\r\n", i)
		}
	}()

	// Wait for the scrollback to fill and stabilize.
	deadline := time.Now().Add(3 * time.Second)
	prev := -1
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if n := term.emu.ScrollbackLen(); n == prev && n > 0 {
			break
		} else {
			prev = n
		}
	}
	if n := term.emu.ScrollbackLen(); n < 40 {
		t.Fatalf("expected scrollback to fill up, got %d lines", n)
	}

	// Pinned to the bottom by default: the view shows the newest output.
	if term.ScrolledUp() {
		t.Fatal("terminal should start pinned to live output")
	}
	if v := term.View(); !strings.Contains(v, "line-49") {
		t.Fatal("live view should show the newest line")
	}

	// Scrolling up reveals history and hides the live tail.
	term.ScrollUp(10)
	if !term.ScrolledUp() {
		t.Fatal("ScrolledUp should be true after ScrollUp")
	}
	v := term.View()
	if !strings.Contains(v, "line-") {
		t.Fatal("scrolled view should show history lines")
	}
	if strings.Contains(v, "line-49") {
		t.Fatal("scrolled view should not show the live tail")
	}

	// Selecting the first visible row yields the history text under it.
	term.MousePress(0, 0)
	term.MouseDrag(cols-1, 0)
	text := term.SelectedText()
	if text == "" || !strings.HasPrefix(text, "line-") {
		t.Fatalf("selection in scrolled view should contain history text, got %q", text)
	}

	// Scrolling down past the bottom re-pins to live output.
	term.ScrollDown(1000)
	if term.ScrolledUp() {
		t.Fatal("ScrollDown should clamp at the bottom")
	}

	// Typing pins the viewport back to live output.
	term.ScrollUp(5)
	term.WriteInput([]byte("x"))
	if term.ScrolledUp() {
		t.Fatal("WriteInput should re-pin the viewport to live output")
	}
}

func TestDragAutoScrollExtendsSelection(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	const cols, rows = 40, 5
	term := NewAttachedTerminal(ptmx, "testhost", cols, rows)
	t.Cleanup(term.Close)

	dots := strings.Repeat(".", 30)
	go func() {
		for i := 0; i < 30; i++ {
			fmt.Fprintf(pts, "row-%02d %s\r\n", i, dots)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	prev := -1
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if n := term.emu.ScrollbackLen(); n == prev && n > 0 {
			break
		} else {
			prev = n
		}
	}
	if term.emu.ScrollbackLen() < 20 {
		t.Fatalf("scrollback not filled: %d", term.emu.ScrollbackLen())
	}

	// Anchor on the newest content row (the trailing newline leaves a blank
	// row at the bottom of the screen), then drag past the top edge: each
	// out-of-range motion event auto-scrolls one line and extends the mark
	// to the new top row, so the selection grows taller than the window.
	// The drag column (30) sits inside the dot padding, so full lines are
	// visible in the selection.
	term.MousePress(30, rows-2)
	term.MouseDrag(30, -1)
	term.MouseDrag(30, -1)
	if !term.ScrolledUp() || term.ScrollOffset() != 2 {
		t.Fatalf("expected viewport scrolled up by 2, got %d", term.ScrollOffset())
	}
	lines := strings.Split(term.SelectedText(), "\n")
	if len(lines) != rows+1 {
		t.Fatalf("expected a %d-line selection, got %d: %q", rows+1, len(lines), strings.Join(lines, "|"))
	}
	// Top row: stream semantics mark it from the drag column (30) to
	// end-of-line; the line's dot padding ends at col 36, so 7 dots remain.
	if lines[0] != strings.Repeat(".", 7) {
		t.Fatalf("expected the selection to reach into history, got %q", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], "row-29") {
		t.Fatalf("expected the selection to end at the newest line, got %q", lines[len(lines)-1])
	}

	// Dragging back below the bottom edge scrolls toward live output and
	// shrinks the selection from the top again.
	term.MouseDrag(30, rows)
	if term.ScrollOffset() != 1 {
		t.Fatalf("expected viewport scrolled up by 1 after dragging below, got %d", term.ScrollOffset())
	}
	term.MouseRelease()

	// Releasing drops the mark even after an out-of-range drag.
	if term.SelectedText() != "" {
		t.Fatal("expected empty selection after release")
	}
}

func TestAltScreenDisablesScrolling(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	const cols, rows = 40, 5
	term := NewAttachedTerminal(ptmx, "testhost", cols, rows)
	t.Cleanup(term.Close)

	// Shell history fills the scrollback first.
	go func() {
		for i := 0; i < 30; i++ {
			fmt.Fprintf(pts, "row-%02d\r\n", i)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	prev := -1
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if n := term.emu.ScrollbackLen(); n == prev && n > 0 {
			break
		} else {
			prev = n
		}
	}
	if term.emu.ScrollbackLen() < 20 {
		t.Fatalf("scrollback not filled: %d", term.emu.ScrollbackLen())
	}

	// Scroll back into the history, as on a normal shell.
	term.ScrollUp(3)
	if !term.ScrolledUp() {
		t.Fatal("expected to be scrolled up before entering the alternate screen")
	}

	// A full-screen app (vim, nano, ...) switches to the alternate screen.
	if _, err := pts.WriteString("\x1b[?1049h"); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	for !term.AltScreenActive() {
		time.Sleep(10 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the alternate screen")
		}
	}

	// Rendering must not overlay main-screen history on the app's grid, and
	// any scroll offset from before the app started is dropped.
	view := term.View()
	if strings.Contains(view, "row-") {
		t.Fatalf("alternate-screen view must not show scrollback history:\n%s", view)
	}
	if term.ScrolledUp() {
		t.Fatalf("scroll offset should reset on the alternate screen, got %d", term.ScrollOffset())
	}

	// Scrolling is disabled while the app runs: the viewport stays pinned
	// to live output no matter how far the user scrolls back.
	term.ScrollUp(10)
	if term.ScrolledUp() || term.ScrollOffset() != 0 {
		t.Fatalf("ScrollUp must be a no-op on the alternate screen, got offset %d", term.ScrollOffset())
	}
	term.MousePress(0, rows-1)
	term.MouseDrag(0, -1) // drag past the top edge: no auto-scroll either
	if term.ScrollOffset() != 0 {
		t.Fatalf("drag auto-scroll must be disabled on the alternate screen, got offset %d", term.ScrollOffset())
	}
	term.MouseRelease()

	// Leaving the app restores normal scrollback scrolling.
	if _, err := pts.WriteString("\x1b[?1049l"); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	for term.AltScreenActive() {
		time.Sleep(10 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatal("timed out leaving the alternate screen")
		}
	}
	term.ScrollUp(3)
	if term.ScrollOffset() != 3 {
		t.Fatalf("expected scrolling to work again after leaving the alternate screen, got %d", term.ScrollOffset())
	}
}

func TestSelectionStreamSemantics(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	const cols, rows = 40, 5
	term := NewAttachedTerminal(ptmx, "testhost", cols, rows)
	t.Cleanup(term.Close)

	dots := strings.Repeat(".", 30)
	go func() {
		for i := 0; i < 30; i++ {
			fmt.Fprintf(pts, "row-%02d %s\r\n", i, dots)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	prev := -1
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if n := term.emu.ScrollbackLen(); n == prev && n > 0 {
			break
		} else {
			prev = n
		}
	}
	if term.emu.ScrollbackLen() < 20 {
		t.Fatalf("scrollback not filled: %d", term.emu.ScrollbackLen())
	}

	// Pinned to the bottom the view shows the tail of the output. Mark from
	// (col 4, row 0) to (col 9, row 2): stream semantics mean the anchor row
	// runs to end-of-line, the middle row is selected in full, and the end
	// row runs from start-of-line to col 9. Expected rows are derived from
	// the live view so the test does not depend on the exact scroll layout.
	visible := strings.Split(strings.TrimRight(term.View(), " \n"), "\n")
	if len(visible) < 3 {
		t.Fatalf("expected at least 3 visible rows, got %q", visible)
	}
	v0 := strings.TrimRight(visible[0], " \t")
	v1 := strings.TrimRight(visible[1], " \t")
	v2 := strings.TrimRight(visible[2], " \t")
	want := []string{
		strings.TrimPrefix(v0[:6], "row-") + " " + dots, // anchor row: col 4 ("NN") to end of line
		v1,      // middle row: the whole line
		v2[:10], // end row: start of line through col 9
	}

	// Dragging downward (anchor above the end point) ...
	term.MousePress(4, 0)
	term.MouseDrag(9, 2)
	got := strings.Split(term.SelectedText(), "\n")
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("downward stream selection mismatch:\n got: %q\nwant: %q", got, want)
	}

	// ... and dragging upward (anchor below the end point) must select the
	// very same stream.
	term.MousePress(9, 2)
	term.MouseDrag(4, 0)
	got = strings.Split(term.SelectedText(), "\n")
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("upward stream selection mismatch:\n got: %q\nwant: %q", got, want)
	}

	// A single-row drag stays a plain column span.
	term.MousePress(4, 0)
	term.MouseDrag(9, 0)
	if got, want := term.SelectedText(), v0[4:10]; got != want {
		t.Fatalf("single-row selection mismatch: got %q, want %q", got, want)
	}
}

func TestSelectionSpansScrollback(t *testing.T) {
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = pts.Close() })
	const cols, rows = 40, 5
	term := NewAttachedTerminal(ptmx, "testhost", cols, rows)
	t.Cleanup(term.Close)

	go func() {
		for i := 0; i < 30; i++ {
			fmt.Fprintf(pts, "hist-%02d\r\n", i)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	prev := -1
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if n := term.emu.ScrollbackLen(); n == prev && n > 0 {
			break
		} else {
			prev = n
		}
	}
	if term.emu.ScrollbackLen() < 20 {
		t.Fatalf("scrollback not filled: %d", term.emu.ScrollbackLen())
	}

	// Scroll to the very top and select across the first three visible rows:
	// all of them must come from the scrollback, i.e. the selection exceeds
	// the live terminal view.
	term.ScrollTop()
	term.MousePress(0, 0)
	term.MouseDrag(cols-1, 2)
	text := term.SelectedText()
	lines := strings.Split(text, "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 selected lines, got %d: %q", len(lines), text)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "hist-") {
			t.Fatalf("expected history lines in selection, got %q", l)
		}
	}
}

func TestAltScreenWheelSeq(t *testing.T) {
	if got := AltScreenWheelSeq(true, 3); string(got) != "\x1b[A\x1b[A\x1b[A" {
		t.Fatalf("unexpected wheel-up sequence: %q", got)
	}
	if got := AltScreenWheelSeq(false, 3); string(got) != "\x1b[B\x1b[B\x1b[B" {
		t.Fatalf("unexpected wheel-down sequence: %q", got)
	}
	if got := AltScreenWheelSeq(true, 0); got != nil {
		t.Fatalf("expected nil for 0 lines, got %q", got)
	}
	if got := AltScreenWheelSeq(false, -1); got != nil {
		t.Fatalf("expected nil for negative lines, got %q", got)
	}
}
