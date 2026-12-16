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
