// Package forward manages runtime port forwarding on live ControlMaster
// connections.
//
// Local (-L) and remote (-R) rules are added to and removed from the running
// master through its control interface: ssh -S <sock> -O forward / -O cancel.
// OpenSSH's control protocol supports local forwards just like remote ones —
// the master owns the local listener, so no helper processes are needed.
//
// Dynamic (-D, SOCKS proxy) rules take a different path: `ssh -O forward` is
// documented for -L/-R only, so stui keeps one multiplexed helper client per
// active dynamic rule, alive for the tunnel's lifetime:
//
//	ssh -S <sock> [-F cfg] -N -D <bind:port> <host>
//
// Because the helper multiplexes over the existing master, it opens no new
// TCP connection and performs no new authentication; it stays connected while
// the master is up and dies with it. The helper process itself owns the
// tunnel lifecycle: cancelling a dynamic rule means killing the helper
// (SIGTERM, then SIGKILL), and disconnecting the master cleans up any
// leftover helpers via KillHelpers.
package forward

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// Manager establishes and cancels port forwards on live master connections.
// It is safe for concurrent use: dynamic-rule helper processes are tracked in
// a mutex-guarded map.
type Manager struct {
	mu      sync.Mutex
	helpers map[string]*helper
}

// helper is one live dynamic-forward ssh client multiplexed over a master.
type helper struct {
	cmd  *exec.Cmd
	done chan struct{} // closed when cmd.Wait() returns
}

// NewManager creates a forwarding manager.
func NewManager() *Manager {
	return &Manager{helpers: make(map[string]*helper)}
}

// helperKey identifies a dynamic helper uniquely: host + rule key.
func helperKey(host string, rule sshconfig.ForwardRule) string {
	return host + "\x00" + rule.Key()
}

// Enable establishes a port forward on a running master connection. Local and
// remote rules go through `ssh -O forward`; dynamic rules spawn a multiplexed
// `ssh -N -D` helper whose lifetime is the tunnel.
func (m *Manager) Enable(sess *master.MasterSession, rule sshconfig.ForwardRule) error {
	if sess == nil {
		return errors.New("no master session")
	}
	if err := rule.Validate(); err != nil {
		return err
	}
	if rule.Dynamic {
		return m.enableDynamic(sess, rule)
	}
	return controlOp(sess, "forward", rule)
}

// Disable cancels a port forward on the running master. For local/remote rules
// this is `ssh -O cancel` (it also removes forwards registered as master
// command-line arguments); for dynamic rules the helper process is killed.
func (m *Manager) Disable(sess *master.MasterSession, rule sshconfig.ForwardRule) error {
	if sess == nil {
		return errors.New("no master session")
	}
	if rule.Dynamic {
		return m.disableDynamic(sess.Host, rule)
	}
	return controlOp(sess, "cancel", rule)
}

// HasHelpers reports whether the host currently has live dynamic-forward
// helper processes.
func (m *Manager) HasHelpers(host string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.helpers {
		if hostPrefix(k) == host {
			return true
		}
	}
	return false
}

// KillHelpers kills every dynamic-forward helper belonging to host. It is the
// cleanup hook for master disconnects: helpers normally die on their own when
// the multiplexed master goes away, but killing them here guarantees no
// leftover processes.
func (m *Manager) KillHelpers(host string) {
	m.mu.Lock()
	var killed []*helper
	for k, h := range m.helpers {
		if hostPrefix(k) == host {
			killed = append(killed, h)
			delete(m.helpers, k)
		}
	}
	m.mu.Unlock()
	for _, h := range killed {
		killHelper(h)
	}
	if len(killed) > 0 {
		log.Printf("[forward:%s] Killed %d dynamic forward helper(s) on teardown", host, len(killed))
	}
}

// enableDynamic starts (or reuses) the muxed helper client for a dynamic rule
// and verifies the tunnel actually came up before returning.
func (m *Manager) enableDynamic(sess *master.MasterSession, rule sshconfig.ForwardRule) error {
	key := helperKey(sess.Host, rule)

	m.mu.Lock()
	if _, running := m.helpers[key]; running {
		m.mu.Unlock()
		return fmt.Errorf("dynamic forward %s is already active", rule.Key())
	}
	m.mu.Unlock()

	// Fail fast with a readable error instead of a cryptic ssh failure when
	// the bind port is already taken locally.
	if err := checkPortFree(rule); err != nil {
		return err
	}

	sshBin, err := sess.GetSSHBinary()
	if err != nil {
		return fmt.Errorf("failed to locate ssh binary: %w", err)
	}

	args := []string{"-S", sess.SocketPath, "-o", "ExitOnForwardFailure=yes"}
	if cf := sess.ConfigFile(); cf != "" {
		args = append(args, "-F", cf)
	}
	args = append(args, "-N", "-D", rule.Spec(), sess.Host)

	cmd := exec.Command(sshBin, args...)
	var stderr cappedBuffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start dynamic forward helper: %w", err)
	}

	h := &helper{cmd: cmd, done: make(chan struct{})}
	m.mu.Lock()
	m.helpers[key] = h
	m.mu.Unlock()

	// Reap the helper in the background: when it exits (cancel, master death,
	// ssh error) drop it from the tracking map so state stays accurate.
	go func() {
		_ = cmd.Wait()
		close(h.done)
		m.mu.Lock()
		if cur, ok := m.helpers[key]; ok && cur == h {
			delete(m.helpers, key)
		}
		m.mu.Unlock()
	}()

	// Give the helper a moment to fail on a refused mux connection, unknown
	// option or failed -D bind, then confirm the proxy port is listening.
	select {
	case <-h.done:
		killHelper(h)
		detail := truncateOutput(strings.TrimSpace(stderr.String()), maxErrorOutput)
		if detail == "" {
			detail = "helper exited immediately"
		}
		return fmt.Errorf("dynamic forward helper failed: %s", detail)
	case <-time.After(helperStartupDelay):
	}
	if err := waitForProxyPort(rule, portPollTimeout); err != nil {
		killHelper(h)
		return fmt.Errorf("dynamic forward %s did not come up: %w", rule.Key(), err)
	}

	log.Printf("[forward:%s] Established dynamic forward %s (helper pid %d)", sess.Host, rule.Key(), cmd.Process.Pid)
	return nil
}

// disableDynamic kills the helper process behind a dynamic rule. It is a no-op
// when no helper is tracked (already dead with the master, or never enabled).
func (m *Manager) disableDynamic(host string, rule sshconfig.ForwardRule) error {
	key := helperKey(host, rule)
	m.mu.Lock()
	h, ok := m.helpers[key]
	delete(m.helpers, key)
	m.mu.Unlock()
	if !ok {
		log.Printf("[forward:%s] Dynamic forward %s: no helper to cancel", host, rule.Key())
		return nil
	}
	killHelper(h)
	log.Printf("[forward:%s] Cancelled dynamic forward %s", host, rule.Key())
	return nil
}

// killHelper stops a helper process: SIGTERM first, SIGKILL if it lingers.
func killHelper(h *helper) {
	if h == nil || h.cmd == nil || h.cmd.Process == nil {
		return
	}
	_ = h.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-h.done:
	case <-time.After(helperKillTimeout):
		_ = h.cmd.Process.Kill()
		<-h.done
	}
}

// hostPrefix extracts the host segment from a helper map key.
func hostPrefix(key string) string {
	if i := strings.IndexByte(key, 0); i >= 0 {
		return key[:i]
	}
	return key
}

// helperStartupDelay is how long Enable waits for a freshly started helper to
// either fail fast or settle before probing the proxy port.
const helperStartupDelay = 300 * time.Millisecond

// helperKillTimeout bounds the graceful SIGTERM window before SIGKILL.
const helperKillTimeout = 750 * time.Millisecond

// portPollTimeout bounds the wait for the SOCKS port to accept connections.
const portPollTimeout = 1 * time.Second

// proxyAddr renders the address a dynamic rule binds: "127.0.0.1:1080" when
// no bind host was configured (ssh's -D default is loopback).
func proxyAddr(rule sshconfig.ForwardRule) string {
	host := rule.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), fmt.Sprint(rule.ListenPort))
}

// checkPortFree verifies the bind port is not already in use locally, so a
// conflict surfaces as a clear error instead of an ssh helper failure.
func checkPortFree(rule sshconfig.ForwardRule) error {
	addr := proxyAddr(rule)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("cannot bind %s for dynamic forward: %w", addr, err)
	}
	_ = ln.Close()
	return nil
}

// waitForProxyPort polls the proxy address until it accepts a connection or
// the deadline passes.
func waitForProxyPort(rule sshconfig.ForwardRule, timeout time.Duration) error {
	addr := proxyAddr(rule)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("timeout")
	}
	return lastErr
}

// controlOp runs `ssh -S <sock> -O <op> <-L|-R> <spec> <host>` against a live
// master connection.
func controlOp(sess *master.MasterSession, op string, rule sshconfig.ForwardRule) error {
	sshBin, err := sess.GetSSHBinary()
	if err != nil {
		return fmt.Errorf("failed to locate ssh binary: %w", err)
	}

	args := []string{"-S", sess.SocketPath, "-O", op}
	if cf := sess.ConfigFile(); cf != "" {
		args = append(args, "-F", cf)
	}
	args = append(args, rule.Flag(), rule.Spec(), sess.Host)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, sshBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := truncateOutput(strings.TrimSpace(string(out)), maxErrorOutput)
		if detail == "" {
			detail = "ssh printed nothing"
		}
		return fmt.Errorf("ssh -O %s failed: %v — %s", op, err, detail)
	}

	log.Printf("[forward:%s] Forward %s %s", sess.Host, op, rule.Key())
	return nil
}

// maxErrorOutput caps the ssh output embedded in an error message so the
// toast stays readable; the full detail is still limited to one line.
const maxErrorOutput = 160

// cappedBuffer is a concurrency-safe bytes.Buffer used to capture a helper's
// stderr while it may still be writing; only the tail after truncation is
// retained (enough for error reporting).
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// truncateOutput collapses whitespace and caps s at n runes so error text
// fits on one toast line without breaking multi-byte characters.
func truncateOutput(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
