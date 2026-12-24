package helpfooter

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestHelpFooter_StatesAndRendering(t *testing.T) {
	m := New(100)

	// HostList state
	m.SetState(ScreenHostList)
	v := m.View()
	if !strings.Contains(v, "connect") || !strings.Contains(v, "filter") {
		t.Errorf("expected hostlist shortcuts in view, got %q", v)
	}

	// KeyList state
	m.SetState(ScreenKeyList)
	v = m.View()
	if !strings.Contains(v, "gen key") || !strings.Contains(v, "import yubikey") {
		t.Errorf("expected keylist shortcuts in view, got %q", v)
	}

	// Connecting state
	m.SetState(ScreenConnecting)
	v = m.View()
	if !strings.Contains(v, "interrupt") {
		t.Errorf("expected interrupt shortcut in connecting view, got %q", v)
	}

	// SessionHub state
	m.SetState(ScreenSessionHub)
	v = m.View()
	if !strings.Contains(v, "shell") || !strings.Contains(v, "sftp") || !strings.Contains(v, "disconnect") {
		t.Errorf("expected sessionhub shortcuts in view, got %q", v)
	}
	// The hub is the master-connection info tab (tab 3): its footer must
	// advertise q as the way back to the host list.
	if !strings.Contains(v, "q") || !strings.Contains(v, "back to host list") {
		t.Errorf("expected 'q' back-to-host-list shortcut in sessionhub view, got %q", v)
	}

	// SFTP state
	m.SetState(ScreenSFTP)
	v = m.View()
	if !strings.Contains(v, "upload") || !strings.Contains(v, "download") {
		t.Errorf("expected sftp shortcuts in view, got %q", v)
	}

	// Toggle expanded help
	m.ToggleShowAll()
	if !m.showAll {
		t.Fatal("expected showAll to be true")
	}

	// Window resize
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if m.width != 120 {
		t.Errorf("expected width 120, got %d", m.width)
	}
}

func TestHelpFooter_DynamicHeightAndWrapping(t *testing.T) {
	// 1. Standard 80-column terminal
	m := New(80)

	// ScreenHostList
	m.SetState(ScreenHostList)
	h := m.Height()
	v := m.View()
	if h < 2 || h > 4 {
		t.Errorf("expected height between 2 and 4 on 80-col for ScreenHostList, got %d", h)
	}
	// Verify all commands are present in the output
	for _, cmd := range []string{"connect", "switch tab", "add host", "edit", "identity", "delete", "filter", "reload", "toggle help", "quit"} {
		if !strings.Contains(v, cmd) {
			t.Errorf("expected command %q in ScreenHostList 80-col view, view is:\n%s", cmd, v)
		}
	}

	// ScreenKeyList
	m.SetState(ScreenKeyList)
	h = m.Height()
	v = m.View()
	if h < 2 || h > 4 {
		t.Errorf("expected height between 2 and 4 on 80-col for ScreenKeyList, got %d", h)
	}
	for _, cmd := range []string{"switch tab", "gen key", "copy pubkey", "import yubikey", "view key", "load agent", "delete key", "filter", "reload", "toggle help", "quit"} {
		if !strings.Contains(v, cmd) {
			t.Errorf("expected command %q in ScreenKeyList 80-col view, view is:\n%s", cmd, v)
		}
	}

	// 2. Wide terminal (200 cols) -> should fit in 1 line
	mWide := New(200)
	mWide.SetState(ScreenHostList)
	if mWide.Height() != 1 {
		t.Errorf("expected height 1 on 200-col for ScreenHostList, got %d", mWide.Height())
	}

	// 3. Narrow terminal (40 cols) -> should not exceed max 4 lines
	mNarrow := New(40)
	mNarrow.SetState(ScreenKeyList)
	if mNarrow.Height() > 4 {
		t.Errorf("expected height at most 4 on narrow terminal, got %d", mNarrow.Height())
	}
}
