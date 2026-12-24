package sessionhub

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"stui/internal/sshconfig"
)

// locateButton finds the rendered cell of a button label inside the dashboard
// view: the 0-based view line and the display column where the label text
// starts (box-drawing characters are multi-byte, so the byte index is not the
// terminal column).
func locateButton(t *testing.T, view, label string) (line, col int) {
	t.Helper()
	for i, l := range strings.Split(view, "\n") {
		if c := strings.Index(l, label); c >= 0 {
			return i, ansi.StringWidth(l[:c])
		}
	}
	t.Fatalf("label %q not found in rendered view", label)
	return 0, 0
}

func TestActionAtPoint_MatchesRenderedButtons(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server", HostName: "10.0.0.5", User: "ubuntu", Port: 22}

	for _, width := range []int{120, 80, 40} {
		m := New(host, nil, width, 30)
		m.SetTmuxSupported(true)
		view := m.View()

		for _, d := range m.actionButtonDefs() {
			line, col := locateButton(t, view, d.label)
			// Aim at the middle of the label, one line into the button box.
			btn, ok := m.ActionAtPoint(col+2, line)
			if !ok {
				t.Errorf("width %d: click on %q missed", width, d.label)
				continue
			}
			if btn != d.btn {
				t.Errorf("width %d: click on %q hit button %d, want %d", width, d.label, btn, d.btn)
			}
		}
	}
}

func TestActionAtPoint_MissesCardAndEmptySpace(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server", HostName: "10.0.0.5", User: "ubuntu", Port: 22}
	m := New(host, nil, 120, 30)

	// The button block starts one line above the first button's label.
	labelLine, _ := locateButton(t, m.View(), "[S] Shell")
	origin := labelLine - 1

	// Inside the summary card and on the section header.
	for _, y := range []int{0, 3, 7, origin - 1} {
		if _, ok := m.ActionAtPoint(5, y); ok {
			t.Errorf("ActionAtPoint(5, %d): expected miss on card/header", y)
		}
	}

	// Past the right edge of the button row.
	defs := m.actionButtonDefs()
	rowEnd := 0
	for _, d := range defs {
		rowEnd += lipgloss.Width(m.renderButton(d.btn, d.label, d.color))
	}
	if _, ok := m.ActionAtPoint(rowEnd+20, origin+1); ok {
		t.Errorf("ActionAtPoint past last button: expected miss")
	}

	// Below the button block (single wide row at this width).
	if _, ok := m.ActionAtPoint(5, origin+buttonHeight+5); ok {
		t.Errorf("ActionAtPoint below buttons: expected miss")
	}
}

func TestClickActionAt_TriggersOperations(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server", HostName: "10.0.0.5", User: "ubuntu", Port: 22}
	m := New(host, nil, 120, 30)
	m.SetTmuxSupported(true)
	view := m.View()

	type want struct {
		btn  ActionButton
		kind string
	}
	wants := []want{
		{ButtonShell, "OpenShellMsg"},
		{ButtonSFTP, "LaunchSFTPMsg"},
		{ButtonTmux, "OpenTmuxMsg"},
		{ButtonForwards, "OpenForwardsMsg"},
		{ButtonDisconnect, "DisconnectMsg"},
		{ButtonBack, "BackToHostListMsg"},
	}

	labels := map[ActionButton]string{
		ButtonShell:      "[S] Shell",
		ButtonSFTP:       "[F] SFTP",
		ButtonTmux:       "[T] Tmux",
		ButtonForwards:   "[P] Forwards",
		ButtonDisconnect: "[D] Disconnect",
		ButtonBack:       "[B] Hosts",
	}

	for _, w := range wants {
		line, col := locateButton(t, view, labels[w.btn])
		cmd, ok := m.ClickActionAt(col+2, line)
		if !ok {
			t.Errorf("%s: ClickActionAt missed", w.kind)
			continue
		}
		if cmd == nil {
			t.Errorf("%s: expected non-nil command", w.kind)
			continue
		}
		if m.ActiveButton != w.btn {
			t.Errorf("%s: ActiveButton not updated", w.kind)
		}
		msg := cmd()
		switch w.kind {
		case "OpenShellMsg":
			if got, ok := msg.(OpenShellMsg); !ok || got.Host != host.Alias {
				t.Errorf("expected OpenShellMsg for %q, got %#v", host.Alias, msg)
			}
		case "LaunchSFTPMsg":
			if _, ok := msg.(LaunchSFTPMsg); !ok {
				t.Errorf("expected LaunchSFTPMsg, got %#v", msg)
			}
		case "OpenTmuxMsg":
			if _, ok := msg.(OpenTmuxMsg); !ok {
				t.Errorf("expected OpenTmuxMsg, got %#v", msg)
			}
		case "OpenForwardsMsg":
			if got, ok := msg.(OpenForwardsMsg); !ok || got.Host != host.Alias {
				t.Errorf("expected OpenForwardsMsg for %q, got %#v", host.Alias, msg)
			}
		case "DisconnectMsg":
			if got, ok := msg.(DisconnectMsg); !ok || got.Host != host.Alias {
				t.Errorf("expected DisconnectMsg for %q, got %#v", host.Alias, msg)
			}
		case "BackToHostListMsg":
			if _, ok := msg.(BackToHostListMsg); !ok {
				t.Errorf("expected BackToHostListMsg, got %#v", msg)
			}
		}
	}
}

func TestActionAtPoint_TmuxButtonGated(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "app-server", HostName: "10.0.0.5", User: "ubuntu", Port: 22}
	m := New(host, nil, 120, 30)

	for _, d := range m.actionButtonDefs() {
		if d.btn == ButtonTmux {
			t.Fatalf("tmux button present without tmux support")
		}
	}
	if strings.Contains(m.View(), "[T] Tmux") {
		t.Errorf("tmux button rendered without tmux support")
	}

	// The remaining buttons still hit-test with the tmux slot removed.
	view := m.View()
	line, col := locateButton(t, view, "[D] Disconnect")
	if btn, ok := m.ActionAtPoint(col+2, line); !ok || btn != ButtonDisconnect {
		t.Errorf("click on Disconnect without tmux: ok=%v btn=%d", ok, btn)
	}
}
