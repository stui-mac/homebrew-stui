package forwardview

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"stui/internal/sshconfig"
)

// TestListBackgroundReachesTableEnd guards against the lipgloss nested-reset
// bug: separately styled segments emit reset codes that strip the box surface
// background, leaving terminal-black gaps in the table. Every cell must carry
// its own background so the surface color runs to the end of the table.
func TestListBackgroundReachesTableEnd(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	host := sshconfig.HostEntry{Alias: "testhost", Forwards: []sshconfig.ForwardRule{rule}}
	m := New(host, true, nil, 100, 24)

	const surfaceBG = "48;2;30;30;46" // theme.ColorSurface #1E1E2E

	found := false
	for _, line := range strings.Split(m.View(), "\n") {
		plain := stripANSI(line)
		if !strings.Contains(plain, ":8080") {
			continue
		}
		found = true
		idx := strings.LastIndex(plain, "no")
		if idx < 0 {
			t.Fatalf("ON LOGIN value not found in row: %q", plain)
		}
		// Everything after the ON LOGIN value must still carry the surface
		// background (the padded remainder of the cell) — the old nested
		// styling left only terminal-black spaces here.
		if tail := strings.Trim(tailChars(plain[idx+2:]), " │"); tail != "" {
			t.Fatalf("row content unexpectedly extends past ON LOGIN: %q", plain)
		}
		after := line[strings.Index(line, "no")+2:]
		if !strings.Contains(after, surfaceBG) {
			t.Fatalf("surface background missing after ON LOGIN value:\nraw: %q", line)
		}
	}
	if !found {
		t.Fatal("rule row not found in view")
	}
}

// tailChars strips the box-drawing border from the tail check.
func tailChars(s string) string { return s }

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
