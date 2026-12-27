package master

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"os/exec"
	"strings"
	"sync"
	"time"

	"stui/internal/ssh/socket"
)

// Sentinel errors surfaced through StateUpdate.Err on the give-up path.
var (
	// ErrReconnectCancelled wraps the give-up error when the reconnect loop
	// was cancelled by the user (CancelReconnect) or a deliberate Stop.
	ErrReconnectCancelled = errors.New("reconnect cancelled")
	// ErrAuthRequired indicates silent (BatchMode) reconnect attempts cannot
	// succeed: ssh either demanded interactive input or refused agent/key
	// auth repeatedly. The session lands in StateLost so the user can run
	// the interactive connecting flow manually.
	ErrAuthRequired = errors.New("reconnect requires interactive authentication")
)

// ReconnectPolicy configures the automatic reconnect supervisor of a
// MasterSession. Zero-valued fields fall back to DefaultReconnectPolicy.
type ReconnectPolicy struct {
	// Enabled turns the supervisor on. When false (the package default), an
	// unexpected drop behaves exactly as before: StateLost, no retries.
	Enabled bool

	// MaxAttempts is the maximum number of reconnect attempts before giving
	// up (default 10).
	MaxAttempts int
	// MaxSeconds caps the total reconnect window; whichever comes first
	// between MaxAttempts and MaxSeconds wins (default 300).
	MaxSeconds int
	// BaseDelay is the first backoff step; it doubles per attempt up to
	// MaxDelay, with ±20% jitter (default 1s).
	BaseDelay time.Duration
	// MaxDelay caps the backoff (default 30s).
	MaxDelay time.Duration
	// AttemptTimeout bounds a single reconnect attempt: the master must bring
	// its control socket up within this window or the attempt fails (default 15s).
	AttemptTimeout time.Duration
	// SilentAuthFailures is how many consecutive auth-refused attempts are
	// tolerated before escalating to ErrAuthRequired (default 3). An attempt
	// whose stderr shows an interactive prompt marker escalates immediately.
	SilentAuthFailures int
}

// DefaultReconnectPolicy returns the shipped defaults for the supervisor.
func DefaultReconnectPolicy() ReconnectPolicy {
	return ReconnectPolicy{
		Enabled:            true,
		MaxAttempts:        10,
		MaxSeconds:         300,
		BaseDelay:          time.Second,
		MaxDelay:           30 * time.Second,
		AttemptTimeout:     15 * time.Second,
		SilentAuthFailures: 3,
	}
}

// normalized returns the policy with every zero/negative field replaced by
// its default.
func (p ReconnectPolicy) normalized() ReconnectPolicy {
	d := DefaultReconnectPolicy()
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = d.MaxAttempts
	}
	if p.MaxSeconds <= 0 {
		p.MaxSeconds = d.MaxSeconds
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = d.BaseDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = d.MaxDelay
	}
	if p.AttemptTimeout <= 0 {
		p.AttemptTimeout = d.AttemptTimeout
	}
	if p.SilentAuthFailures <= 0 {
		p.SilentAuthFailures = d.SilentAuthFailures
	}
	return p
}

func randFloat() float64 { return rand.Float64() }

// ComputeBackoff returns the backoff delay for the given attempt (1-based):
// BaseDelay doubled per attempt, capped at MaxDelay, with ±20% jitter. rnd
// yields values in [0,1) and is injectable for deterministic tests.
func ComputeBackoff(attempt int, p ReconnectPolicy, rnd func() float64) time.Duration {
	p = p.normalized()
	if attempt < 1 {
		attempt = 1
	}
	delay := p.BaseDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= p.MaxDelay {
			delay = p.MaxDelay
			break
		}
	}
	if delay > p.MaxDelay {
		delay = p.MaxDelay
	}
	// ±20% jitter: multiply by [0.8, 1.2)
	if rnd != nil {
		delay = time.Duration(float64(delay) * (0.8 + 0.4*rnd()))
	}
	if delay < 0 {
		delay = 0
	}
	return delay
}

// Auth markers used by the reconnect heuristic. The heuristic (documented in
// TASK-auto-reconnect.md): silent attempts always run BatchMode, so a prompt
// can never actually be answered. If ssh's output shows it *wanted* a prompt
// (password / passphrase / host-key question), retrying silently is pointless
// and the supervisor escalates immediately. "Permission denied" is treated as
// a silent auth refusal: it is retried with backoff up to SilentAuthFailures
// times (agent/key glitches exist), then escalated. Any other failure
// (network unreachable, timeout, DNS) keeps retrying until the policy limit.
var (
	promptMarkers = []string{
		"password:",
		"passphrase",
		"permanently added", // host key confirmation prompt
		"are you sure you want to continue connecting",
	}
	authFailureMarkers = []string{
		"permission denied",
		"authfail",
		"no supported authentication methods available",
	}
)

// ReconnectAuthState classifies reconnect attempt output: promptNeeded
// reports that ssh demanded interactive input, authDenied that authentication
// was refused. Both may be false (plain network failure).
func ReconnectAuthState(output string) (promptNeeded bool, authDenied bool) {
	lower := strings.ToLower(output)
	for _, m := range promptMarkers {
		if strings.Contains(lower, m) {
			return true, false
		}
	}
	for _, m := range authFailureMarkers {
		if strings.Contains(lower, m) {
			return false, true
		}
	}
	return false, false
}

// startReconnectLoop launches the reconnect supervisor for an already-observed
// unexpected drop. The caller must have decided the policy is enabled and set
// the state to StateReconnecting. Idempotent: a running loop is left alone.
func (s *MasterSession) startReconnectLoop(cause error) {
	s.mu.Lock()
	if s.reconnecting {
		s.mu.Unlock()
		return
	}
	s.reconnecting = true
	s.reconnectAttemptN = 0
	base := s.lastCtx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	s.reconnectCancel = cancel
	policy := s.reconnectPolicy
	sleepFn := s.reconnectSleep
	rndFn := s.reconnectRand
	s.mu.Unlock()

	go s.reconnectLoop(ctx, cancel, policy, sleepFn, rndFn, cause)
}

// reconnectLoop is the supervisor state machine:
//
//	Reconnecting(N) --attempt up--> Connected (Revived)
//	Reconnecting(N) --failure, backoff--> Reconnecting(N+1)
//	Reconnecting(N) --policy limit / prompt needed / repeated auth refusal--> Lost
//	Reconnecting(N) --CancelReconnect/Stop--> Lost (cancelled) or silent Disconnected
func (s *MasterSession) reconnectLoop(
	ctx context.Context,
	cancel context.CancelFunc,
	policy ReconnectPolicy,
	sleepFn func(time.Duration) bool,
	rndFn func() float64,
	cause error,
) {
	defer cancel()
	p := policy.normalized()
	started := time.Now()
	var lastErr error

	log.Printf("[master:%s] Reconnect supervisor engaged after drop: %v (max %d attempts / %ds)",
		s.Host, cause, p.MaxAttempts, p.MaxSeconds)

	authFailures := 0

	for attempt := 1; attempt <= p.MaxAttempts; attempt++ {
		if time.Since(started) > time.Duration(p.MaxSeconds)*time.Second {
			lastErr = fmt.Errorf("reconnect window of %ds elapsed", p.MaxSeconds)
			break
		}

		delay := ComputeBackoff(attempt, p, rndFn)
		s.mu.Lock()
		s.reconnectAttemptN = attempt
		s.mu.Unlock()

		// Announce the attempt so the UI can show "Reconnecting (N/M)".
		s.emitStateFull(StateUpdate{
			Host:    s.Host,
			State:   StateReconnecting,
			Err:     lastErr,
			Attempt: attempt,
		})

		if !sleepFn(delay) || ctx.Err() != nil {
			// Cancelled (CancelReconnect or deliberate Stop).
			if s.finishReconnect() {
				s.emitStateFull(StateUpdate{Host: s.Host, State: StateLost, Err: ErrReconnectCancelled})
			}
			return
		}

		// Socket hygiene: a fresh master must not be blocked by a leftover
		// socket file from the dead one.
		if err := socket.Remove(s.SocketPath); err != nil {
			log.Printf("[master:%s] Reconnect attempt %d: socket cleanup failed: %v", s.Host, attempt, err)
		}

		out, err := s.reconnectAttempt(ctx, p)
		if err == nil {
			downtime := time.Since(started)
			s.mu.Lock()
			s.reconnecting = false
			s.reconnectCancel = nil
			s.reconnectAttemptN = 0
			s.State = StateConnected
			s.mu.Unlock()
			log.Printf("[master:%s] Reconnected after %d attempt(s), downtime %s", s.Host, attempt, downtime.Round(100*time.Millisecond))
			s.emitStateFull(StateUpdate{
				Host:     s.Host,
				State:    StateConnected,
				Attempt:  attempt,
				Revived:  true,
				Downtime: downtime,
			})
			return
		}
		lastErr = err
		log.Printf("[master:%s] Reconnect attempt %d/%d failed: %v", s.Host, attempt, p.MaxAttempts, err)

		promptNeeded, authDenied := ReconnectAuthState(out)
		if promptNeeded {
			// Retrying silently cannot answer an interactive prompt: escalate
			// immediately instead of burning attempts.
			lastErr = fmt.Errorf("%w: ssh requested interactive input", ErrAuthRequired)
			break
		}
		if authDenied {
			authFailures++
			if authFailures >= p.SilentAuthFailures {
				lastErr = fmt.Errorf("%w: %d consecutive auth failures", ErrAuthRequired, authFailures)
				break
			}
		} else {
			authFailures = 0
		}
	}

	if s.finishReconnect() {
		if lastErr == nil {
			lastErr = errors.New("reconnect attempts exhausted")
		}
		s.emitStateFull(StateUpdate{Host: s.Host, State: StateLost, Err: lastErr})
	}
}

// finishReconnect resets the supervisor flags and state to StateLost, and
// reports whether the caller should emit the terminal StateLost event. When
// the session was deliberately stopped it returns false: Stop already drives
// the state machine to Disconnected, and emitting anything here would race it.
func (s *MasterSession) finishReconnect() bool {
	s.mu.Lock()
	s.reconnecting = false
	s.reconnectCancel = nil
	s.reconnectAttemptN = 0
	stopped := s.stopped
	if stopped {
		s.mu.Unlock()
		return false
	}
	// Whether cancelled or given up, the session lands in StateLost (the
	// caller emits StateLost with the reason); set the state here so
	// GetState reflects reality immediately.
	s.State = StateLost
	s.Cmd = nil
	s.mu.Unlock()
	return true
}

// syncBuffer is a concurrency-safe bytes.Buffer: the attempt goroutine writes
// ssh output while the polling loop tail-reads it for auth diagnostics.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// tail returns at most the last n bytes written.
func (b *syncBuffer) tail(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	data := b.buf.Bytes()
	if len(data) > n {
		data = data[len(data)-n:]
	}
	return string(data)
}

// reconnectAttempt performs one silent reconnect attempt: it launches the
// master with BatchMode=yes (no prompts, agent/key auth only), waits for the
// control socket to come up within the attempt timeout, and on success takes
// over lifecycle supervision of the new process. It returns the captured ssh
// output (for the auth heuristic) and an error on failure.
func (s *MasterSession) reconnectAttempt(ctx context.Context, p ReconnectPolicy) (string, error) {
	sshBin, err := s.GetSSHBinary()
	if err != nil {
		return "", fmt.Errorf("failed to locate ssh binary: %w", err)
	}
	env, err := s.buildEnv()
	if err != nil {
		return "", fmt.Errorf("failed to construct environment: %w", err)
	}

	args := s.buildMasterArgs("-o", "BatchMode=yes")
	out := &syncBuffer{}

	cmd := exec.CommandContext(ctx, sshBin, args...)
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out

	log.Printf("[master:%s] Reconnect attempt: %s %s", s.Host, sshBin, strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		return out.tail(512), fmt.Errorf("failed to start reconnect master: %w", err)
	}

	// A single Wait owns the process lifecycle: its result is parked in the
	// run's waitCh and picked up by monitorProcess after a successful handoff.
	waitCh := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		waitCh <- err
		done <- err
	}()

	deadline := time.After(p.AttemptTimeout)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			<-done
			return out.tail(512), ErrReconnectCancelled
		case waitErr := <-done:
			return out.tail(512), fmt.Errorf("reconnect master exited before socket was ready: %v (output: %s)", waitErr, out.tail(256))
		case <-deadline:
			_ = cmd.Process.Kill()
			<-done
			return out.tail(512), fmt.Errorf("reconnect attempt timed out after %s", p.AttemptTimeout)
		case <-tick.C:
			// Check() shells out to `ssh -O check`; when it passes the master
			// is fully up and can be supervised from here on.
			if s.Check() == nil {
				run := &sessionRun{
					readyChan: make(chan struct{}),
					waitDone:  make(chan struct{}),
					waitCh:    waitCh,
				}
				close(run.readyChan)
				run.ctx, run.cancel = context.WithCancel(ctx)
				s.mu.Lock()
				s.run = run
				s.Cmd = cmd
				s.State = StateConnected
				s.mu.Unlock()
				go s.monitorProcess(run, cmd)
				return out.tail(256), nil
			}
		}
	}
}
