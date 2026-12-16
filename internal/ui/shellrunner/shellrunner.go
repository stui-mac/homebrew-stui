package shellrunner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/bundle"
	"stui/internal/ssh/master"
	"stui/internal/ssh/shell"
	"stui/internal/ssh/socket"
)

// ExecShellMsg is sent to instruct the UI to yield the terminal and launch an interactive shell.
type ExecShellMsg struct {
	Host       string
	SocketPath string
	BundlePath string
	CustomArgs []string
	Session    *master.MasterSession
}

// ShellFinishedMsg is returned when an interactive shell process terminates.
type ShellFinishedMsg struct {
	Host string
	Err  error
}

// ShellDropDetectedMsg is returned when the master socket is confirmed dead following a shell error.
type ShellDropDetectedMsg struct {
	Host string
	Err  error
}

// LaunchShell constructs the shell command and yields the terminal via tea.ExecProcess.
func LaunchShell(bundlePath, socketPath, host string, customArgs ...string) tea.Cmd {
	cmd := shell.BuildShellCmd(bundlePath, socketPath, host, customArgs)
	return LaunchCmd(cmd, host)
}

// LaunchShellFromSession constructs the shell command from an active MasterSession and yields the terminal.
func LaunchShellFromSession(session *master.MasterSession, bundlePath string, customArgs ...string) tea.Cmd {
	if session == nil {
		return func() tea.Msg {
			return ShellFinishedMsg{
				Err: errors.New("cannot launch shell: nil master session"),
			}
		}
	}

	cfg := sessionShellConfig(session, bundlePath, "")
	cfg.CustomArgs = customArgs

	cmd, err := shell.BuildShellCmdWithConfig(cfg)
	if err != nil {
		return func() tea.Msg {
			return ShellFinishedMsg{
				Host: session.Host,
				Err:  err,
			}
		}
	}

	return LaunchCmd(cmd, session.Host)
}

// LaunchCmd executes an arbitrary *exec.Cmd via tea.ExecProcess and maps the exit status to ShellFinishedMsg.
func LaunchCmd(cmd *exec.Cmd, host string) tea.Cmd {
	if cmd == nil {
		return func() tea.Msg {
			return ShellFinishedMsg{
				Host: host,
				Err:  errors.New("cannot launch shell: nil exec.Cmd"),
			}
		}
	}

	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return ShellFinishedMsg{
			Host: host,
			Err:  err,
		}
	})
}

// CheckSocketHealth queries the OpenSSH master socket health via `ssh -S <sock> -O check <host>`.
func CheckSocketHealth(bundlePath, socketPath, host string) error {
	if socketPath == "" || !socket.Exists(socketPath) {
		return master.ErrNotRunning
	}

	var sshBin string
	var skHelper string
	if bundlePath != "" {
		b := bundle.New(bundlePath)
		if bin, err := b.BinaryPath("ssh"); err == nil {
			sshBin = bin
		} else {
			sshBin = "ssh"
		}
		skHelper, _ = b.SKHelperPath()
	} else if b, err := bundle.Find(); err == nil {
		if bin, err := b.BinaryPath("ssh"); err == nil {
			sshBin = bin
		} else {
			sshBin = "ssh"
		}
		skHelper, _ = b.SKHelperPath()
	} else {
		sshBin = "ssh"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, sshBin, "-S", socketPath, "-O", "check", host)
	cmd.Env = shell.BuildShellEnv(skHelper)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh -O check failed: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}

	return nil
}

// CheckSessionHealth checks health using the MasterSession if available, or falls back to CheckSocketHealth.
func CheckSessionHealth(session *master.MasterSession, bundlePath string) error {
	if session != nil {
		return session.Check()
	}
	return master.ErrNotRunning
}

// HandleShellFinished inspects the outcome of ShellFinishedMsg.
// If an error occurred and the socket is dead, it emits a ShellDropDetectedMsg.
func HandleShellFinished(msg ShellFinishedMsg, session *master.MasterSession, bundlePath string) tea.Cmd {
	if msg.Err == nil {
		return nil
	}

	// Shell exited with an error; check if master connection dropped
	return func() tea.Msg {
		var checkErr error
		if session != nil {
			checkErr = session.Check()
		} else {
			sockPath := ""
			checkErr = CheckSocketHealth(bundlePath, sockPath, msg.Host)
		}

		if checkErr != nil {
			return ShellDropDetectedMsg{
				Host: msg.Host,
				Err:  checkErr,
			}
		}

		return nil
	}
}
