package shell

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

// TmuxSessionName is the default name of the tmux session stui attaches to
// (or creates) on remote hosts.
const TmuxSessionName = "stui"

// tmuxDetectTimeout bounds the remote `command -v tmux` probe so a slow
// multiplexed channel cannot stall the connection flow.
const tmuxDetectTimeout = 5 * time.Second

// quoteRemoteArg single-quotes an argument for the remote shell. ssh joins
// command arguments with spaces and the REMOTE shell re-parses them, so an
// unquoted `#{...}` would be eaten as a comment (a word starting with '#')
// and spaces in session names would split the argument.
func quoteRemoteArg(a string) string {
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

// TmuxAttachArgs returns the remote command arguments that attach to the
// given tmux session, creating it on first connect (tmux new-session -A).
// An empty name falls back to TmuxSessionName.
func TmuxAttachArgs(sessionName string) []string {
	if sessionName == "" {
		sessionName = TmuxSessionName
	}
	return []string{"tmux", "new-session", "-A", "-s", quoteRemoteArg(sessionName)}
}

// TmuxListSessionsArgs returns the remote command that prints one tmux
// session name per line.
func TmuxListSessionsArgs() []string {
	return []string{"tmux", "list-sessions", "-F", quoteRemoteArg("#{session_name}")}
}

// TmuxUxSetupArgs returns the remote command that enables the tmux options
// the embedded client relies on, server-wide:
//
//   - mouse on: tmux handles wheel events natively (scrolling pane history
//     through copy-mode) and drives mouse selection across its own
//     scrollback, auto-scrolling while a drag reaches the pane edges,
//   - set-clipboard on: a completed mouse selection is emitted as an OSC 52
//     sequence on the client's output, which the app captures and copies to
//     the local clipboard (the remote host cannot reach it directly),
//   - history-limit: a generous scrollback so selections can span real
//     history,
//   - explicit MouseDragEnd1Pane bindings in both key tables so releasing a
//     drag always copies (and cancels) the selection,
//   - explicit root-table WheelUpPane/WheelDownPane bindings that route
//     wheel events by pane state: a full-screen app on the alternate screen
//     (vim, nano, htop, ...) receives the wheel as mouse events if it has
//     mouse reporting enabled or as cursor keys (xterm alternate-scroll mode)
//     if not, while any other pane scrolls tmux's history as usual. tmux
//     versions and user configs disagree on this routing, so stui binds it
//     deterministically.
func TmuxUxSetupArgs() []string {
	return append([]string{"tmux"}, tmuxUxOptions()...)
}

// TmuxNewSessionUxArgs returns a chained remote command that creates a
// detached session — starting the tmux server when none runs — and applies
// the UX options in one shot, so they are in place before any client
// attaches. The ";" separator is quoted because the remote shell re-parses
// the command line (see quoteRemoteArg); tmux receives it as the chain
// separator.
func TmuxNewSessionUxArgs(sessionName string) []string {
	if sessionName == "" {
		sessionName = TmuxSessionName
	}
	return append(
		[]string{"tmux", "new-session", "-d", "-s", quoteRemoteArg(sessionName), quoteRemoteArg(";")},
		tmuxUxOptions()...,
	)
}

// tmuxUxOptions is the chained option/bind sequence applied by both entry
// points above (see TmuxUxSetupArgs).
func tmuxUxOptions() []string {
	sep := quoteRemoteArg(";")
	return []string{
		"set", "-g", "mouse", "on", sep,
		"set", "-g", "set-clipboard", "on", sep,
		"set", "-g", "history-limit", "10000", sep,
		"bind", "-T", "copy-mode", "MouseDragEnd1Pane", "send", "-X", "copy-selection-and-cancel", sep,
		"bind", "-T", "copy-mode-vi", "MouseDragEnd1Pane", "send", "-X", "copy-selection-and-cancel", sep,
		// Wheel routing by pane state: on a pane running an alternate-screen app
		// (#{alternate_on}), wheel events are passed through as mouse events if
		// the application enabled mouse reporting (#{mouse_any_flag}) or as Up/Down
		// cursor keys (xterm alternate-scroll mode) so vim, nano, htop, less, ...
		// scroll properly. Everywhere else wheel-up enters copy-mode and scrolls
		// the pane history; wheel-down passes through (copy-mode's own table
		// handles scrolling and the auto-exit at the bottom).
		"bind", "-T", "root", "WheelUpPane",
		"if-shell", "-F", quoteRemoteArg("#{alternate_on}"),
		quoteRemoteArg("if-shell -F \"#{mouse_any_flag}\" \"send-keys -M\" \"send-keys -t = -N 3 Up\""),
		quoteRemoteArg("select-pane -t =; copy-mode -e; send-keys -M"), sep,
		"bind", "-T", "root", "WheelDownPane",
		"if-shell", "-F", quoteRemoteArg("#{alternate_on}"),
		quoteRemoteArg("if-shell -F \"#{mouse_any_flag}\" \"send-keys -M\" \"send-keys -t = -N 3 Down\""),
		quoteRemoteArg("send-keys -M"),
	}
}

// TmuxSwitchClientArgs returns the remote command that moves the attached
// tmux client to the given session.
func TmuxSwitchClientArgs(sessionName string) []string {
	return []string{"tmux", "switch-client", "-t", quoteRemoteArg(sessionName)}
}

// TmuxNewDetachedSessionArgs returns the remote command that creates a new
// detached tmux session (no client is disturbed).
func TmuxNewDetachedSessionArgs(sessionName string) []string {
	return []string{"tmux", "new-session", "-d", "-s", quoteRemoteArg(sessionName)}
}

// TmuxKillSessionArgs returns the remote command that closes a tmux session.
func TmuxKillSessionArgs(sessionName string) []string {
	return []string{"tmux", "kill-session", "-t", quoteRemoteArg(sessionName)}
}

// TmuxRenameSessionArgs returns the remote command that renames a tmux session.
func TmuxRenameSessionArgs(oldName, newName string) []string {
	return []string{"tmux", "rename-session", "-t", quoteRemoteArg(oldName), quoteRemoteArg(newName)}
}

// RunRemoteCommand executes a batch remote command over the master control
// socket and returns its standard output. Stdin is closed and stderr is
// captured for error reporting; nothing leaks into the TUI's own stdio.
func RunRemoteCommand(cfg Config, timeout time.Duration) ([]byte, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd, err := buildShellCmdContext(ctx, cfg)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, fmt.Errorf("remote command %q failed: %w (%s)", strings.Join(cfg.CustomArgs, " "), err, detail)
		}
		return nil, fmt.Errorf("remote command %q failed: %w", strings.Join(cfg.CustomArgs, " "), err)
	}
	return stdout.Bytes(), nil
}

// CheckTmuxAvailable probes the remote host for a tmux binary by running
// `command -v tmux` over the master socket in batch mode. It returns true
// only when the remote command exits successfully within the timeout.
func CheckTmuxAvailable(cfg Config) bool {
	cfg.CustomArgs = []string{"command", "-v", "tmux"}
	_, err := RunRemoteCommand(cfg, tmuxDetectTimeout)
	return err == nil
}
