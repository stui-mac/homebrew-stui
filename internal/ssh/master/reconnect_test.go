package master

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stui/internal/ssh/socket"
)

// createReconnectMockSSH builds a mock ssh whose master startup mode is
// selected by MOCK_SSH_MODE, logs every invocation's argv to $STUI_ARGLOG,
// and supports the modes needed by the reconnect tests:
//
//	success        - touch socket, echo STUI_READY, stay alive (revival target)
//	refused        - exit immediately with a network-style error (retryable)
//	auth_fail      - exit immediately with "Permission denied" (auth marker)
//	prompt         - exit immediately after emitting a password prompt
func createReconnectMockSSH(t *testing.T, dir string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, "reconnect_ssh.sh")
	script := `#!/bin/sh

MODE="${MOCK_SSH_MODE:-success}"
SOCK=""
IS_CHECK=0
HOST=""

if [ -n "$STUI_ARGLOG" ]; then
    echo "CALL: $@" >> "$STUI_ARGLOG"
fi

while [ $# -gt 0 ]; do
    case "$1" in
        -S)
            SOCK="$2"
            shift 2
            ;;
        -O)
            if [ "$2" = "check" ]; then IS_CHECK=1; fi
            shift 2
            ;;
        -*)
            shift
            ;;
        *)
            HOST="$1"
            shift
            ;;
    esac
done

if [ "$IS_CHECK" = "1" ]; then
    if [ -n "$SOCK" ] && [ -e "$SOCK" ]; then
        echo "Master running (pid=$$)"
        exit 0
    fi
    echo "Control socket connect: No such file or directory" >&2
    exit 255
fi

case "$MODE" in
    refused)
        echo "ssh: connect to host $HOST port 22: Connection refused" >&2
        exit 255
        ;;
    auth_fail)
        echo "Permission denied (publickey,password)." >&2
        exit 255
        ;;
    prompt)
        echo "host user@host:~" >&2
        echo "user@host's password:" >&2
        exit 255
        ;;
    success|*)
        touch "$SOCK"
        echo "STUI_READY"
        trap 'rm -f "$SOCK"; exit 0' TERM INT
        while [ -e "$SOCK" ]; do
            sleep 0.02 >/dev/null 2>&1
        done
        exit 0
        ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write mock ssh: %v", err)
	}
	return scriptPath
}

// instantPolicy returns a fast test policy: no real backoff waits.
func instantPolicy(maxAttempts int) ReconnectPolicy {
	p := DefaultReconnectPolicy()
	p.Enabled = true
	p.MaxAttempts = maxAttempts
	p.MaxSeconds = 60
	p.BaseDelay = time.Millisecond
	p.MaxDelay = 2 * time.Millisecond
	p.AttemptTimeout = 2 * time.Second
	p.SilentAuthFailures = 3
	return p
}

// drainStates collects StateUpdates until the channel is quiet for a while.
func drainStates(t *testing.T, s *MasterSession, timeout time.Duration) []StateUpdate {
	t.Helper()
	var updates []StateUpdate
	deadline := time.After(timeout)
	quiet := time.NewTimer(150 * time.Millisecond)
	for {
		select {
		case u := <-s.StateChan:
			updates = append(updates, u)
			quiet.Reset(150 * time.Millisecond)
		case <-quiet.C:
			return updates
		case <-deadline:
			return updates
		}
	}
}

func waitForState(t *testing.T, s *MasterSession, want State, timeout time.Duration) StateUpdate {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case u := <-s.StateChan:
			if u.State == want {
				return u
			}
		case <-deadline:
			t.Fatalf("timed out waiting for state %v (got state now %v)", want, s.GetState())
		}
	}
}

// TestBackoffSequenceAndBounds verifies doubling, capping and ±20% jitter.
func TestBackoffSequenceAndBounds(t *testing.T) {
	p := ReconnectPolicy{BaseDelay: time.Second, MaxDelay: 5 * time.Second}
	noJitter := func() float64 { return 0.5 } // multiplier exactly 1.0

	seq := []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i, want := range seq {
		attempt := i + 1
		got := ComputeBackoff(attempt, p, noJitter)
		if got != want {
			t.Errorf("attempt %d: backoff = %v, want %v", attempt, got, want)
		}
	}

	// Jitter bounds: delay stays within [0.8x, 1.2x) of the capped step.
	base := ComputeBackoff(2, p, func() float64 { return 0 })
	if base < 1600*time.Millisecond || base >= 2400*time.Millisecond {
		t.Errorf("jitter low bound violated: %v not in [1.6s, 2.4s)", base)
	}
	high := ComputeBackoff(2, p, func() float64 { return 0.999 })
	if high < 1600*time.Millisecond || high > 2400*time.Millisecond {
		t.Errorf("jitter high bound violated: %v not in [1.6s, 2.4s]", high)
	}
}

// TestReconnectAuthStateHeuristic covers the prompt-vs-refusal-vs-network
// classification driving the escalation policy.
func TestReconnectAuthStateHeuristic(t *testing.T) {
	cases := []struct {
		output string
		prompt bool
		denied bool
	}{
		{"user@host's password:", true, false},
		{"Enter passphrase for key '/id':", true, false},
		{"Permission denied (publickey).", false, true},
		{"Permission denied, please try again.", false, true},
		{"ssh: connect to host h port 22: Connection refused", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		p, d := ReconnectAuthState(c.output)
		if p != c.prompt || d != c.denied {
			t.Errorf("ReconnectAuthState(%q) = (%v, %v), want (%v, %v)", c.output, p, d, c.prompt, c.denied)
		}
	}
}

// TestReconnectLoopDropsThenRevives: kill the live master, the supervisor
// reconnects with the same command (BatchMode + on-login forward flags), and
// emits StateReconnecting followed by a Revived StateConnected.
func TestReconnectLoopDropsThenRevives(t *testing.T) {
	dir := createTempDir(t, "stui-rc-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)
	argLog := filepath.Join(dir, "argv.log")

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, err := socket.PathForHostInDir(sockDir, "revive-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	policy := instantPolicy(5)
	var delays []time.Duration
	session, err := NewSession("revive-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithExtraArgs("-L", "9000:localhost:9000"),
		WithExtraEnv("STUI_ARGLOG="+argLog),
		WithReconnectPolicy(policy),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	// Record backoff delays without actually sleeping.
	session.reconnectSleep = func(d time.Duration) bool {
		delays = append(delays, d)
		return true
	}

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)
	_ = drainStates(t, session, 300*time.Millisecond)

	// Simulate a network blip: kill the master process outright.
	if proc := session.Process(); proc != nil {
		_ = proc.Kill()
	}

	revived := waitForState(t, session, StateConnected, 10*time.Second)
	if !revived.Revived {
		t.Errorf("expected Revived flag on reconnect StateConnected, got %+v", revived)
	}
	if revived.Attempt < 1 {
		t.Errorf("expected attempt >= 1 on revived update, got %d", revived.Attempt)
	}
	if revived.Downtime <= 0 {
		t.Errorf("expected positive downtime, got %v", revived.Downtime)
	}
	if session.GetState() != StateConnected || session.IsReconnecting() {
		t.Errorf("post-revive state wrong: %v reconnecting=%v", session.GetState(), session.IsReconnecting())
	}
	if len(delays) == 0 {
		t.Error("expected backoff sleeps to be recorded")
	}

	// The relaunched master must carry BatchMode and the on-login forward flag.
	argv, err := os.ReadFile(argLog)
	if err != nil {
		t.Fatalf("no argv log: %v", err)
	}
	relaunch := string(argv)
	if !strings.Contains(relaunch, "BatchMode=yes") {
		t.Errorf("relaunch missing BatchMode=yes:\n%s", relaunch)
	}
	if !strings.Contains(relaunch, "-L 9000:localhost:9000") {
		t.Errorf("relaunch missing on-login forward flag:\n%s", relaunch)
	}

	_ = session.Stop()
}

// TestReconnectLoopReconnectingStateEmitted: an attempt in progress surfaces
// StateReconnecting with the attempt number for the badge.
func TestReconnectLoopReconnectingStateEmitted(t *testing.T) {
	dir := createTempDir(t, "stui-rc2-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, _ := socket.PathForHostInDir(sockDir, "reconnecting-host")

	policy := instantPolicy(3)
	session, err := NewSession("reconnecting-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithReconnectPolicy(policy),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)
	_ = drainStates(t, session, 300*time.Millisecond)

	// Make every reconnect attempt fail (network refused) and give up fast.
	_ = os.Setenv("MOCK_SSH_MODE", "refused")
	t.Cleanup(func() { _ = os.Unsetenv("MOCK_SSH_MODE") })

	if proc := session.Process(); proc != nil {
		_ = proc.Kill()
	}

	waitForState(t, session, StateReconnecting, 3*time.Second)
	// Wait for the supervisor to burn through its attempts and give up.
	gaveUp := waitForState(t, session, StateLost, 10*time.Second)
	if gaveUp.Err == nil {
		t.Error("expected give-up error on StateLost")
	}
	updates := drainStates(t, session, 300*time.Millisecond)
	_ = updates
	if session.IsReconnecting() {
		t.Error("supervisor should not be running after give-up")
	}
	_ = session.Stop()
}

// TestReconnectGiveUpAfterMaxAttempts: the loop stops after MaxAttempts and
// lands in StateLost exactly once.
func TestReconnectGiveUpAfterMaxAttempts(t *testing.T) {
	dir := createTempDir(t, "stui-rc3-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, _ := socket.PathForHostInDir(sockDir, "giveup-host")

	policy := instantPolicy(3)
	session, _ := NewSession("giveup-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithReconnectPolicy(policy),
	)
	session.reconnectSleep = func(d time.Duration) bool { return true }

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)
	_ = drainStates(t, session, 300*time.Millisecond)

	_ = os.Setenv("MOCK_SSH_MODE", "refused")
	t.Cleanup(func() { _ = os.Unsetenv("MOCK_SSH_MODE") })

	if proc := session.Process(); proc != nil {
		_ = proc.Kill()
	}

	// Collect until the supervisor gives up: exactly MaxAttempts
	// StateReconnecting events, then one terminal StateLost with a reason.
	reconnects := 0
	var gaveUp StateUpdate
	gotLost := false
	deadline := time.After(10 * time.Second)
	for !gotLost {
		select {
		case u := <-session.StateChan:
			switch u.State {
			case StateReconnecting:
				reconnects++
			case StateLost:
				gaveUp = u
				gotLost = true
			}
		case <-deadline:
			t.Fatalf("timed out collecting reconnect events (reconnects=%d, lost=%v)", reconnects, gotLost)
		}
	}
	if reconnects != policy.MaxAttempts {
		t.Errorf("expected %d reconnect attempts, saw %d", policy.MaxAttempts, reconnects)
	}
	if gaveUp.Err == nil {
		t.Error("expected error on give-up StateLost")
	}
	_ = session.Stop()
}

// TestReconnectAuthEscalation: repeated auth refusals escalate to
// ErrAuthRequired instead of burning all attempts; a prompt marker escalates
// immediately.
func TestReconnectAuthEscalation(t *testing.T) {
	dir := createTempDir(t, "stui-rc4-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	runCase := func(name, mode string, silentAuthFailures, maxAttempts int) StateUpdate {
		t.Helper()
		sockPath, _ := socket.PathForHostInDir(sockDir, name)
		policy := instantPolicy(maxAttempts)
		policy.SilentAuthFailures = silentAuthFailures
		session, _ := NewSession(name,
			WithSSHBinary(mockSSH),
			WithSocketPath(sockPath),
			WithPollInterval(20*time.Millisecond),
			WithStopTimeout(500*time.Millisecond),
			WithReconnectPolicy(policy),
		)
		session.reconnectSleep = func(d time.Duration) bool { return true }

		if err := session.Start(context.Background(), nil); err != nil {
			t.Fatalf("%s: Start failed: %v", name, err)
		}
		waitForState(t, session, StateConnected, 3*time.Second)
		_ = drainStates(t, session, 200*time.Millisecond)

		_ = os.Setenv("MOCK_SSH_MODE", mode)
		if proc := session.Process(); proc != nil {
			_ = proc.Kill()
		}

		lost := waitForState(t, session, StateLost, 10*time.Second)
		_ = os.Unsetenv("MOCK_SSH_MODE")
		_ = session.Stop()
		return lost
	}

	// auth_fail + SilentAuthFailures=2: escalate after 2 refusals (fewer
	// than MaxAttempts=10).
	lost := runCase("auth-escalate-host", "auth_fail", 2, 10)
	if !errors.Is(lost.Err, ErrAuthRequired) {
		t.Errorf("expected ErrAuthRequired after repeated auth refusals, got %v", lost.Err)
	}

	// prompt marker: escalate immediately on the first attempt.
	lost = runCase("prompt-escalate-host", "prompt", 3, 10)
	if !errors.Is(lost.Err, ErrAuthRequired) {
		t.Errorf("expected immediate ErrAuthRequired on prompt marker, got %v", lost.Err)
	}
}

// TestReconnectCancelledMidLoop: CancelReconnect during the backoff sleep
// terminates the loop with StateLost(ErrReconnectCancelled).
func TestReconnectCancelledMidLoop(t *testing.T) {
	dir := createTempDir(t, "stui-rc5-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, _ := socket.PathForHostInDir(sockDir, "cancel-host")

	policy := instantPolicy(10)
	session, _ := NewSession("cancel-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithReconnectPolicy(policy),
	)

	sleepEntered := make(chan struct{})
	release := make(chan struct{})
	session.reconnectSleep = func(d time.Duration) bool {
		select {
		case sleepEntered <- struct{}{}:
		default:
		}
		<-release // block the loop until the test cancels
		return true
	}

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)
	_ = drainStates(t, session, 200*time.Millisecond)

	_ = os.Setenv("MOCK_SSH_MODE", "refused")
	t.Cleanup(func() { _ = os.Unsetenv("MOCK_SSH_MODE") })

	if proc := session.Process(); proc != nil {
		_ = proc.Kill()
	}

	select {
	case <-sleepEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("supervisor never reached the backoff sleep")
	}
	session.CancelReconnect()
	close(release)

	lost := waitForState(t, session, StateLost, 5*time.Second)
	if !errors.Is(lost.Err, ErrReconnectCancelled) {
		t.Errorf("expected ErrReconnectCancelled, got %v", lost.Err)
	}
	_ = session.Stop()
}

// TestDeliberateStopNeverReconnects: Stop() while connected must never
// trigger the supervisor, even with a policy enabled (wasStopped regression).
func TestDeliberateStopNeverReconnects(t *testing.T) {
	dir := createTempDir(t, "stui-rc6-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, _ := socket.PathForHostInDir(sockDir, "stop-host")

	session, _ := NewSession("stop-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithReconnectPolicy(instantPolicy(5)),
	)
	slept := false
	session.reconnectSleep = func(d time.Duration) bool { slept = true; return true }

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)

	if err := session.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	time.Sleep(300 * time.Millisecond)
	if slept {
		t.Error("deliberate stop triggered the reconnect supervisor")
	}
	if session.GetState() != StateDisconnected {
		t.Errorf("expected Disconnected after stop, got %v", session.GetState())
	}
	for _, u := range drainStates(t, session, 200*time.Millisecond) {
		if u.State == StateReconnecting || u.State == StateLost {
			t.Errorf("unexpected state %v after deliberate stop", u.State)
		}
	}
}

// TestReconnectSocketHygiene: a stale socket file left at drop time is
// removed before the retry launches a new master.
func TestReconnectSocketHygiene(t *testing.T) {
	dir := createTempDir(t, "stui-rc7-*")
	defer os.RemoveAll(dir)
	mockSSH := createReconnectMockSSH(t, dir)

	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, _ := socket.PathForHostInDir(sockDir, "hygiene-host")

	session, _ := NewSession("hygiene-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
		WithReconnectPolicy(instantPolicy(1)),
	)

	sleepEntered := make(chan struct{})
	release := make(chan struct{})
	session.reconnectSleep = func(d time.Duration) bool {
		select {
		case sleepEntered <- struct{}{}:
		default:
		}
		<-release
		return true
	}

	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForState(t, session, StateConnected, 3*time.Second)
	_ = drainStates(t, session, 200*time.Millisecond)

	_ = os.Setenv("MOCK_SSH_MODE", "refused")
	t.Cleanup(func() { _ = os.Unsetenv("MOCK_SSH_MODE") })

	if proc := session.Process(); proc != nil {
		_ = proc.Kill()
	}

	<-sleepEntered // supervisor is in the backoff, about to retry
	// Drop a decoy socket file in the window between the old master dying and
	// the retry starting; the supervisor must clear it before relaunching.
	_ = os.WriteFile(sockPath, []byte("decoy"), 0600)
	if !socket.Exists(sockPath) {
		t.Fatal("decoy socket file was not created")
	}
	close(release)

	waitForState(t, session, StateLost, 10*time.Second) // refuse mode: gives up after 1 attempt
	if socket.Exists(sockPath) {
		t.Error("stale socket file survived the reconnect attempt")
	}
	_ = session.Stop()
}

// TestReconnectPolicyNormalized covers zero-value defaults.
func TestReconnectPolicyNormalized(t *testing.T) {
	p := ReconnectPolicy{}.normalized()
	d := DefaultReconnectPolicy()
	if p.MaxAttempts != d.MaxAttempts || p.MaxSeconds != d.MaxSeconds ||
		p.BaseDelay != d.BaseDelay || p.MaxDelay != d.MaxDelay ||
		p.AttemptTimeout != d.AttemptTimeout || p.SilentAuthFailures != d.SilentAuthFailures {
		t.Errorf("normalized policy does not match defaults: %+v", p)
	}
}

var _ = fmt.Sprintf
