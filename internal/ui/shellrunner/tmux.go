package shellrunner

import (
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/ssh/shell"
)

// tmuxCmdTimeout bounds each tmux control command sent over the master socket.
const tmuxCmdTimeout = 5 * time.Second

// TmuxSessionsMsg carries the tmux session names present on a host.
type TmuxSessionsMsg struct {
	Host     string
	Sessions []string
	Err      error
}

// TmuxActionResultMsg signals completion of a tmux control action (switch,
// create, close). Err is nil on success. Current names the session the
// attached client shows after the action.
type TmuxActionResultMsg struct {
	Host    string
	Current string
	Err     error
}

// runTmuxRemote executes each tmux command in order over the master socket,
// stopping at the first failure.
func runTmuxRemote(session *master.MasterSession, bundlePath string, cmds ...[]string) error {
	if session == nil {
		return errors.New("cannot run tmux command: nil master session")
	}
	cfg := sessionShellConfig(session, bundlePath, "")
	for _, args := range cmds {
		cfg.CustomArgs = args
		if _, err := shell.RunRemoteCommand(cfg, tmuxCmdTimeout); err != nil {
			return err
		}
	}
	return nil
}

// ListTmuxSessions queries the host for its tmux sessions and delivers a
// TmuxSessionsMsg.
func ListTmuxSessions(session *master.MasterSession, bundlePath string) tea.Cmd {
	return func() tea.Msg {
		msg := TmuxSessionsMsg{}
		if session == nil {
			msg.Err = errors.New("cannot list tmux sessions: nil master session")
			return msg
		}
		msg.Host = session.Host
		cfg := sessionShellConfig(session, bundlePath, "")
		cfg.CustomArgs = shell.TmuxListSessionsArgs()
		out, err := shell.RunRemoteCommand(cfg, tmuxCmdTimeout)
		if err != nil {
			msg.Err = err
			return msg
		}
		msg.Sessions = parseTmuxSessionNames(string(out))
		return msg
	}
}

// SwitchTmuxSession moves the attached tmux client to the named session.
func SwitchTmuxSession(session *master.MasterSession, bundlePath, name string) tea.Cmd {
	return func() tea.Msg {
		host := ""
		if session != nil {
			host = session.Host
		}
		err := runTmuxRemote(session, bundlePath, shell.TmuxSwitchClientArgs(name))
		return TmuxActionResultMsg{Host: host, Current: name, Err: err}
	}
}

// RenameTmuxSession renames a tmux session. When the renamed session is the
// one the attached client shows, Current in the result carries the new name.
func RenameTmuxSession(session *master.MasterSession, bundlePath, oldName, newName string) tea.Cmd {
	return func() tea.Msg {
		host := ""
		if session != nil {
			host = session.Host
		}
		err := runTmuxRemote(session, bundlePath, shell.TmuxRenameSessionArgs(oldName, newName))
		return TmuxActionResultMsg{Host: host, Current: newName, Err: err}
	}
}

// CreateTmuxSession creates a new detached tmux session and moves the
// attached client to it.
func CreateTmuxSession(session *master.MasterSession, bundlePath, name string) tea.Cmd {
	return func() tea.Msg {
		host := ""
		if session != nil {
			host = session.Host
		}
		err := runTmuxRemote(session, bundlePath,
			shell.TmuxNewDetachedSessionArgs(name),
			shell.TmuxSwitchClientArgs(name),
		)
		return TmuxActionResultMsg{Host: host, Current: name, Err: err}
	}
}

// CloseTmuxSession closes the named session while keeping the attached client
// alive: the client is first moved to another session (a fresh default one is
// created when the closed session was the last), then the target is killed.
func CloseTmuxSession(session *master.MasterSession, bundlePath, name string, sessions []string) tea.Cmd {
	return func() tea.Msg {
		host := ""
		if session != nil {
			host = session.Host
		}

		var fallback string
		for _, s := range sessions {
			if s != name {
				fallback = s
				break
			}
		}

		var cmds [][]string
		current := fallback
		if fallback != "" {
			cmds = [][]string{
				shell.TmuxSwitchClientArgs(fallback),
				shell.TmuxKillSessionArgs(name),
			}
		} else {
			// Closing the last session would detach (and kill) the embedded
			// client, so create a fresh default session and move to it first.
			fresh := shell.TmuxSessionName
			if fresh == name {
				fresh = name + "-1"
			}
			current = fresh
			cmds = [][]string{
				shell.TmuxNewDetachedSessionArgs(fresh),
				shell.TmuxSwitchClientArgs(fresh),
				shell.TmuxKillSessionArgs(name),
			}
		}

		err := runTmuxRemote(session, bundlePath, cmds...)
		return TmuxActionResultMsg{Host: host, Current: current, Err: err}
	}
}

// TmuxAvailableMsg reports whether the remote host provides a tmux binary.
// It is produced asynchronously after the master connection comes up.
type TmuxAvailableMsg struct {
	Host      string
	Available bool
}

// DetectTmux probes the remote host for tmux over the master socket and
// delivers a TmuxAvailableMsg. A nil session reports Available=false.
func DetectTmux(session *master.MasterSession, bundlePath string) tea.Cmd {
	return func() tea.Msg {
		msg := TmuxAvailableMsg{}
		if session == nil {
			return msg
		}
		msg.Host = session.Host
		cfg := sessionShellConfig(session, bundlePath, "")
		msg.Available = shell.CheckTmuxAvailable(cfg)
		return msg
	}
}

// parseTmuxSessionNames splits tmux list-sessions output into session names.
func parseTmuxSessionNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// BuildEmbeddedTmuxFromSession starts an embedded tmux client for an active
// MasterSession at the given size and returns the name of the session the
// client attaches to. If the host already has tmux sessions, the client
// attaches to the first one; the shared default "stui" session is only
// created when the host has no tmux sessions at all. term selects the
// terminal emulation type reported to the remote side (see shell.ResolveTerm).
//
// Mouse support: like the plain embedded shell, the tmux client supports
// mouse selection handled locally by the app (see EmbeddedTerminal's
// MousePress/MouseDrag/MouseRelease): dragging marks whatever tmux renders —
// panes, status bar, copy-mode output — and releases copy it to the local
// clipboard, while right-click pastes the clipboard into the tmux PTY. Mouse
// events are never forwarded to the remote tmux, so tmux's own "mouse"
// option is irrelevant here and no SGR mouse sequences leak to the remote
// side.
func BuildEmbeddedTmuxFromSession(session *master.MasterSession, bundlePath, term string, cols, rows int) (*EmbeddedShell, string, error) {
	if session == nil {
		return nil, "", errors.New("cannot launch tmux: nil master session")
	}

	// Probe existing sessions first: attaching by name never creates a
	// session, so a host with sessions present is never handed the
	// default "stui". A failed probe (e.g. no tmux server running yet)
	// falls back to the default, whose -A attach creates it.
	name := shell.TmuxSessionName
	listCfg := sessionShellConfig(session, bundlePath, "")
	listCfg.CustomArgs = shell.TmuxListSessionsArgs()
	if out, err := shell.RunRemoteCommand(listCfg, tmuxCmdTimeout); err == nil {
		if existing := parseTmuxSessionNames(string(out)); len(existing) > 0 {
			name = existing[0]
		}
	}

	cfg := sessionShellConfig(session, bundlePath, term)
	cfg.CustomArgs = shell.TmuxAttachArgs(name)
	// tmux is a terminal application: without a remote PTY it aborts with
	// "open terminal failed: not a terminal" and the mux slave exits with an
	// error, which the app then surfaces as a (bogus) connection drop.
	cfg.RequestTTY = true
	sh, err := NewEmbeddedShell(cfg, cols, rows)
	return sh, name, err
}
