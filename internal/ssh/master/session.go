package master

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"stui/internal/bundle"
	"stui/internal/ssh/socket"
	"stui/internal/sshconfig"
)

// State aliases sshconfig.ConnectionState for convenient usage in master package.
type State = sshconfig.ConnectionState

const (
	// StateDisconnected represents the initial state; no background process or socket active.
	StateDisconnected = sshconfig.StateDisconnected
	// StateConnecting indicates child master process spawned; authentication occurring.
	StateConnecting = sshconfig.StateConnecting
	// StateConnected indicates control socket is established and ready for Shell/SFTP.
	StateConnected = sshconfig.StateConnected
	// StateLost indicates the master process dropped or socket disconnected unexpectedly.
	StateLost = sshconfig.StateLost
)

var (
	// ErrAlreadyRunning is returned when attempting to start an active or connecting session.
	ErrAlreadyRunning = errors.New("master connection is already active or connecting")
	// ErrNotRunning is returned when attempting an operation on an inactive session.
	ErrNotRunning = errors.New("master connection is not running")
)

// StateUpdate broadcasts a change in the connection lifecycle state.
type StateUpdate struct {
	Host  string
	State State
	Err   error
}

// MasterSession manages the OpenSSH ControlMaster child process and control socket lifecycle.
type MasterSession struct {
	Host       string
	SocketPath string
	State      State
	Cmd        *exec.Cmd
	StateChan  chan StateUpdate

	bundle       *bundle.Bundle
	configFile   string
	sshBinary    string
	skHelper     string
	cmdHook      func(*exec.Cmd)
	extraArgs    []string
	extraEnv     []string
	outputWriter io.Writer

	mu      sync.RWMutex
	run     *sessionRun
	stopped bool

	serverAliveInterval int
	serverAliveCountMax int
	pollInterval        time.Duration
	stopTimeout         time.Duration
}

// sessionRun holds the per-start lifecycle state of a single Start run.
// Each Start creates a fresh instance and goroutines belonging to a run keep
// referencing it via the pointer, so reconnecting while a previous run's
// goroutines are still winding down cannot race with their accesses.
type sessionRun struct {
	ctx       context.Context
	cancel    context.CancelFunc
	readyOnce sync.Once
	readyChan chan struct{}
	waitDone  chan struct{}
}

// Option configures a MasterSession.
type Option func(*MasterSession)

// WithBundle provides an explicit OpenSSH Bundle instance.
func WithBundle(b *bundle.Bundle) Option {
	return func(s *MasterSession) {
		s.bundle = b
	}
}

// WithConfigFile explicitly sets the SSH configuration file path (-F <path>).
func WithConfigFile(path string) Option {
	return func(s *MasterSession) {
		s.configFile = path
	}
}

// WithSSHBinary explicitly sets the path to the ssh binary.
func WithSSHBinary(path string) Option {
	return func(s *MasterSession) {
		s.sshBinary = path
	}
}

// WithSKHelper explicitly sets the path to the ssh-sk-helper binary.
func WithSKHelper(path string) Option {
	return func(s *MasterSession) {
		s.skHelper = path
	}
}

// WithCmdHook registers a callback invoked with the fully constructed ssh
// command just before it is started. The hook may reconfigure the command,
// most importantly attaching it to a PTY so OpenSSH can prompt interactively
// for passwords, security keys (YubiKey touch) and host key fingerprints in
// an embedded terminal view. When a hook is registered it owns the command's
// stdio and the built-in STUI_READY token watcher is disabled; readiness must
// then be signalled via MarkReady and/or the socket polling fallback.
func WithCmdHook(hook func(*exec.Cmd)) Option {
	return func(s *MasterSession) {
		s.cmdHook = hook
	}
}

// WithSocketPath overrides the generated socket path.
func WithSocketPath(path string) Option {
	return func(s *MasterSession) {
		s.SocketPath = path
	}
}

// WithExtraArgs appends additional CLI flags to the ssh master command.
func WithExtraArgs(args ...string) Option {
	return func(s *MasterSession) {
		s.extraArgs = append(s.extraArgs, args...)
	}
}

// WithExtraEnv appends additional environment variables to the ssh master process.
func WithExtraEnv(env ...string) Option {
	return func(s *MasterSession) {
		s.extraEnv = append(s.extraEnv, env...)
	}
}

// WithKeepalive configures ServerAliveInterval and ServerAliveCountMax.
func WithKeepalive(interval, countMax int) Option {
	return func(s *MasterSession) {
		if interval > 0 {
			s.serverAliveInterval = interval
		}
		if countMax > 0 {
			s.serverAliveCountMax = countMax
		}
	}
}

// WithPollInterval sets the interval for fallback socket checking during connecting.
func WithPollInterval(d time.Duration) Option {
	return func(s *MasterSession) {
		if d > 0 {
			s.pollInterval = d
		}
	}
}

// WithStopTimeout sets the timeout before SIGTERM/SIGKILL during graceful Stop.
func WithStopTimeout(d time.Duration) Option {
	return func(s *MasterSession) {
		if d > 0 {
			s.stopTimeout = d
		}
	}
}

// WithOutputWriter attaches an additional writer for stdout/stderr streaming.
func WithOutputWriter(w io.Writer) Option {
	return func(s *MasterSession) {
		s.outputWriter = w
	}
}

// NewSession creates an initialized MasterSession for the specified target host.
func NewSession(host string, opts ...Option) (*MasterSession, error) {
	if host == "" {
		return nil, errors.New("host cannot be empty")
	}

	sockPath, err := socket.PathForHost(host)
	if err != nil {
		return nil, fmt.Errorf("failed to generate socket path: %w", err)
	}

	s := &MasterSession{
		Host:                host,
		SocketPath:          sockPath,
		State:               StateDisconnected,
		StateChan:           make(chan StateUpdate, 32),
		serverAliveInterval: 15,
		serverAliveCountMax: 3,
		pollInterval:        50 * time.Millisecond,
		stopTimeout:         1500 * time.Millisecond,
	}

	for _, opt := range opts {
		opt(s)
	}

	log.Printf("[master:%s] MasterSession initialized (socketPath=%s)", host, s.SocketPath)
	return s, nil
}

// GetState returns the current connection state in a thread-safe manner.
func (s *MasterSession) GetState() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.State
}

// IsConnected reports whether the master session is in StateConnected.
func (s *MasterSession) IsConnected() bool {
	return s.GetState() == StateConnected
}

// Process returns the OS process of the running master ssh command, or nil if
// no master process is currently running. Safe to call from any goroutine.
func (s *MasterSession) Process() *os.Process {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.Cmd == nil {
		return nil
	}
	return s.Cmd.Process
}

// emitState sends a StateUpdate non-blockingly to StateChan.
func (s *MasterSession) emitState(state State, err error) {
	update := StateUpdate{
		Host:  s.Host,
		State: state,
		Err:   err,
	}
	select {
	case s.StateChan <- update:
	default:
		go func() {
			s.StateChan <- update
		}()
	}
}

// Bundle returns the assigned OpenSSH Bundle instance, if configured.
func (s *MasterSession) Bundle() *bundle.Bundle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bundle
}

// ConfigFile returns the explicit SSH config file path, if configured.
func (s *MasterSession) ConfigFile() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configFile
}

// SSHBinary returns the resolved or configured ssh binary path.
func (s *MasterSession) SSHBinary() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sshBinary
}

// SKHelper returns the configured or resolved ssh-sk-helper path.
func (s *MasterSession) SKHelper() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.skHelper
}

// GetSSHBinary returns the absolute path to the ssh binary.
func (s *MasterSession) GetSSHBinary() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getSSHBinaryLocked()
}

// getSSHBinaryLocked resolves the absolute path to the ssh binary. Caller must hold s.mu (or use GetSSHBinary).
func (s *MasterSession) getSSHBinaryLocked() (string, error) {
	if s.sshBinary != "" {
		return s.sshBinary, nil
	}
	if s.bundle != nil {
		bin, err := s.bundle.BinaryPath("ssh")
		if err == nil {
			s.sshBinary = bin
			return bin, nil
		}
		return "", err
	}
	if b, err := bundle.Find(); err == nil {
		s.bundle = b
		bin, err := b.BinaryPath("ssh")
		if err == nil {
			s.sshBinary = bin
			return bin, nil
		}
		return "", err
	}
	// Fallback to system PATH lookup
	bin, err := exec.LookPath("ssh")
	if err == nil {
		s.sshBinary = bin
	}
	return bin, err
}

// buildEnv builds the environment variables for OpenSSH execution including SSH_SK_HELPER.
func (s *MasterSession) buildEnv() ([]string, error) {
	var env []string
	if s.bundle != nil {
		bEnv, err := s.bundle.Env()
		if err == nil {
			env = bEnv
		}
	}
	if env == nil {
		env = os.Environ()
	}

	// Apply custom helper if specified
	if s.skHelper != "" {
		prefix := "SSH_SK_HELPER="
		filtered := make([]string, 0, len(env)+1)
		for _, e := range env {
			if !strings.HasPrefix(e, prefix) {
				filtered = append(filtered, e)
			}
		}
		filtered = append(filtered, prefix+s.skHelper)
		env = filtered
	}

	if len(s.extraEnv) > 0 {
		env = append(env, s.extraEnv...)
	}

	return env, nil
}

// Start launches the OpenSSH master process and supervises its lifecycle.
func (s *MasterSession) Start(ctx context.Context, ptyMaster *os.File) error {
	s.mu.Lock()
	if s.State == StateConnecting || s.State == StateConnected {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}

	log.Printf("[master:%s] Starting master connection (socketPath=%s)", s.Host, s.SocketPath)

	// Drain any stale state updates from prior runs
drainLoop:
	for {
		select {
		case <-s.StateChan:
		default:
			break drainLoop
		}
	}

	// Stale socket cleanup
	if err := socket.CleanupStale(s.SocketPath); err != nil {
		s.mu.Unlock()
		log.Printf("[master:%s] Stale socket cleanup error: %v", s.Host, err)
		return fmt.Errorf("failed to clean up stale socket: %w", err)
	}

	sshBin, err := s.getSSHBinaryLocked()
	if err != nil {
		s.mu.Unlock()
		log.Printf("[master:%s] Failed to locate ssh binary: %v", s.Host, err)
		return fmt.Errorf("failed to locate ssh binary: %w", err)
	}

	env, err := s.buildEnv()
	if err != nil {
		s.mu.Unlock()
		log.Printf("[master:%s] Failed to construct environment: %v", s.Host, err)
		return fmt.Errorf("failed to construct environment: %w", err)
	}

	run := &sessionRun{
		readyChan: make(chan struct{}),
		waitDone:  make(chan struct{}),
	}
	run.ctx, run.cancel = context.WithCancel(ctx)
	s.run = run
	s.stopped = false
	s.State = StateConnecting
	s.mu.Unlock()

	s.emitState(StateConnecting, nil)

	// Command flags as defined in specification
	args := []string{
		"-N",
		"-M",
		"-S", s.SocketPath,
	}
	if s.configFile != "" {
		args = append(args, "-F", s.configFile)
	}
	args = append(args,
		"-o", fmt.Sprintf("ServerAliveInterval=%d", s.serverAliveInterval),
		"-o", fmt.Sprintf("ServerAliveCountMax=%d", s.serverAliveCountMax),
		"-o", "PermitLocalCommand=yes",
		"-o", "LocalCommand=echo STUI_READY",
	)
	if len(s.extraArgs) > 0 {
		args = append(args, s.extraArgs...)
	}
	args = append(args, s.Host)

	log.Printf("[master:%s] Launching OpenSSH: %s %s", s.Host, sshBin, strings.Join(args, " "))

	cmd := exec.CommandContext(run.ctx, sshBin, args...)
	cmd.Env = env

	if s.cmdHook != nil {
		// The hook (e.g. PTY attachment for interactive auth prompts) owns the
		// command's stdio, so the built-in output watcher is not used here.
		// Readiness is signalled via MarkReady and/or the socket polling fallback.
		s.cmdHook(cmd)
	} else {
		// Setup stream watcher for STUI_READY token
		var downstream io.Writer = s.outputWriter
		if ptyMaster != nil {
			if downstream == nil {
				downstream = ptyMaster
			} else {
				downstream = io.MultiWriter(downstream, ptyMaster)
			}
			cmd.Stdin = ptyMaster
		}

		watcher := newTokenWatcher("STUI_READY", func() {
			s.markConnected(run)
		}, downstream)

		cmd.Stdout = watcher
		cmd.Stderr = watcher
	}

	if err := cmd.Start(); err != nil {
		s.mu.Lock()
		s.State = StateDisconnected
		s.Cmd = nil
		s.mu.Unlock()
		s.emitState(StateDisconnected, err)
		log.Printf("[master:%s] Failed to start master process: %v", s.Host, err)
		return fmt.Errorf("failed to start master ssh process: %w", err)
	}

	log.Printf("[master:%s] Master process started with PID %d", s.Host, cmd.Process.Pid)

	s.mu.Lock()
	s.Cmd = cmd
	s.mu.Unlock()

	// 1. Fallback socket check polling goroutine
	go s.pollReadiness(run)

	// 2. Lifecycle supervision goroutine
	go s.monitorProcess(run, cmd)

	return nil
}

// MarkReady externally signals that the master connection is established,
// e.g. because a PTY-attached caller observed the STUI_READY token in the
// terminal stream. Safe to call multiple times and from any goroutine.
func (s *MasterSession) MarkReady() {
	s.mu.RLock()
	run := s.run
	s.mu.RUnlock()
	if run != nil {
		s.markConnected(run)
	}
}

// markConnected transitions state to Connected upon detecting readiness.
// It is a no-op if the given run is no longer the current one (e.g. after a
// stop/reconnect cycle), so stale callbacks from a previous run are ignored.
func (s *MasterSession) markConnected(run *sessionRun) {
	run.readyOnce.Do(func() {
		s.mu.Lock()
		if s.run != run {
			s.mu.Unlock()
			return
		}
		log.Printf("[master:%s] Control socket ready and verified, transitioning to Connected", s.Host)
		if s.State == StateConnecting {
			s.State = StateConnected
			s.mu.Unlock()
			s.emitState(StateConnected, nil)
		} else {
			s.mu.Unlock()
		}
		close(run.readyChan)
	})
}

// pollReadiness repeatedly checks socket readiness during the connecting phase.
func (s *MasterSession) pollReadiness(run *sessionRun) {
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-run.ctx.Done():
			return
		case <-run.readyChan:
			return
		case <-run.waitDone:
			return
		case <-ticker.C:
			if err := s.Check(); err == nil {
				s.markConnected(run)
				return
			}
		}
	}
}

// monitorProcess waits for process termination and emits state updates.
func (s *MasterSession) monitorProcess(run *sessionRun, cmd *exec.Cmd) {
	waitErr := cmd.Wait()

	s.mu.Lock()
	wasStopped := s.stopped
	oldState := s.State
	s.Cmd = nil
	s.mu.Unlock()

	log.Printf("[master:%s] Process exited (err=%v, wasStopped=%v, oldState=%v)", s.Host, waitErr, wasStopped, oldState)

	// Clean up socket file immediately upon exit
	_ = socket.Remove(s.SocketPath)
	close(run.waitDone)

	s.mu.Lock()
	if wasStopped {
		s.State = StateDisconnected
		s.mu.Unlock()
		s.emitState(StateDisconnected, nil)
	} else {
		s.State = StateLost
		s.mu.Unlock()
		// Only emit StateLost if we were connecting or connected
		if oldState == StateConnected || oldState == StateConnecting {
			s.emitState(StateLost, waitErr)
		}
	}
}

// Check queries the OpenSSH master socket health via `ssh -S <sock> -O check <host>`.
func (s *MasterSession) Check() error {
	if s.SocketPath == "" || !socket.Exists(s.SocketPath) {
		return ErrNotRunning
	}

	sshBin, err := s.GetSSHBinary()
	if err != nil {
		return err
	}

	env, err := s.buildEnv()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, sshBin, "-S", s.SocketPath, "-O", "check", s.Host)
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh -O check failed: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}

	return nil
}

// runControlExit issues `ssh -S <sock> -O exit <host>` for graceful control master shutdown.
func (s *MasterSession) runControlExit() error {
	sshBin, err := s.GetSSHBinary()
	if err != nil {
		return err
	}

	env, err := s.buildEnv()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, sshBin, "-S", s.SocketPath, "-O", "exit", s.Host)
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh -O exit failed: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Stop gracefully shuts down the master connection and cleans up sockets.
func (s *MasterSession) Stop() error {
	s.mu.Lock()
	if s.State == StateDisconnected {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	run := s.run
	cmd := s.Cmd
	s.mu.Unlock()

	log.Printf("[master:%s] Stopping master session (current state=%v)", s.Host, s.State)

	if run != nil && run.cancel != nil {
		run.cancel()
	}

	// 1. Issue graceful exit command
	if socket.Exists(s.SocketPath) {
		_ = s.runControlExit()
	}

	// 2. Wait for process termination with timeout
	if run != nil {
		waitDone := run.waitDone
		select {
		case <-waitDone:
			// Terminated cleanly
		case <-time.After(s.stopTimeout):
			// 3. Fallback SIGTERM
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			select {
			case <-waitDone:
			case <-time.After(500 * time.Millisecond):
				// 4. Fallback SIGKILL
				if cmd != nil && cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				<-waitDone
			}
		}
	}

	// 5. Final socket file cleanup
	_ = socket.Remove(s.SocketPath)

	s.mu.Lock()
	needsEmit := (s.State != StateDisconnected)
	s.State = StateDisconnected
	s.Cmd = nil
	s.mu.Unlock()

	if needsEmit {
		s.emitState(StateDisconnected, nil)
	}
	log.Printf("[master:%s] Master session stopped successfully", s.Host)
	return nil
}
