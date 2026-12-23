// Package forward manages runtime port forwarding on live ControlMaster
// connections.
//
// Both local (-L) and remote (-R) rules are added to and removed from the
// running master through its control interface: ssh -S <sock> -O forward /
// -O cancel. OpenSSH's control protocol supports local forwards just like
// remote ones — the master owns the local listener, so no helper processes
// are needed. Earlier stui versions spawned a multiplexed `ssh -N` helper
// per local rule on the (mistaken) assumption that -O forward only handled
// remote forwards; that helper exited immediately because a muxed -N client
// session closes at once.
package forward

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
)

// Manager establishes and cancels port forwards on live master connections.
type Manager struct{}

// NewManager creates a forwarding manager.
func NewManager() *Manager {
	return &Manager{}
}

// Enable establishes a port forward on a running master connection via
// `ssh -O forward`, for both local and remote rules.
func (m *Manager) Enable(sess *master.MasterSession, rule sshconfig.ForwardRule) error {
	if sess == nil {
		return errors.New("no master session")
	}
	if err := rule.Validate(); err != nil {
		return err
	}
	return controlOp(sess, "forward", rule)
}

// Disable cancels a port forward on the running master via `ssh -O cancel`.
// This also removes forwards that were registered as master command-line
// arguments (-L/-R at connect time) from the running connection; they return
// on the next reconnect if the rule is still marked on-login.
func (m *Manager) Disable(sess *master.MasterSession, rule sshconfig.ForwardRule) error {
	if sess == nil {
		return errors.New("no master session")
	}
	return controlOp(sess, "cancel", rule)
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
