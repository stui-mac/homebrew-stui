package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
	"stui/internal/ui/hostlist"
)

// testProbedKey builds a fake probed key for dialog/flow tests.
func testProbedKey(t *testing.T, host string, key []byte) knownhosts.ProbedKey {
	t.Helper()
	return knownhosts.ProbedKey{
		Host:        host,
		Port:        22,
		KeyType:     "ssh-ed25519",
		Key:         key,
		Fingerprint: knownhosts.Fingerprint("ssh-ed25519", key),
	}
}

func newTestKey(t *testing.T) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatal(err)
	}
	return pub.Marshal()
}

func newHostKeysApp(t *testing.T, khContent string) (*AppModel, string, sshconfig.HostEntry) {
	t.Helper()
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath, Version: "v1.0.0-test"})
	t.Cleanup(func() { _ = app.Shutdown() })

	dir := t.TempDir()
	khPath := filepath.Join(dir, "known_hosts")
	if khContent != "" {
		if err := os.WriteFile(khPath, []byte(khContent), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app.hostKeyFilesOverride = []string{khPath}

	host := sshconfig.HostEntry{
		Alias:    "testhost",
		HostName: "shop.example.com",
		User:     "admin",
		Port:     22,
	}
	app.HostList.SetHosts(append(app.HostList.Hosts(), host))
	return app, khPath, host
}

func TestHostKeyGateKnownHostProceeds(t *testing.T) {
	key := newTestKey(t)
	content := "shop.example.com ssh-ed25519 " + base64.StdEncoding.EncodeToString(key) + "\n"
	app, _, host := newHostKeysApp(t, content)

	if gate := app.hostKeyGate(host); gate != nil {
		t.Fatal("known host must proceed without gating")
	}
	if got := app.HostList.HostKeyStatus(host.Alias); got != "known" {
		t.Fatalf("expected badge known, got %q", got)
	}
}

func TestHostKeyGateStrictNoStaysQuiet(t *testing.T) {
	app, _, host := newHostKeysApp(t, "")
	host.StrictHostKeyChecking = "no"
	if gate := app.hostKeyGate(host); gate != nil {
		t.Fatal("StrictHostKeyChecking no must bypass the gate entirely")
	}
	if got := app.HostList.HostKeyStatus(host.Alias); got != "" {
		t.Fatalf("expected no badge for opted-out host, got %q", got)
	}
	host.StrictHostKeyChecking = "off"
	if gate := app.hostKeyGate(host); gate != nil {
		t.Fatal("StrictHostKeyChecking off must bypass the gate")
	}
}

func TestHostKeyGateUnknownHostProbes(t *testing.T) {
	app, _, host := newHostKeysApp(t, "")
	gate := app.hostKeyGate(host)
	if gate == nil {
		t.Fatal("unknown host must be gated behind a probe")
	}
	if got := app.HostList.HostKeyStatus(host.Alias); got != "new" {
		t.Fatalf("expected badge new, got %q", got)
	}
}

func TestProbedUnknownHostOpensAcceptDialog(t *testing.T) {
	app, _, host := newHostKeysApp(t, "")
	key := newTestKey(t)
	_ = app.handleHostKeyProbedMsg(hostKeyProbedMsg{Host: host, Keys: []knownhosts.ProbedKey{testProbedKey(t, host.HostName, key)}})

	if !app.HostList.IsDialogOpen() {
		t.Fatal("expected accept dialog to open")
	}
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected host list screen for dialog, got %d", app.ActiveScreen)
	}
}

func TestProbeFailureProceedsToConnect(t *testing.T) {
	app, _, host := newHostKeysApp(t, "")
	_ = app.handleHostKeyProbedMsg(hostKeyProbedMsg{Host: host, Err: os.ErrDeadlineExceeded})
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("probe failure must fall through to connect, got screen %d", app.ActiveScreen)
	}
}

func TestAcceptHostKeyWritesEntryAndConnects(t *testing.T) {
	app, khPath, host := newHostKeysApp(t, "")
	key := newTestKey(t)
	cmds := app.handleAcceptHostKeyMsg(hostlist.AcceptHostKeyMsg{
		Host: host,
		Key:  testProbedKey(t, host.HostName, key),
	})
	_ = cmds

	data, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatalf("known_hosts not written: %v", err)
	}
	if !strings.Contains(string(data), "shop.example.com ssh-ed25519") {
		t.Fatalf("entry not appended: %q", data)
	}
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("accept must proceed to connect, got screen %d", app.ActiveScreen)
	}
	if got := app.HostList.HostKeyStatus(host.Alias); got != "known" {
		t.Fatalf("expected badge known after accept, got %q", got)
	}
}

func TestAbortHostKeyLeavesFileUntouched(t *testing.T) {
	app, khPath, host := newHostKeysApp(t, "")
	_ = app.handleAbortHostKeyMsg(hostlist.AbortHostKeyMsg{Host: host})
	if _, err := os.Stat(khPath); err == nil {
		// File may or may not exist; the key point is no entry was appended.
		data, _ := os.ReadFile(khPath)
		if len(data) > 0 {
			t.Fatal("abort must not write to known_hosts")
		}
	}
	if app.ActiveScreen == ScreenConnecting {
		t.Fatal("abort must not connect")
	}
}

func TestUpdateHostKeyReplacesEntry(t *testing.T) {
	oldKey := newTestKey(t)
	newKey := newTestKey(t)
	content := "shop.example.com ssh-ed25519 " + base64.StdEncoding.EncodeToString(oldKey) + "\n"
	app, khPath, host := newHostKeysApp(t, content)

	stored := app.storedEntries(host)
	if len(stored) != 1 {
		t.Fatalf("expected 1 stored entry, got %d", len(stored))
	}

	_ = app.handleUpdateHostKeyMsg(hostlist.UpdateHostKeyMsg{
		Host:   host,
		Stored: stored,
		Key:    testProbedKey(t, host.HostName, newKey),
	})

	m, err := knownhosts.Verify(host.HostName, host.Port, "ssh-ed25519", newKey, []string{khPath})
	if err != nil || m.Kind != knownhosts.MatchKnown {
		t.Fatalf("expected updated entry to verify as known: %v %v", m.Kind, err)
	}
	data, _ := os.ReadFile(khPath)
	if strings.Contains(string(data), base64.StdEncoding.EncodeToString(oldKey)) {
		t.Fatal("old key still present after update")
	}
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("update must reconnect, got screen %d", app.ActiveScreen)
	}
}

func TestChangedBannerRoutesToChangedDialog(t *testing.T) {
	oldKey := newTestKey(t)
	newKey := newTestKey(t)
	content := "shop.example.com ssh-ed25519 " + base64.StdEncoding.EncodeToString(oldKey) + "\n"
	app, _, host := newHostKeysApp(t, content)

	app.noteHostKeyBanner(host.Alias)
	_ = app.handleHostKeyProbedMsg(hostKeyProbedMsg{
		Host: host,
		Keys: []knownhosts.ProbedKey{testProbedKey(t, host.HostName, newKey)},
	})

	if !app.HostList.IsDialogOpen() {
		t.Fatal("changed banner must open the changed-key dialog")
	}
	if got := app.HostList.HostKeyStatus(host.Alias); got != "changed" {
		t.Fatalf("expected badge changed, got %q", got)
	}
}

func TestLooksLikeHostKeyFailure(t *testing.T) {
	if !looksLikeHostKeyFailure("Warning: Permanently added\nREMOTE HOST IDENTIFICATION HAS CHANGED!") {
		t.Fatal("changed banner not detected")
	}
	if !looksLikeHostKeyFailure("hostkeys_find_by_key_hostfile: ... Host key verification failed.") {
		t.Fatal("verification failure not detected")
	}
	if looksLikeHostKeyFailure("admin@shop.example.com's password:") {
		t.Fatal("false positive")
	}
}
