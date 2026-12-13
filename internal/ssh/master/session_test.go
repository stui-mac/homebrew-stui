package master

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"stui/internal/ssh/socket"
)

func createTempDir(t *testing.T, prefix string) string {
	d, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	return d
}

// createMockSSH creates an executable script that mocks OpenSSH master behavior.
func createMockSSH(t *testing.T, dir string) string {
	scriptPath := filepath.Join(dir, "mock_ssh.sh")
	scriptContent := `#!/bin/sh

MODE="${MOCK_SSH_MODE:-success}"
SOCK=""
IS_CHECK=0
IS_EXIT=0
HOST=""

while [ $# -gt 0 ]; do
    case "$1" in
        -S)
            SOCK="$2"
            shift 2
            ;;
        -O)
            case "$2" in
                check)
                    IS_CHECK=1
                    ;;
                exit)
                    IS_EXIT=1
                    ;;
            esac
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
    else
        echo "Control socket connect: No such file or directory" >&2
        exit 255
    fi
fi

if [ "$IS_EXIT" = "1" ]; then
    if [ -n "$SOCK" ] && [ -e "$SOCK" ]; then
        rm -f "$SOCK"
        echo "Exit request sent."
        exit 0
    else
        echo "Control socket connect: No such file or directory" >&2
        exit 255
    fi
fi

# Master startup mode
case "$MODE" in
    auth_fail)
        echo "Permission denied (publickey)." >&2
        exit 255
        ;;
    polling_ready)
        touch "$SOCK"
        trap 'rm -f "$SOCK"; exit 0' TERM INT
        while true; do
            sleep 0.05 >/dev/null 2>&1
        done
        ;;
    hang)
        trap '' TERM
        touch "$SOCK"
        echo "STUI_READY"
        while true; do
            sleep 0.05 >/dev/null 2>&1
        done
        ;;
    success|*)
        touch "$SOCK"
        echo "Connecting to $HOST..."
        echo "STUI_READY"
        trap 'rm -f "$SOCK"; exit 0' TERM INT
        while [ -e "$SOCK" ]; do
            sleep 0.05 >/dev/null 2>&1
        done
        exit 0
        ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(scriptContent), 0755); err != nil {
		t.Fatalf("Failed to create mock ssh script: %v", err)
	}
	return scriptPath
}

func TestMasterSession_FastConnectionAndGracefulStop(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "test-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("test-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(500*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	if session.GetState() != StateDisconnected {
		t.Errorf("Initial state should be Disconnected, got %v", session.GetState())
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Expect Connecting -> Connected transitions
	stateEvents := make([]State, 0)
	done := make(chan struct{})

	go func() {
		for update := range session.StateChan {
			stateEvents = append(stateEvents, update.State)
			if update.State == StateConnected {
				close(done)
				return
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for StateConnected. Events: %v", stateEvents)
	}

	if !session.IsConnected() {
		t.Errorf("Expected session to be connected")
	}

	// Verify Check() reports master is healthy
	if err := session.Check(); err != nil {
		t.Errorf("Check() failed on connected session: %v", err)
	}

	// Graceful stop
	if err := session.Stop(); err != nil {
		t.Errorf("Stop failed: %v", err)
	}

	// Verify state is Disconnected and socket file is removed
	time.Sleep(50 * time.Millisecond)
	if session.GetState() != StateDisconnected {
		t.Errorf("Expected state Disconnected after Stop, got %v", session.GetState())
	}

	if socket.Exists(sockPath) {
		t.Errorf("Socket file still exists after Stop: %s", sockPath)
	}
}

func TestMasterSession_AuthFailure(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-auth-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "auth-fail-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("auth-fail-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithExtraEnv("MOCK_SSH_MODE=auth_fail"),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Expect Connecting -> Lost transition
	lostReceived := make(chan struct{})
	go func() {
		for update := range session.StateChan {
			if update.State == StateLost {
				close(lostReceived)
				return
			}
		}
	}()

	select {
	case <-lostReceived:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for StateLost on auth failure")
	}

	if session.GetState() != StateLost {
		t.Errorf("Expected StateLost, got %v", session.GetState())
	}

	if socket.Exists(sockPath) {
		t.Errorf("Socket file should not exist after failure")
	}
}

func TestMasterSession_DropDetectionUnder100ms(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-drop-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "drop-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("drop-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Wait until Connected
	connected := make(chan struct{})
	go func() {
		for update := range session.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
		}
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for Connected state")
	}

	// Externally kill the process and measure duration to StateLost
	lostChan := make(chan time.Duration, 1)
	go func() {
		for update := range session.StateChan {
			if update.State == StateLost {
				return
			}
		}
	}()

	killTime := time.Now()
	if proc := session.Process(); proc != nil {
		_ = proc.Signal(syscall.SIGKILL)
	}

	// Monitor when state becomes Lost
	var duration time.Duration
	timeout := time.After(500 * time.Millisecond)
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if session.GetState() == StateLost {
				duration = time.Since(killTime)
				lostChan <- duration
				goto Done
			}
		case <-timeout:
			t.Fatalf("Master drop was not detected within timeout (current state: %v)", session.GetState())
		}
	}

Done:
	if duration > 100*time.Millisecond {
		t.Errorf("Drop detection took %v, expected under 100ms", duration)
	}
}

func TestMasterSession_PollingFallbackReadiness(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-poll-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "poll-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	// In polling_ready mode, STUI_READY is NOT printed, readiness relies on ssh -O check polling
	session, err := NewSession("poll-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithExtraEnv("MOCK_SSH_MODE=polling_ready"),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer session.Stop()

	connected := make(chan struct{})
	go func() {
		for update := range session.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
		}
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for connected via fallback polling")
	}

	if !session.IsConnected() {
		t.Errorf("Expected session to be connected via polling fallback")
	}
}

func TestMasterSession_StaleSocketRecovery(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-stale-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "stale-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	// Create an orphaned stale socket file (regular file or closed socket)
	if err := os.WriteFile(sockPath, []byte("stale"), 0600); err != nil {
		t.Fatalf("Failed to create stale file: %v", err)
	}

	session, err := NewSession("stale-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	// Start should clean up stale socket and connect successfully
	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed with stale socket present: %v", err)
	}
	defer session.Stop()

	connected := make(chan struct{})
	go func() {
		for update := range session.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
		}
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for Connected state during stale recovery")
	}
}

func TestManager_MultiHostLifecycle(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-mgr-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	mgr := NewManager(nil,
		WithSSHBinary(mockSSH),
		WithPollInterval(20*time.Millisecond),
	)

	hosts := []string{"host1", "host2", "host3"}
	ctx := context.Background()

	for _, h := range hosts {
		sp, _ := socket.PathForHostInDir(sockDir, h)
		s, err := mgr.Start(ctx, h, nil, WithSocketPath(sp))
		if err != nil {
			t.Fatalf("Failed to start session for %s: %v", h, err)
		}
		if s.Host != h {
			t.Errorf("Host mismatch: expected %s, got %s", h, s.Host)
		}
	}

	if len(mgr.Sessions()) != 3 {
		t.Errorf("Expected 3 managed sessions, got %d", len(mgr.Sessions()))
	}

	// Stop single host
	if err := mgr.Stop("host2"); err != nil {
		t.Errorf("Stop host2 failed: %v", err)
	}

	s2, ok := mgr.GetSession("host2")
	if !ok || s2.GetState() != StateDisconnected {
		t.Errorf("Expected host2 to be disconnected")
	}

	// Stop all
	if err := mgr.StopAll(); err != nil {
		t.Errorf("StopAll failed: %v", err)
	}

	for _, s := range mgr.Sessions() {
		if s.GetState() != StateDisconnected {
			t.Errorf("Expected session %s to be disconnected after StopAll", s.Host)
		}
	}
}

func TestMasterSession_FallbackKillHangingProcess(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-kill-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "hang-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("hang-server",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithExtraEnv("MOCK_SSH_MODE=hang"),
		WithPollInterval(20*time.Millisecond),
		WithStopTimeout(200*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	connected := make(chan struct{})
	go func() {
		for update := range session.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
		}
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for Connected state")
	}

	// Stop should send SIGTERM, wait timeout, then send SIGKILL to terminate the hanging process
	stopStart := time.Now()
	if err := session.Stop(); err != nil {
		t.Errorf("Stop failed on hanging process: %v", err)
	}
	stopDuration := time.Since(stopStart)

	if stopDuration > 2*time.Second {
		t.Errorf("Stop took too long: %v", stopDuration)
	}

	if session.GetState() != StateDisconnected {
		t.Errorf("Expected Disconnected state, got %v", session.GetState())
	}
}

func TestMasterSession_WithConfigFile(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-cfg-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	cfgPath := filepath.Join(tempDir, "custom_stui_config")
	_ = os.WriteFile(cfgPath, []byte("Host test-host\n"), 0600)

	sockPath, err := socket.PathForHostInDir(sockDir, "test-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("test-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithConfigFile(cfgPath),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	if session.configFile != cfgPath {
		t.Errorf("expected configFile %q, got %q", cfgPath, session.configFile)
	}

	ctx := context.Background()
	if err := session.Start(ctx, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer session.Stop()

	// Wait for connected
	for update := range session.StateChan {
		if update.State == StateConnected {
			break
		}
	}

	if session.GetState() != StateConnected {
		t.Errorf("expected state StateConnected, got %v", session.GetState())
	}
}

func TestMasterSession_QuickDisconnectAndReconnect(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-reconnect-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "reconnect-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	session, err := NewSession("reconnect-host",
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	// 1. First connection
	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start 1 failed: %v", err)
	}

	for update := range session.StateChan {
		if update.State == StateConnected {
			break
		}
	}
	if session.GetState() != StateConnected {
		t.Fatalf("expected state StateConnected on 1st connect, got %v", session.GetState())
	}

	// 2. Disconnect
	if err := session.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if session.GetState() != StateDisconnected {
		t.Fatalf("expected state StateDisconnected, got %v", session.GetState())
	}

	// 3. Immediately reconnect on the same session object
	if err := session.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start 2 failed: %v", err)
	}
	defer session.Stop()

	connected := make(chan struct{})
	var sawStaleState State = StateDisconnected
	go func() {
		for update := range session.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
			if update.State == StateLost || update.State == StateDisconnected {
				sawStaleState = update.State
			}
		}
	}()

	select {
	case <-connected:
		// Success! Connected cleanly without getting tripped by stale Disconnected state
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for Reconnect StateConnected; sawStaleState=%v, currentState=%v", sawStaleState, session.GetState())
	}

	if session.GetState() != StateConnected {
		t.Errorf("expected state StateConnected on 2nd connect, got %v", session.GetState())
	}
}

func TestManager_QuickDisconnectAndReconnect(t *testing.T) {
	tempDir := createTempDir(t, "stui-mt-mgr-reconnect-*")
	defer os.RemoveAll(tempDir)

	mockSSH := createMockSSH(t, tempDir)
	sockDir := filepath.Join(tempDir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)

	sockPath, err := socket.PathForHostInDir(sockDir, "mgr-reconnect-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	opts := []Option{
		WithSSHBinary(mockSSH),
		WithSocketPath(sockPath),
		WithPollInterval(20 * time.Millisecond),
	}

	mgr := NewManager(nil, opts...)

	// 1. Start 1st session
	s1, err := mgr.Start(context.Background(), "mgr-reconnect-host", nil)
	if err != nil {
		t.Fatalf("Manager.Start 1 failed: %v", err)
	}
	for update := range s1.StateChan {
		if update.State == StateConnected {
			break
		}
	}

	// 2. Stop 1st session
	if err := mgr.Stop("mgr-reconnect-host"); err != nil {
		t.Fatalf("Manager.Stop failed: %v", err)
	}

	// 3. Immediately Start 2nd session via manager
	s2, err := mgr.Start(context.Background(), "mgr-reconnect-host", nil)
	if err != nil {
		t.Fatalf("Manager.Start 2 failed: %v", err)
	}
	defer mgr.StopAll()

	connected := make(chan struct{})
	go func() {
		for update := range s2.StateChan {
			if update.State == StateConnected {
				close(connected)
				return
			}
		}
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timeout waiting for Manager Reconnect StateConnected")
	}

	if s2.GetState() != StateConnected {
		t.Errorf("expected state StateConnected on 2nd manager connect, got %v", s2.GetState())
	}
}
