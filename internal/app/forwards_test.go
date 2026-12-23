package app

import (
	"testing"

	"stui/internal/sshconfig"
)

// TestSyncForwardsCancelsDeletedRule verifies that deleting an active rule
// schedules its cancellation using the rule's stored spec. The spec must come
// from the tracked active set, not the (now-empty) config: a zero-value rule
// would cancel nothing and leave the forward hanging.
func TestSyncForwardsCancelsDeletedRule(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	rule := sshconfig.ForwardRule{Remote: true, ListenPort: 9090, TargetHost: "localhost", TargetPort: 22}
	sess := &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
		ActiveForwards: map[string]sshconfig.ForwardRule{
			rule.Key(): rule,
		},
	}

	// The rule disappears from the config.
	cmds := app.syncForwardsCmds(sess, nil)

	var cancelled bool
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		if done, ok := cmd().(ForwardDoneMsg); ok {
			if done.Enable && done.Rule.Key() == rule.Key() {
				t.Fatalf("unexpected establish for deleted rule: %+v", done)
			}
			if !done.Enable && done.Rule.Key() == rule.Key() {
				// The cmd failed in the test env (no real master session),
				// but the key proves the full rule spec reached the action.
				cancelled = true
			}
		}
	}
	if !cancelled {
		t.Fatalf("no cancellation scheduled for deleted forward %s (got %d cmd(s))", rule.Key(), len(cmds))
	}
}

// TestSyncForwardsKeepsOnLoginRule verifies a still-wanted on-login rule is
// left alone (no redundant cancel/establish) when rules are re-saved.
func TestSyncForwardsKeepsOnLoginRule(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	rule := sshconfig.ForwardRule{Remote: true, ListenPort: 9090, TargetHost: "localhost", TargetPort: 22, OnLogin: true}
	sess := &ServerSession{
		Host: sshconfig.HostEntry{Alias: "prod-server"},
		ActiveForwards: map[string]sshconfig.ForwardRule{
			rule.Key(): rule,
		},
	}

	cmds := app.syncForwardsCmds(sess, []sshconfig.ForwardRule{rule})
	if len(cmds) != 0 {
		t.Fatalf("expected no reconcile commands for an untouched on-login rule, got %d", len(cmds))
	}
}
