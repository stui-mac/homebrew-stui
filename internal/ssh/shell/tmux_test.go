package shell

import (
	"reflect"
	"testing"
)

func TestTmuxAttachArgs(t *testing.T) {
	defaultArgs := TmuxAttachArgs("")
	want := []string{"tmux", "new-session", "-A", "-s", "'" + TmuxSessionName + "'"}
	if !reflect.DeepEqual(defaultArgs, want) {
		t.Errorf("expected default attach args %v, got %v", want, defaultArgs)
	}

	named := TmuxAttachArgs("work")
	wantNamed := []string{"tmux", "new-session", "-A", "-s", "'work'"}
	if !reflect.DeepEqual(named, wantNamed) {
		t.Errorf("expected named attach args %v, got %v", wantNamed, named)
	}
}

func TestTmuxControlArgs(t *testing.T) {
	cases := []struct {
		name string
		got  []string
		want []string
	}{
		{"list", TmuxListSessionsArgs(), []string{"tmux", "list-sessions", "-F", "'#{session_name}'"}},
		{"switch", TmuxSwitchClientArgs("work"), []string{"tmux", "switch-client", "-t", "'work'"}},
		{"new detached", TmuxNewDetachedSessionArgs("work"), []string{"tmux", "new-session", "-d", "-s", "'work'"}},
		{"kill", TmuxKillSessionArgs("work"), []string{"tmux", "kill-session", "-t", "'work'"}},
		{"rename", TmuxRenameSessionArgs("old", "new"), []string{"tmux", "rename-session", "-t", "'old'", "'new'"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Errorf("expected %v, got %v", tc.want, tc.got)
			}
		})
	}
}

// TestQuoteRemoteArg guards the remote-shell quoting: ssh joins command args
// with spaces and the remote shell re-parses them, so '#' (comment) and
// spaces must be protected.
func TestQuoteRemoteArg(t *testing.T) {
	if got := quoteRemoteArg("#{session_name}"); got != "'#{session_name}'" {
		t.Errorf("unexpected quoting: %q", got)
	}
	if got := quoteRemoteArg("my session"); got != "'my session'" {
		t.Errorf("unexpected quoting: %q", got)
	}
	if got := quoteRemoteArg("it's"); got != `'it'\''s'` {
		t.Errorf("unexpected quoting of embedded quote: %q", got)
	}
}

func TestCheckTmuxAvailable_NoSocket(t *testing.T) {
	// Without a live master socket the probe must fail quickly and report
	// false rather than hanging or panicking.
	cfg := Config{
		SocketPath: "/nonexistent/stui-test.sock",
		Host:       "no-such-host",
	}
	if CheckTmuxAvailable(cfg) {
		t.Error("expected CheckTmuxAvailable to return false without a master socket")
	}
}
