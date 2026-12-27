package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
	"stui/internal/ssh/socket"
	"stui/internal/sshconfig"
)

// shortTempDir returns a short /tmp working dir: macOS socket paths live in
// /tmp with a ~104 byte ceiling, and t.TempDir() paths under /var/folders are
// too long for socket.PathForHostInDir.
func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "stui-rc-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// createReviveMockSSH is a minimal mock ssh: masters stay alive by default,
// MOCK_SSH_MODE=quick/refused changes the behavior of one-shot invocations
// (the StuiRestore path).
func createReviveMockSSH(t *testing.T, dir string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, "revive_ssh.sh")
	script := `#!/bin/sh
MODE="${MOCK_SSH_MODE:-master}"
SOCK=""
IS_CHECK=0
HOST=""
while [ $# -gt 0 ]; do
    case "$1" in
        -S) SOCK="$2"; shift 2 ;;
        -O) if [ "$2" = "check" ]; then IS_CHECK=1; fi; shift 2 ;;
        -*) shift ;;
        *) HOST="$1"; shift ;;
    esac
done
if [ "$IS_CHECK" = "1" ]; then
    if [ -n "$SOCK" ] && [ -e "$SOCK" ]; then echo "Master running"; exit 0; fi
    echo "no socket" >&2; exit 255
fi
case "$MODE" in
    quick)   echo "restore output"; exit 0 ;;
    refused) echo "restore failed" >&2; exit 3 ;;
    master|*)
        touch "$SOCK"
        echo "STUI_READY"
        trap 'rm -f "$SOCK"; exit 0' TERM INT
        while [ -e "$SOCK" ]; do sleep 0.02; done
        exit 0
        ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("failed to write mock ssh: %v", err)
	}
	return scriptPath
}

// A StateReconnecting event must keep the session object alive (the single
// session goes into a holding pattern, not teardown) and flip the badge.
func TestReconnectingMsgKeepsSessionAndBadge(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Version: "test"})
	t.Cleanup(func() { _ = app.Shutdown() })

	app.Sessions["prod-server"] = &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
		ActiveForwards: map[string]sshconfig.ForwardRule{
			"local:9000": {OnLogin: false},
		},
	}
	app.SessionOrder = []string{"prod-server"}
	app.HostList.SetHostState("prod-server", sshconfig.StateConnected)

	msg := MasterStateMsg{Update: master.StateUpdate{
		Host:    "prod-server",
		State:   master.StateReconnecting,
		Attempt: 1,
	}}
	_, _ = app.Update(msg)

	if _, ok := app.Sessions["prod-server"]; !ok {
		t.Fatal("session must survive the reconnecting phase (revival needs it alive)")
	}
	if s := stateOf(app, "prod-server"); s != sshconfig.StateReconnecting {
		t.Errorf("badge = %v, want StateReconnecting", s)
	}
	if !strings.Contains(app.ToastMessage, "reconnecting") {
		t.Errorf("expected reconnecting toast, got %q", app.ToastMessage)
	}
	if !strings.Contains(app.View(), "Reconnecting") {
		t.Error("host list view should render the Reconnecting badge")
	}

	// Every third failed attempt surfaces a progress toast; others stay quiet.
	app.ToastMessage = ""
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host: "prod-server", State: master.StateReconnecting, Attempt: 2}})
	if app.ToastMessage != "" {
		t.Errorf("attempt 2 should not toast, got %q", app.ToastMessage)
	}
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host: "prod-server", State: master.StateReconnecting, Attempt: 3}})
	if !strings.Contains(app.ToastMessage, "attempt 3") {
		t.Errorf("attempt 3 should toast progress, got %q", app.ToastMessage)
	}
}

// The give-up terminal StateLost still lands in today's teardown UX: the
// session is removed and the badge resets.
func TestReconnectGiveUpTearsDown(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Version: "test"})
	t.Cleanup(func() { _ = app.Shutdown() })

	app.Sessions["prod-server"] = &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
	}
	app.SessionOrder = []string{"prod-server"}
	app.HostList.SetHostState("prod-server", sshconfig.StateReconnecting)

	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host:  "prod-server",
		State: master.StateLost,
		Err:   os.ErrDeadlineExceeded,
	}})

	if _, ok := app.Sessions["prod-server"]; ok {
		t.Error("give-up must remove the session")
	}
	if s := stateOf(app, "prod-server"); s != sshconfig.StateDisconnected {
		t.Errorf("badge after give-up = %v, want Disconnected", s)
	}
}

// A Revived StateConnected event runs the revival pipeline against the
// existing session instead of creating a new one.
func TestRevivedMsgRunsRevivalPipeline(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Version: "test"})
	t.Cleanup(func() { _ = app.Shutdown() })

	dir := shortTempDir(t)
	mockSSH := createReviveMockSSH(t, dir)
	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, err := socket.PathForHostInDir(sockDir, "prod-server")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}
	ms, err2 := master.NewSession("prod-server",
		master.WithSSHBinary(mockSSH),
		master.WithSocketPath(sockPath),
		master.WithPollInterval(20*time.Millisecond),
	)
	if err2 != nil {
		t.Fatalf("NewSession failed: %v", err2)
	}

	app.Sessions["prod-server"] = &ServerSession{
		Host:          sshconfig.HostEntry{Alias: "prod-server"},
		MasterSession: ms,
		DroppedAt:     time.Now().Add(-4 * time.Second),
		SFTPWasOpen:   false,
		ActiveForwards: map[string]sshconfig.ForwardRule{
			"local:8080": {OnLogin: true}, // rides the master command: nothing to replay
		},
	}
	app.SessionOrder = []string{"prod-server"}
	app.HostList.SetHostState("prod-server", sshconfig.StateReconnecting)

	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host:     "prod-server",
		State:    master.StateConnected,
		Revived:  true,
		Attempt:  2,
		Downtime: 4 * time.Second,
	}})

	sess, ok := app.Sessions["prod-server"]
	if !ok {
		t.Fatal("revival must keep the session object")
	}
	if sess.DroppedAt.IsZero() == false {
		t.Error("DroppedAt should be cleared after revival")
	}
	if sess.ReconnectAttempts != 2 {
		t.Errorf("ReconnectAttempts = %d, want 2", sess.ReconnectAttempts)
	}
	if sess.SFTPWasOpen {
		t.Error("SFTPWasOpen should be consumed by the revival pipeline")
	}

	if s := stateOf(app, "prod-server"); s != sshconfig.StateConnected {
		t.Errorf("badge after revival = %v, want Connected", s)
	}
	if !strings.Contains(app.ToastMessage, "Reconnected") {
		t.Errorf("expected reconnected summary toast, got %q", app.ToastMessage)
	}
	if !strings.Contains(app.View(), "Connected") {
		t.Error("badge should render Connected after revival")
	}

	// A second revival with SFTP live at drop time consumes the flag and
	// queues the SFTP re-open step.
	sess.SFTPWasOpen = true
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host:    "prod-server",
		State:   master.StateConnected,
		Revived: true,
		Attempt: 1,
	}})
	if sess.SFTPWasOpen {
		t.Error("SFTPWasOpen must be cleared when the SFTP reopen step is queued")
	}
}

// The StuiRestore command runs over the muxed master connection and reports
// success/failure without touching the session.
func TestRestoreCommandRunsOverMaster(t *testing.T) {
	dir := shortTempDir(t)
	mockSSH := createReviveMockSSH(t, dir)
	sockDir := filepath.Join(dir, "sockets")
	_ = os.MkdirAll(sockDir, 0700)
	sockPath, err := socket.PathForHostInDir(sockDir, "restore-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	ms, err3 := master.NewSession("restore-host",
		master.WithSSHBinary(mockSSH),
		master.WithSocketPath(sockPath),
		master.WithPollInterval(20*time.Millisecond),
	)
	if err3 != nil {
		t.Fatalf("NewSession failed: %v", err3)
	}
	if err := ms.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	deadline := time.After(3 * time.Second)
	for ms.GetState() != master.StateConnected {
		select {
		case <-ms.StateChan:
		case <-deadline:
			t.Fatalf("master never connected (state=%v)", ms.GetState())
		}
	}
	t.Cleanup(func() { _ = ms.Stop() })

	sess := &ServerSession{
		Host:          sshconfig.HostEntry{Alias: "restore-host"},
		MasterSession: ms,
	}

	t.Run("success", func(t *testing.T) {
		t.Setenv("MOCK_SSH_MODE", "quick")
		msg := sess2Msg(t, sess, "echo restored")
		res, ok := msg.(RestoreResultMsg)
		if !ok {
			t.Fatalf("expected RestoreResultMsg, got %T", msg)
		}
		if res.Err != nil {
			t.Errorf("expected no error, got %v", res.Err)
		}
		if !strings.Contains(res.Output, "restore output") {
			t.Errorf("output = %q", res.Output)
		}
	})

	t.Run("failure", func(t *testing.T) {
		t.Setenv("MOCK_SSH_MODE", "refused")
		msg := sess2Msg(t, sess, "false")
		res := msg.(RestoreResultMsg)
		if res.Err == nil {
			t.Error("expected error from failing restore command")
		}
	})
}

// sess2Msg executes a restore command for the session synchronously and
// returns the resulting message.
func sess2Msg(t *testing.T, sess *ServerSession, command string) tea.Msg {
	t.Helper()
	app := &AppModel{}
	cmd := app.runRestoreCmd(sess, command)
	if cmd == nil {
		t.Fatal("runRestoreCmd returned nil")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case m := <-done:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("restore command timed out")
		return nil
	}
}

func TestHasRuntimeForwards(t *testing.T) {
	if hasRuntimeForwards(nil) {
		t.Error("nil set should have no runtime forwards")
	}
	onLogin := map[string]sshconfig.ForwardRule{"a": {OnLogin: true}}
	if hasRuntimeForwards(onLogin) {
		t.Error("on-login-only set should not need replay")
	}
	mixed := map[string]sshconfig.ForwardRule{"a": {OnLogin: true}, "b": {OnLogin: false}}
	if !hasRuntimeForwards(mixed) {
		t.Error("set with a runtime rule should need replay")
	}
}

// The revival forward tally surfaces as a toast (success and partial failure).
func TestReviveForwardsToast(t *testing.T) {
	app := New(AppConfig{ConfigPath: createTestSSHConfig(t), Version: "test"})
	t.Cleanup(func() { _ = app.Shutdown() })

	app.ToastMessage = ""
	_, _ = app.Update(ReviveForwardsMsg{Host: "prod-server", Restored: 2, Total: 3, Errs: []string{"local:99: refused"}})
	if !strings.Contains(app.ToastMessage, "2/3") {
		t.Errorf("expected 2/3 tally in toast, got %q", app.ToastMessage)
	}
	if !app.ToastIsError {
		t.Error("partial restore failure should raise an error toast")
	}
}

// Cancel-reconnect is a no-op when no supervisor loop is running.
func TestCancelReconnectNoOp(t *testing.T) {
	app := New(AppConfig{ConfigPath: createTestSSHConfig(t), Version: "test"})
	t.Cleanup(func() { _ = app.Shutdown() })
	app.ActiveHost = "prod-server"

	if _, consumed := app.cancelReconnect(); consumed {
		t.Error("cancelReconnect should not consume the key without an active loop")
	}
}
