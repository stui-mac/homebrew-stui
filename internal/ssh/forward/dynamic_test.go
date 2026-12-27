package forward

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// mockSSHScript writes a fake ssh binary. It dumps its arguments (newline
// separated) to $STUI_MOCK_DUMP when set, and when invoked with -D it binds
// the requested port with python3 and blocks — mimicking a live dynamic
// forward long enough for the lifecycle tests.
func mockSSHScript(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for mock ssh -D listener")
	}
	script := `#!/bin/bash
if [ -n "$STUI_MOCK_DUMP" ]; then
  printf '%s\n' "$@" > "$STUI_MOCK_DUMP"
fi
prev=""
PORT=""
for a in "$@"; do
  if [ "$prev" = "-D" ]; then PORT="${a##*:}"; [ -z "$PORT" ] && PORT="$a"; fi
  prev="$a"
done
if [ -n "$PORT" ]; then
  exec python3 -c '
import socket, sys, threading, time
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1])))
s.listen(16)
def serve():
    while True:
        try:
            c, _ = s.accept()
            c.close()
        except OSError:
            return
threading.Thread(target=serve, daemon=True).start()
while True:
    time.sleep(0.1)
' "$PORT"
fi
exit 0
`
	path := filepath.Join(dir, "mock-ssh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock ssh: %v", err)
	}
	return path
}

func testSession(t *testing.T, sshBin string) *master.MasterSession {
	t.Helper()
	sess, err := master.NewSession("fwd-test-host",
		master.WithSSHBinary(sshBin),
		master.WithSocketPath(filepath.Join(t.TempDir(), "sock")),
	)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	return sess
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func portOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(port)), 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// TestDynamicEnableDisableLifecycle verifies the helper-process path: Enable
// starts a muxed -D helper, the proxy port comes up, Disable kills the helper
// and closes the port.
func TestDynamicEnableDisableLifecycle(t *testing.T) {
	dir := t.TempDir()
	sshBin := mockSSHScript(t, dir)
	dump := filepath.Join(dir, "args.txt")
	t.Setenv("STUI_MOCK_DUMP", dump)

	sess := testSession(t, sshBin)
	mgr := NewManager()
	rule := sshconfig.ForwardRule{Dynamic: true, ListenPort: freePort(t)}

	if err := mgr.Enable(sess, rule); err != nil {
		t.Fatalf("Enable(dynamic) failed: %v", err)
	}
	defer mgr.KillHelpers(sess.Host)

	if !mgr.HasHelpers(sess.Host) {
		t.Fatal("HasHelpers=false after Enable")
	}
	if !portOpen(rule.ListenPort) {
		t.Fatalf("proxy port %d not listening after Enable", rule.ListenPort)
	}

	args, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("read mock dump: %v", err)
	}
	argStr := string(args)
	for _, want := range []string{"-N", "-D", rule.Spec(), sess.Host} {
		if !strings.Contains(argStr, want) {
			t.Errorf("helper args missing %q:\n%s", want, argStr)
		}
	}
	if strings.Contains(argStr, "-O") {
		t.Errorf("dynamic helper must not use the -O control channel:\n%s", argStr)
	}

	// Enabling the same rule twice is rejected instead of spawning a second
	// helper on a taken port.
	if err := mgr.Enable(sess, rule); err == nil {
		t.Error("second Enable(dynamic) unexpectedly succeeded")
	}

	if err := mgr.Disable(sess, rule); err != nil {
		t.Fatalf("Disable(dynamic) failed: %v", err)
	}
	if mgr.HasHelpers(sess.Host) {
		t.Error("HasHelpers=true after Disable")
	}
	// Give the killed helper a moment to release the port.
	deadline := time.Now().Add(2 * time.Second)
	for portOpen(rule.ListenPort) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if portOpen(rule.ListenPort) {
		t.Errorf("proxy port %d still open after Disable", rule.ListenPort)
	}
}

// TestDynamicPortConflict verifies a taken bind port fails fast with a clear
// error instead of a cryptic ssh helper failure.
func TestDynamicPortConflict(t *testing.T) {
	dir := t.TempDir()
	sshBin := mockSSHScript(t, dir)
	sess := testSession(t, sshBin)
	mgr := NewManager()

	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer func() { _ = occupier.Close() }()
	port := occupier.Addr().(*net.TCPAddr).Port

	rule := sshconfig.ForwardRule{Dynamic: true, ListenPort: port}
	err = mgr.Enable(sess, rule)
	if err == nil {
		mgr.KillHelpers(sess.Host)
		t.Fatal("Enable on taken port unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "cannot bind") {
		t.Errorf("error lacks clear bind message: %v", err)
	}
	if mgr.HasHelpers(sess.Host) {
		t.Error("failed Enable left a helper behind")
	}
}

// TestKillHelpersOnTeardown verifies the disconnect cleanup hook kills all
// helpers of a host and leaves nothing tracked.
func TestKillHelpersOnTeardown(t *testing.T) {
	dir := t.TempDir()
	sshBin := mockSSHScript(t, dir)
	sess := testSession(t, sshBin)
	mgr := NewManager()

	r1 := sshconfig.ForwardRule{Dynamic: true, ListenPort: freePort(t)}
	r2 := sshconfig.ForwardRule{Dynamic: true, ListenPort: freePort(t)}
	for _, r := range []sshconfig.ForwardRule{r1, r2} {
		if err := mgr.Enable(sess, r); err != nil {
			t.Fatalf("Enable(%v) failed: %v", r, err)
		}
	}

	mgr.KillHelpers(sess.Host)
	if mgr.HasHelpers(sess.Host) {
		t.Error("HasHelpers=true after KillHelpers")
	}
	// Both proxy ports must be released.
	deadline := time.Now().Add(2 * time.Second)
	for (portOpen(r1.ListenPort) || portOpen(r2.ListenPort)) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if portOpen(r1.ListenPort) || portOpen(r2.ListenPort) {
		t.Error("proxy ports still open after KillHelpers")
	}
}

// TestDisableDynamicWithoutHelperIsNoop verifies cancelling a dynamic rule
// that was never enabled (or whose helper already died with the master) does
// not error.
func TestDisableDynamicWithoutHelperIsNoop(t *testing.T) {
	sess := testSession(t, "/bin/true")
	mgr := NewManager()
	rule := sshconfig.ForwardRule{Dynamic: true, ListenPort: 1080}
	if err := mgr.Disable(sess, rule); err != nil {
		t.Fatalf("Disable without helper: %v", err)
	}
}

// TestEnableDynamicRequiresSession verifies nil-session handling precedes the
// dynamic path.
func TestEnableDynamicRequiresSession(t *testing.T) {
	mgr := NewManager()
	rule := sshconfig.ForwardRule{Dynamic: true, ListenPort: 1080}
	if err := mgr.Enable(nil, rule); err == nil {
		t.Fatal("Enable(nil session) unexpectedly succeeded")
	}
}

// TestEnableDynamicRejectsOnLogin verifies on-login dynamic rules are refused
// at the lifecycle layer too (they cannot be cancelled with -O cancel).
func TestEnableDynamicRejectsOnLogin(t *testing.T) {
	mgr := NewManager()
	sess := testSession(t, "/bin/true")
	rule := sshconfig.ForwardRule{Dynamic: true, ListenPort: 1080, OnLogin: true}
	if err := mgr.Enable(sess, rule); err == nil {
		t.Fatal("Enable(on-login dynamic) unexpectedly succeeded")
	}
}

// TestControlOpLocalArgs verifies the -O forward control path still builds
// proper -L arguments (regression guard while adding the -D path).
func TestControlOpLocalArgs(t *testing.T) {
	dir := t.TempDir()
	sshBin := mockSSHScript(t, dir)
	dump := filepath.Join(dir, "args.txt")
	t.Setenv("STUI_MOCK_DUMP", dump)

	sess := testSession(t, sshBin)
	mgr := NewManager()
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	if err := mgr.Enable(sess, rule); err != nil {
		t.Fatalf("Enable(local) failed: %v", err)
	}
	args, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("read mock dump: %v", err)
	}
	argStr := strings.Join(strings.Fields(string(args)), " ")
	for _, want := range []string{"-O forward", "-L", rule.Spec(), sess.Host} {
		if !strings.Contains(argStr, want) {
			t.Errorf("control args missing %q in %q", want, argStr)
		}
	}
}
