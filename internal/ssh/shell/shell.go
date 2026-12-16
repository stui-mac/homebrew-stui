package shell

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"stui/internal/bundle"
)

// DefaultTerm is the default terminal emulation type if TERM is not set in the environment.
const DefaultTerm = "xterm-256color"

// SupportedTerms lists the terminal types the embedded terminal emulator
// (charmbracelet/x/vt, an xterm-compatible VT emulator with 256-color support)
// can faithfully render. A host may select one via `SetEnv TERM=<type>` in the
// SSH config; anything not listed here falls back to DefaultTerm.
var SupportedTerms = []string{
	"xterm-256color",
	"xterm",
	"xterm-color",
	"screen",
	"screen-256color",
	"tmux",
	"tmux-256color",
	"rxvt",
	"rxvt-unicode",
	"linux",
	"vt100",
	"vt102",
	"vt220",
	"vt320",
	"ansi",
	"dumb",
}

// ResolveTerm validates a requested terminal type against SupportedTerms,
// returning DefaultTerm for empty or unsupported values.
func ResolveTerm(requested string) string {
	t := strings.TrimSpace(requested)
	for _, s := range SupportedTerms {
		if s == t {
			return t
		}
	}
	return DefaultTerm
}

// Config encapsulates configuration parameters for building an interactive shell command.
type Config struct {
	BundlePath string
	SSHBinary  string
	SKHelper   string
	ConfigFile string
	SocketPath string
	Host       string
	// Term is the terminal emulation type (TERM) reported for the session,
	// e.g. from the host's `SetEnv TERM=<type>` SSH config directive. When
	// empty, the ambient TERM is inherited (falling back to DefaultTerm);
	// non-empty values are validated via ResolveTerm.
	Term string
	// RequestTTY forces allocation of a remote pseudo-terminal (ssh -t).
	// Required when CustomArgs runs a terminal application (tmux, top, ...)
	// over the multiplexed connection: ssh only allocates a remote PTY
	// automatically for interactive shells, never for remote commands.
	RequestTTY bool
	CustomArgs []string
	ExtraEnv   []string
	Stdin      *os.File
	Stdout     *os.File
	Stderr     *os.File
}

// BuildShellCmd constructs an *exec.Cmd configured for multiplexed SSH interactive shell execution.
// It sets the binary to <bundlePath>/bin/ssh, configures ControlMaster=no and BatchMode=yes,
// routes the session via socketPath, and sets the required environment variables (SSH_SK_HELPER, TERM).
func BuildShellCmd(bundlePath, socketPath, host string, customArgs []string) *exec.Cmd {
	cfg := Config{
		BundlePath: bundlePath,
		SocketPath: socketPath,
		Host:       host,
		CustomArgs: customArgs,
	}
	cmd, _ := BuildShellCmdWithConfig(cfg)
	return cmd
}

// BuildShellCmdWithConfig creates and configures an *exec.Cmd using the provided Config struct.
func BuildShellCmdWithConfig(cfg Config) (*exec.Cmd, error) {
	return buildShellCmdContext(context.Background(), cfg)
}

// buildShellCmdContext is BuildShellCmdWithConfig bound to a context. With a
// cancellable context the ssh process is killed when the context ends; with
// context.Background() behaviour matches BuildShellCmdWithConfig exactly.
func buildShellCmdContext(ctx context.Context, cfg Config) (*exec.Cmd, error) {
	sshBinary := cfg.SSHBinary
	skHelper := cfg.SKHelper
	var binDir string

	if sshBinary == "" {
		resolvedBin, resolvedHelper, err := resolveBundleBinaries(cfg.BundlePath)
		if err == nil {
			sshBinary = resolvedBin
			if skHelper == "" {
				skHelper = resolvedHelper
			}
			binDir = filepath.Dir(resolvedBin)
		} else if cfg.BundlePath != "" {
			// If bundlePath was specified but could not be resolved as bundle root,
			// check if bundlePath is directly the ssh binary path.
			if fi, statErr := os.Stat(cfg.BundlePath); statErr == nil && !fi.IsDir() {
				sshBinary = cfg.BundlePath
				binDir = filepath.Dir(cfg.BundlePath)
				if skHelper == "" {
					skHelper = filepath.Join(filepath.Dir(cfg.BundlePath), "..", "libexec", "ssh-sk-helper")
				}
			} else {
				sshBinary = filepath.Join(cfg.BundlePath, "bin", "ssh")
				binDir = filepath.Join(cfg.BundlePath, "bin")
				if skHelper == "" {
					skHelper = filepath.Join(cfg.BundlePath, "libexec", "ssh-sk-helper")
				}
			}
		} else {
			// Fallback to "ssh" from PATH if bundle is not found
			sshBinary = "ssh"
		}
	} else {
		binDir = filepath.Dir(sshBinary)
	}

	args := BuildShellArgsWithConfig(cfg)
	term := ""
	if cfg.Term != "" {
		term = ResolveTerm(cfg.Term)
	}
	log.Printf("[shell] Building shell command for host %q (binary=%s, socket=%s, term=%s, args=%v)", cfg.Host, sshBinary, cfg.SocketPath, ResolveTerm(term), args)
	cmd := exec.CommandContext(ctx, sshBinary, args...)

	// Build environment variables with SSH_SK_HELPER, TERM, and prepended PATH
	cmd.Env = buildShellEnv(skHelper, binDir, term, cfg.ExtraEnv...)

	// Attach standard OS I/O streams
	if cfg.Stdin != nil {
		cmd.Stdin = cfg.Stdin
	} else {
		cmd.Stdin = os.Stdin
	}

	if cfg.Stdout != nil {
		cmd.Stdout = cfg.Stdout
	} else {
		cmd.Stdout = os.Stdout
	}

	if cfg.Stderr != nil {
		cmd.Stderr = cfg.Stderr
	} else {
		cmd.Stderr = os.Stderr
	}

	return cmd, nil
}

// BuildShellArgs builds the command line arguments for the multiplexed SSH invocation.
// Format: -S <sock> [-F <configFile>] -o ControlMaster=no -o BatchMode=yes <host> [customArgs...]
func BuildShellArgs(socketPath, host string, customArgs ...string) []string {
	return BuildShellArgsWithConfig(Config{
		SocketPath: socketPath,
		Host:       host,
		CustomArgs: customArgs,
	})
}

// BuildShellArgsWithConfig builds the command line arguments using Config.
func BuildShellArgsWithConfig(cfg Config) []string {
	var args []string
	if cfg.SocketPath != "" {
		args = append(args, "-S", cfg.SocketPath)
	}
	if cfg.ConfigFile != "" {
		args = append(args, "-F", cfg.ConfigFile)
	}

	args = append(args,
		"-o", "ControlMaster=no",
		"-o", "BatchMode=yes",
	)

	// -t must precede the host argument; everything after the host is the
	// remote command.
	if cfg.RequestTTY {
		args = append(args, "-t")
	}

	if cfg.Host != "" {
		args = append(args, cfg.Host)
	}

	if len(cfg.CustomArgs) > 0 {
		args = append(args, cfg.CustomArgs...)
	}

	return args
}

// BuildShellEnv constructs the process environment ensuring SSH_SK_HELPER and TERM are properly set.
func BuildShellEnv(skHelperPath string, extraEnv ...string) []string {
	return BuildShellEnvWithBinDir(skHelperPath, "", extraEnv...)
}

// BuildShellEnvWithBinDir constructs the process environment ensuring SSH_SK_HELPER, TERM, and PATH (with binDir prepended) are properly set.
func BuildShellEnvWithBinDir(skHelperPath string, binDir string, extraEnv ...string) []string {
	return buildShellEnv(skHelperPath, binDir, "", extraEnv...)
}

// buildShellEnv constructs the process environment ensuring SSH_SK_HELPER, TERM,
// and PATH (with binDir prepended) are properly set. A non-empty term is
// validated via ResolveTerm and overrides the ambient TERM; an empty term keeps
// the ambient TERM, falling back to DefaultTerm when unset.
func buildShellEnv(skHelperPath, binDir, term string, extraEnv ...string) []string {
	base := os.Environ()
	envMap := make(map[string]string, len(base)+len(extraEnv)+3)

	for _, e := range base {
		parts := strings.SplitN(e, "=", 2)
		if len(parts) == 2 {
			envMap[parts[0]] = parts[1]
		}
	}

	// Ensure TERM is set
	if term != "" {
		envMap["TERM"] = ResolveTerm(term)
	} else if _, ok := envMap["TERM"]; !ok || envMap["TERM"] == "" {
		envMap["TERM"] = DefaultTerm
	}

	// Prepend binDir to PATH if valid
	if binDir != "" {
		if oldPath, ok := envMap["PATH"]; ok && oldPath != "" {
			envMap["PATH"] = binDir + string(os.PathListSeparator) + oldPath
		} else {
			envMap["PATH"] = binDir
		}
	}

	// Set SSH_SK_HELPER if provided
	if skHelperPath != "" {
		envMap["SSH_SK_HELPER"] = skHelperPath
	}

	// Apply extra environment overrides
	for _, e := range extraEnv {
		parts := strings.SplitN(e, "=", 2)
		if len(parts) == 2 {
			envMap[parts[0]] = parts[1]
		}
	}

	res := make([]string, 0, len(envMap))
	for k, v := range envMap {
		res = append(res, fmt.Sprintf("%s=%s", k, v))
	}

	return res
}

// resolveBundleBinaries resolves the ssh binary and ssh-sk-helper helper paths.
func resolveBundleBinaries(bundlePath string) (sshBinary string, skHelper string, err error) {
	var b *bundle.Bundle
	if bundlePath != "" {
		b = bundle.New(bundlePath)
	} else {
		b, err = bundle.Find()
		if err != nil {
			return "", "", err
		}
	}

	sshBinary, err = b.BinaryPath("ssh")
	if err != nil {
		return "", "", err
	}

	skHelper, _ = b.SKHelperPath()
	return sshBinary, skHelper, nil
}
