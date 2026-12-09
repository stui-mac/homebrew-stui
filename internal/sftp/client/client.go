package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/pkg/sftp"

	"stui/internal/bundle"
	"stui/internal/ssh/shell"
)

var (
	// ErrPermissionDenied is returned when an operation is rejected due to insufficient privileges.
	ErrPermissionDenied = errors.New("permission denied")
	// ErrFileNotFound is returned when the target file or directory does not exist.
	ErrFileNotFound = errors.New("file or directory not found")
	// ErrConnectionLost is returned when the SFTP transport or SSH master connection drops.
	ErrConnectionLost = errors.New("sftp connection lost")
	// ErrAlreadyExists is returned when trying to create a file or directory that already exists.
	ErrAlreadyExists = errors.New("file or directory already exists")
	// ErrDirectoryNotEmpty is returned when attempting to delete a non-empty directory.
	ErrDirectoryNotEmpty = errors.New("directory not empty")
	// ErrIsDirectory is returned when a file operation was expected on a regular file but target is a directory.
	ErrIsDirectory = errors.New("is a directory")
	// ErrNotDirectory is returned when a directory operation was expected but target is a regular file.
	ErrNotDirectory = errors.New("not a directory")
)

// Config holds configuration parameters for launching the SFTP subsystem.
type Config struct {
	BundlePath string
	SSHBinary  string
	SKHelper   string
	ConfigFile string
	SocketPath string
	Host       string
	CustomArgs []string
	ExtraEnv   []string
	Stderr     io.Writer
}

// Client wraps a github.com/pkg/sftp.Client alongside its underlying OpenSSH child process.
type Client struct {
	*sftp.Client

	Cmd        *exec.Cmd
	stdinPipe  io.WriteCloser
	stdoutPipe io.ReadCloser
	stderrBuf  *strings.Builder

	mu     sync.Mutex
	closed bool
}

// BuildSFTPArgs constructs the argument list for invoking the SFTP subsystem over the master socket.
// Format: -S <sock> [-F <configFile>] -o ControlMaster=no -o BatchMode=yes -s <host> sftp [customArgs...]
func BuildSFTPArgs(socketPath, host string, customArgs ...string) []string {
	return BuildSFTPArgsWithConfig(Config{
		SocketPath: socketPath,
		Host:       host,
		CustomArgs: customArgs,
	})
}

// BuildSFTPArgsWithConfig constructs the argument list using Config.
func BuildSFTPArgsWithConfig(cfg Config) []string {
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

	if len(cfg.CustomArgs) > 0 {
		args = append(args, cfg.CustomArgs...)
	}

	if cfg.Host != "" {
		args = append(args, "-s", cfg.Host, "sftp")
	}

	return args
}

// BuildSFTPCmd constructs an *exec.Cmd configured to launch the OpenSSH subsystem over master socket.
func BuildSFTPCmd(bundlePath, socketPath, host string, customArgs ...string) (*exec.Cmd, error) {
	cfg := Config{
		BundlePath: bundlePath,
		SocketPath: socketPath,
		Host:       host,
		CustomArgs: customArgs,
	}
	return BuildSFTPCmdWithConfig(cfg)
}

// BuildSFTPCmdWithConfig constructs an *exec.Cmd based on the supplied Config.
func BuildSFTPCmdWithConfig(cfg Config) (*exec.Cmd, error) {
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
			sshBinary = "ssh"
		}
	} else {
		binDir = filepath.Dir(sshBinary)
	}

	args := BuildSFTPArgsWithConfig(cfg)
	log.Printf("[sftp/client] Building SFTP command for host %q (binary=%s, socket=%s, args=%v)", cfg.Host, sshBinary, cfg.SocketPath, args)
	cmd := exec.Command(sshBinary, args...)
	cmd.Env = shell.BuildShellEnvWithBinDir(skHelper, binDir, cfg.ExtraEnv...)

	return cmd, nil
}

// NewSFTPClient spawns the OpenSSH SFTP subsystem subprocess and initializes the sftp.Client pipe.
// Returns the *sftp.Client and *exec.Cmd as requested by architecture specification.
func NewSFTPClient(bundlePath, socketPath, host string) (*sftp.Client, *exec.Cmd, error) {
	c, err := NewClient(Config{
		BundlePath: bundlePath,
		SocketPath: socketPath,
		Host:       host,
	})
	if err != nil {
		return nil, nil, err
	}
	return c.Client, c.Cmd, nil
}

// NewClient creates and initializes a managed Client wrapping *sftp.Client and *exec.Cmd.
func NewClient(cfg Config) (*Client, error) {
	log.Printf("[sftp/client] Launching SFTP subsystem process for %q (socket=%s)", cfg.Host, cfg.SocketPath)
	cmd, err := BuildSFTPCmdWithConfig(cfg)
	if err != nil {
		log.Printf("[sftp/client] Error building SFTP command: %v", err)
		return nil, fmt.Errorf("failed to build sftp command: %w", err)
	}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to open stdin pipe: %w", err)
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("failed to open stdout pipe: %w", err)
	}

	var stderrBuf strings.Builder
	if cfg.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&stderrBuf, cfg.Stderr)
	} else {
		cmd.Stderr = &stderrBuf
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		log.Printf("[sftp/client] Failed to start sftp subprocess: %v", err)
		return nil, fmt.Errorf("failed to start sftp subprocess: %w", err)
	}

	log.Printf("[sftp/client] SFTP subprocess started with PID %d", cmd.Process.Pid)

	sftpClient, err := sftp.NewClientPipe(stdoutPipe, stdinPipe)
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		stderrOutput := strings.TrimSpace(stderrBuf.String())
		log.Printf("[sftp/client] Failed to initialize SFTP client pipe (stderr: %q): %v", stderrOutput, err)
		if stderrOutput != "" {
			return nil, fmt.Errorf("failed to initialize sftp client pipe (%s): %w", stderrOutput, err)
		}
		return nil, fmt.Errorf("failed to initialize sftp client pipe: %w", err)
	}

	log.Printf("[sftp/client] SFTP client session initialized successfully for %q", cfg.Host)

	return &Client{
		Client:     sftpClient,
		Cmd:        cmd,
		stdinPipe:  stdinPipe,
		stdoutPipe: stdoutPipe,
		stderrBuf:  &stderrBuf,
	}, nil
}

// NewClientFromPipe creates a Client directly from reader and writer pipes (primarily for mock testing).
func NewClientFromPipe(rd io.Reader, wr io.WriteCloser, opts ...sftp.ClientOption) (*Client, error) {
	sftpClient, err := sftp.NewClientPipe(rd, wr, opts...)
	if err != nil {
		return nil, err
	}
	return &Client{
		Client: sftpClient,
	}, nil
}

// Close gracefully terminates the SFTP client and cleans up the underlying SSH subprocess.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil
	}
	c.closed = true

	log.Printf("[sftp/client] Closing SFTP client session and subprocess")

	var errs []error

	if c.Client != nil {
		if err := c.Client.Close(); err != nil && !isEOFOrClosed(err) {
			errs = append(errs, err)
		}
	}

	if c.stdinPipe != nil {
		_ = c.stdinPipe.Close()
	}

	if c.stdoutPipe != nil {
		_ = c.stdoutPipe.Close()
	}

	if c.Cmd != nil && c.Cmd.Process != nil {
		// Wait with brief grace period or kill if hanging
		done := make(chan error, 1)
		go func() {
			done <- c.Cmd.Wait()
		}()

		select {
		case <-done:
			// finished cleanly
		case <-context.Background().Done():
		default:
			// Let's not block if process doesn't exit immediately; send SIGTERM / Kill
			_ = c.Cmd.Process.Signal(syscall.SIGTERM)
			_ = c.Cmd.Process.Kill()
			<-done
		}
	}

	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// TranslateError maps SFTP status codes, OS errors, and network errors into standardized sentinel errors.
func TranslateError(err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, ErrPermissionDenied) ||
		errors.Is(err, ErrFileNotFound) ||
		errors.Is(err, ErrConnectionLost) ||
		errors.Is(err, ErrAlreadyExists) ||
		errors.Is(err, ErrDirectoryNotEmpty) ||
		errors.Is(err, ErrIsDirectory) ||
		errors.Is(err, ErrNotDirectory) {
		return err
	}

	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrFileNotFound, err.Error())
	}
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w: %s", ErrPermissionDenied, err.Error())
	}
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: %s", ErrAlreadyExists, err.Error())
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return fmt.Errorf("%w: %s", ErrConnectionLost, err.Error())
	}

	var statusErr *sftp.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Code {
		case uint32(1): // SSH_FX_EOF
			return fmt.Errorf("%w: %s", ErrConnectionLost, statusErr.Error())
		case uint32(2): // SSH_FX_NO_SUCH_FILE
			return fmt.Errorf("%w: %s", ErrFileNotFound, statusErr.Error())
		case uint32(3): // SSH_FX_PERMISSION_DENIED
			return fmt.Errorf("%w: %s", ErrPermissionDenied, statusErr.Error())
		case uint32(4): // SSH_FX_FAILURE
			msg := strings.ToLower(statusErr.Error())
			if strings.Contains(msg, "not empty") || strings.Contains(msg, "directory not empty") {
				return fmt.Errorf("%w: %s", ErrDirectoryNotEmpty, statusErr.Error())
			}
			if strings.Contains(msg, "is a directory") {
				return fmt.Errorf("%w: %s", ErrIsDirectory, statusErr.Error())
			}
			if strings.Contains(msg, "not a directory") {
				return fmt.Errorf("%w: %s", ErrNotDirectory, statusErr.Error())
			}
			if strings.Contains(msg, "file exists") || strings.Contains(msg, "already exists") {
				return fmt.Errorf("%w: %s", ErrAlreadyExists, statusErr.Error())
			}
			return statusErr
		case uint32(5): // SSH_FX_BAD_MESSAGE
			return statusErr
		case uint32(6): // SSH_FX_NO_CONNECTION
			return fmt.Errorf("%w: %s", ErrConnectionLost, statusErr.Error())
		case uint32(7): // SSH_FX_CONNECTION_LOST
			return fmt.Errorf("%w: %s", ErrConnectionLost, statusErr.Error())
		case uint32(8): // SSH_FX_OP_UNSUPPORTED
			return statusErr
		}
	}

	errStr := strings.ToLower(err.Error())
	if strings.Contains(errStr, "no such file") || strings.Contains(errStr, "does not exist") {
		return fmt.Errorf("%w: %s", ErrFileNotFound, err.Error())
	}
	if strings.Contains(errStr, "permission denied") {
		return fmt.Errorf("%w: %s", ErrPermissionDenied, err.Error())
	}
	if strings.Contains(errStr, "broken pipe") || strings.Contains(errStr, "connection lost") || strings.Contains(errStr, "connection reset") {
		return fmt.Errorf("%w: %s", ErrConnectionLost, err.Error())
	}

	return err
}

// IsNotFound checks whether the error represents a file or directory not found error.
func IsNotFound(err error) bool {
	return errors.Is(TranslateError(err), ErrFileNotFound)
}

// IsPermissionDenied checks whether the error represents a permission denied error.
func IsPermissionDenied(err error) bool {
	return errors.Is(TranslateError(err), ErrPermissionDenied)
}

// IsConnectionLost checks whether the error represents a lost or broken SFTP connection.
func IsConnectionLost(err error) bool {
	return errors.Is(TranslateError(err), ErrConnectionLost)
}

func isEOFOrClosed(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || strings.Contains(err.Error(), "closed")
}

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
