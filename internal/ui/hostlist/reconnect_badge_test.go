package hostlist

import (
	"strings"
	"testing"

	"stui/internal/sshconfig"
)

// The reconnecting badge renders in the amber family with live attempt
// progress ("⟳ reconnecting (2/10)") while the supervisor is running.
func TestReconnectingBadgeWithProgress(t *testing.T) {
	m := New([]sshconfig.HostEntry{{Alias: "web-1", HostName: "10.0.0.1"}}, "", 100, 30)

	m.SetReconnectInfo("web-1", 2, 10)

	if s := m.Hosts()[0].ConnectionState; s != sshconfig.StateReconnecting {
		t.Fatalf("state = %v, want StateReconnecting", s)
	}
	view := m.View()
	if !strings.Contains(view, "Reconnecting") {
		t.Errorf("view missing Reconnecting badge:\n%s", view)
	}
	if !strings.Contains(view, "(2/10)") {
		t.Errorf("view missing attempt progress (2/10):\n%s", view)
	}

	// A later connection state clears the progress suffix.
	m.SetHostState("web-1", sshconfig.StateConnected)
	view = m.View()
	if strings.Contains(view, "(2/10)") {
		t.Errorf("progress suffix should clear after reconnect finishes:\n%s", view)
	}
}

// Other states must not pick up stale reconnect progress.
func TestReconnectInfoNotAppliedToOtherStates(t *testing.T) {
	m := New([]sshconfig.HostEntry{{Alias: "web-1"}}, "", 100, 30)
	m.SetReconnectInfo("web-1", 3, 10)
	m.SetHostState("web-1", sshconfig.StateLost)

	m.SetHosts(m.Hosts()) // force item rebuild
	view := m.View()
	if strings.Contains(view, "(3/10)") {
		t.Errorf("stale reconnect progress leaked into non-reconnecting state:\n%s", view)
	}
}
