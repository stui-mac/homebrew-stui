package shell

import (
	"reflect"
	"strings"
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

// TestTmuxUxWheelRouting guards the root-table wheel bindings: the
// alternate-screen and mouse-mode checks must be quoted format strings (the
// remote shell would otherwise eat '#' as a comment) and the
// passthrough/cursor-key/copy-mode commands must survive as single tmux arguments.
func TestTmuxUxWheelRouting(t *testing.T) {
	args := TmuxUxSetupArgs()
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"'#{alternate_on}'",
		"#{mouse_any_flag}",
		"send-keys -M",
		"'select-pane -t =; copy-mode -e; send-keys -M'",
		"send-keys -t = -N 3 Up",
		"send-keys -t = -N 3 Down",
		"WheelUpPane",
		"WheelDownPane",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("TmuxUxSetupArgs missing %s in: %s", want, joined)
		}
	}
	// The unquoted '#' must never reach the remote shell.
	if strings.Contains(joined, " #{alternate_on}") || strings.Contains(joined, " #{mouse_any_flag}") {
		t.Errorf("format expansion is not quoted: %s", joined)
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
