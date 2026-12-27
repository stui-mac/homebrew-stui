package hostlist

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
)

func keyMsg(s string) tea.Msg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func enterMsg() tea.Msg {
	return tea.KeyMsg{Type: tea.KeyEnter}
}

func escMsg() tea.Msg {
	return tea.KeyMsg{Type: tea.KeyEsc}
}

func testHost() sshconfig.HostEntry {
	return sshconfig.HostEntry{Alias: "web1", HostName: "shop.example.com", Port: 22}
}

func TestAcceptDialogActions(t *testing.T) {
	host := testHost()
	keys := []knownhosts.ProbedKey{{Host: "shop.example.com", KeyType: "ssh-ed25519", Fingerprint: "SHA256:abc"}}

	// Accept with 'a'.
	d := NewHostKeyAcceptDialog(host, keys)
	d.Update(keyMsg("a"))
	if !d.done || !d.accepted {
		t.Fatal("a must accept")
	}

	// Cancel with esc.
	d = NewHostKeyAcceptDialog(host, keys)
	d.Update(escMsg())
	if !d.done || d.accepted {
		t.Fatal("esc must cancel")
	}

	// Fingerprint compare: mismatch then match.
	d = NewHostKeyAcceptDialog(host, keys)
	d.Update(keyMsg("f"))
	if !d.compare {
		t.Fatal("f must enter compare mode")
	}
	d.input.SetValue("SHA256:wrong")
	d.Update(enterMsg())
	if d.matchState != 2 || d.done {
		t.Fatalf("mismatch expected, state=%d done=%v", d.matchState, d.done)
	}
	d.input.SetValue("SHA256:abc")
	d.Update(enterMsg())
	if d.matchState != 1 || d.done {
		t.Fatal("match expected but dialog stays open for explicit accept")
	}
	d.Update(escMsg()) // back to normal
	if d.compare {
		t.Fatal("esc must leave compare mode")
	}
}

func TestChangedDialogRequiresDoubleU(t *testing.T) {
	host := testHost()
	stored := []knownhosts.Entry{{Host: "shop.example.com", KeyType: "ssh-ed25519", Fingerprint: "SHA256:old", Line: 3}}
	key := knownhosts.ProbedKey{Host: "shop.example.com", KeyType: "ssh-ed25519", Fingerprint: "SHA256:new"}

	d := NewHostKeyChangedDialog(host, stored, key)
	d.Update(keyMsg("u"))
	if d.done || d.update {
		t.Fatal("first u must only arm confirmation")
	}
	d.Update(keyMsg("u"))
	if !d.done || !d.update {
		t.Fatal("second u must confirm update")
	}

	// Enter alone must never update.
	d = NewHostKeyChangedDialog(host, stored, key)
	d.Update(enterMsg())
	if d.done || d.update {
		t.Fatal("enter alone must not update")
	}

	// Esc aborts.
	d = NewHostKeyChangedDialog(host, stored, key)
	d.Update(escMsg())
	if !d.done || d.update {
		t.Fatal("esc must abort")
	}

	// Verify mode prefills the server fingerprint and compares.
	d = NewHostKeyChangedDialog(host, stored, key)
	d.Update(keyMsg("v"))
	if !d.compare || d.input.Value() != "SHA256:new" {
		t.Fatal("v must enter compare mode prefilled with server fingerprint")
	}
	d.Update(enterMsg())
	if d.matchState != 1 {
		t.Fatal("prefilled fingerprint must match")
	}
}

func TestKnownHostsDialogManage(t *testing.T) {
	host := testHost()

	dlg := NewKnownHostsDialog(host)
	if !dlg.Loading {
		t.Fatal("dialog starts loading")
	}
	dlg.Update(KnownHostsLoadedMsg{
		Host: host,
		Entries: []knownhosts.Entry{
			{Host: "shop.example.com", KeyType: "ssh-ed25519", Fingerprint: "SHA256:one", File: "/h/.ssh/known_hosts", Line: 1},
			{Host: "shop.example.com", KeyType: "ssh-rsa", Fingerprint: "SHA256:two", File: "/h/.ssh/known_hosts", Line: 2, Hashed: true},
		},
	})
	if dlg.Loading || len(dlg.Entries) != 2 {
		t.Fatal("load message must populate entries")
	}

	// Move cursor and delete with confirm.
	dlg.Update(keyMsg("j"))
	if dlg.cursor != 1 {
		t.Fatalf("cursor move failed: %d", dlg.cursor)
	}
	dlg.Update(keyMsg("x"))
	if !dlg.confirmDelete {
		t.Fatal("x must arm delete confirmation")
	}
	dlg.Update(keyMsg("y"))
	if !dlg.done || dlg.RemoveReq == nil || dlg.RemoveReq.Fingerprint != "SHA256:two" {
		t.Fatal("confirm y must request removal of the selected entry")
	}

	// Copy fingerprint.
	dlg2 := NewKnownHostsDialog(host)
	dlg2.Update(KnownHostsLoadedMsg{Host: host, Entries: []knownhosts.Entry{
		{Fingerprint: "SHA256:one"},
	}})
	dlg2.Update(keyMsg("c"))
	if dlg2.CopyReq != "SHA256:one" {
		t.Fatalf("c must request fingerprint copy, got %q", dlg2.CopyReq)
	}
}

func TestHostKeyStatusBadgePersistence(t *testing.T) {
	m := New([]sshconfig.HostEntry{testHost()}, "", 80, 24)
	m.SetHostKeyStatus("web1", "changed")
	if got := m.HostKeyStatus("web1"); got != "changed" {
		t.Fatalf("badge not set: %q", got)
	}
	// Survives a config reload (SetHosts).
	m.SetHosts([]sshconfig.HostEntry{testHost()})
	if got := m.HostKeyStatus("web1"); got != "changed" {
		t.Fatalf("badge lost across reload: %q", got)
	}
	if RenderHostKeyBadge("known") == "" || RenderHostKeyBadge("") != "" {
		t.Fatal("badge rendering inconsistent")
	}
}

func TestSetHostKeyStatusUpdatesItem(t *testing.T) {
	m := New([]sshconfig.HostEntry{testHost()}, "", 80, 24)
	m.SetHostKeyStatus("web1", "new")
	item, ok := m.hostList.Items()[0].(HostItem)
	if !ok || item.HostKeyStatus != "new" {
		t.Fatalf("list item badge not updated: %+v", m.hostList.Items()[0])
	}
}

func TestScanHostKeyBadges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	// Two hosts, one known via a fixture file wired through KnownHostsFile.
	known := sshconfig.HostEntry{Alias: "known-host", HostName: "known.example", KnownHostsFile: filepath.Join(dir, "kh")}
	unknown := sshconfig.HostEntry{Alias: "unknown-host", HostName: "unknown.example", KnownHostsFile: filepath.Join(dir, "kh")}
	quiet := sshconfig.HostEntry{Alias: "quiet-host", HostName: "quiet.example", StrictHostKeyChecking: "no"}

	m := New([]sshconfig.HostEntry{known, unknown, quiet}, "", 80, 24)

	msg := m.ScanHostKeyBadgesCmd()()
	scanned, ok := msg.(HostKeyBadgesScannedMsg)
	if !ok {
		t.Fatalf("expected badge scan message, got %T", msg)
	}
	// No fixture yet: everyone starts new.
	if scanned.Statuses["known-host"] != "new" || scanned.Statuses["unknown-host"] != "new" {
		t.Fatalf("expected new badges, got %v", scanned.Statuses)
	}
	if _, ok := scanned.Statuses["quiet-host"]; ok {
		t.Fatal("StrictHostKeyChecking no must stay badge-free")
	}

	// Write a known_hosts fixture with an entry for known.example and rescan.
	if err := os.WriteFile(filepath.Join(dir, "kh"), []byte("known.example ssh-ed25519\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Repair the fixture line (parser needs type+blob; just test lookup path via a valid line).
	key := []byte{0, 0, 0, 11}
	line := "known.example ssh-ed25519 " + base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "kh"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	scanned = m.ScanHostKeyBadgesCmd()().(HostKeyBadgesScannedMsg)
	if scanned.Statuses["known-host"] != "known" {
		t.Fatalf("expected known badge, got %v", scanned.Statuses)
	}
	if scanned.Statuses["unknown-host"] != "new" {
		t.Fatalf("expected new badge for other host, got %v", scanned.Statuses)
	}

	// Applying the scan updates badges and survives reloads.
	for alias, st := range scanned.Statuses {
		m.SetHostKeyStatus(alias, st)
	}
	if got := m.HostKeyStatus("known-host"); got != "known" {
		t.Fatalf("badge not applied: %q", got)
	}
}
