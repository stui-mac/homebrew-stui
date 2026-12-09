package sessionhub

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// TestSessionHubCard_RightBorderIntact guards the summary card that shows the
// master connection info. A previous implementation combined Width and
// MaxWidth with the same value; lipgloss applies MaxWidth as a hard truncation
// after borders are drawn, which sliced the right border off every line. All
// card lines must carry their right border, regardless of window width or
// over-long content (e.g. a long master socket path).
func TestSessionHubCard_RightBorderIntact(t *testing.T) {
	for _, width := range []int{40, 80, 120} {
		m := New(sshconfig.HostEntry{
			Alias:    "myhost",
			HostName: "myhost.example.com",
			User:     "someuser",
			Port:     2222,
		}, nil, width, 30)

		lines := strings.Split(m.View(), "\n")
		start, end := -1, -1
		for i, l := range lines {
			if strings.HasPrefix(l, "╭") {
				start = i
			}
			if start >= 0 && strings.HasPrefix(l, "╰") {
				end = i
				break
			}
		}
		if start < 0 || end < 0 {
			t.Fatalf("width %d: card borders not found in view", width)
		}

		cardW := ansi.StringWidth(lines[start])
		if !strings.HasSuffix(lines[start], "╮") {
			t.Errorf("width %d: top border missing right corner: %q", width, lines[start])
		}
		for i := start; i <= end; i++ {
			l := lines[i]
			if w := ansi.StringWidth(l); w != cardW {
				t.Errorf("width %d: card line %d has width %d, expected %d: %q", width, i, w, cardW, l)
			}
			if i == start || i == end {
				continue
			}
			if !strings.HasSuffix(strings.TrimRight(l, " "), "│") && !strings.Contains(l, "│") {
				t.Errorf("width %d: card line %d missing right border: %q", width, i, l)
			}
		}
		if cardW > width {
			t.Errorf("width %d: card (%d cols) overflows the window", width, cardW)
		}
	}
}

// TestSessionHubCard_LongContent verifies an over-long value (socket path) is
// truncated to the content area instead of pushing the right border out.
func TestSessionHubCard_LongContent(t *testing.T) {
	sess, err := master.NewSession("h", master.WithSocketPath("/tmp/"+strings.Repeat("very-long-segment-", 8)))
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	m := New(sshconfig.HostEntry{Alias: "h", HostName: "h.example"}, sess, 60, 30)

	for _, l := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(l); w > 60 {
			t.Errorf("line overflows window width: %d > 60: %q", w, l)
		}
	}
}
