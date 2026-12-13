package helpfooter

import (
	"strings"
	"testing"
)

// hasBackground reports whether an SGR sequence sets a background color
// (SGR 40-47 or 48 in any form, including 48;2;r;g;b truecolor).
func hasBackground(seq string) bool {
	if !strings.HasPrefix(seq, "\x1b[") {
		return false
	}
	for _, p := range strings.Split(strings.TrimSuffix(seq[2:], "m"), ";") {
		switch {
		case strings.HasPrefix(p, "48"): // 48 or 48;2;r;g;b
			return true
		case len(p) == 2 && p[0] == '4' && p[1] >= '0' && p[1] <= '7': // 40-47
			return true
		}
	}
	return false
}

// assertNoBackground fails if the rendered footer paints any background
// color: the footer should inherit the terminal's default background
// everywhere. This guards against regressions where an outer or nested
// lipgloss Background painted patches of color inconsistently.
func assertNoBackground(t *testing.T, v string) {
	t.Helper()
	if !strings.Contains(v, "\x1b[") {
		t.Skip("no color output in this environment")
	}
	for i := 0; i < len(v); {
		if v[i] != 0x1b {
			i++
			continue
		}
		end := strings.IndexByte(v[i:], 'm')
		if end < 0 {
			break
		}
		if seq := v[i : i+end+1]; hasBackground(seq) {
			t.Errorf("footer paints a background (%q); expected none:\n%s", seq, v)
			return
		}
		i += end + 1
	}
}

func TestHelpFooter_NoBackgroundPainted(t *testing.T) {
	short := New(80)
	short.SetState(ScreenHostList)
	assertNoBackground(t, short.View())

	full := New(80)
	full.ToggleShowAll()
	assertNoBackground(t, full.View())

	shell := New(80)
	shell.SetState(ScreenShell)
	assertNoBackground(t, shell.View())
}
