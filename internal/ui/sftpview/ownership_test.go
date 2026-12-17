package sftpview

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// cursorOnFirstItem puts the local pane cursor on a real (non-parent) item.
func cursorOnFirstItem(t *testing.T, m Model) Model {
	t.Helper()
	for i, item := range m.localPane.Items {
		if !item.IsParent {
			m.localPane.Cursor = i
			return m
		}
	}
	t.Fatalf("no selectable item in local pane")
	return m
}

func TestChmodOpensWithMOnly(t *testing.T) {
	m, _, _ := clickTestModel(t)
	m = cursorOnFirstItem(t, m)

	// "c" no longer opens the chmod modal.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	if m.modal != ModalNone {
		t.Fatalf("'c' opened modal %v, expected no modal", m.modal)
	}

	// "m" opens it.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	if m.modal != ModalChmod {
		t.Fatalf("'m' opened modal %v, expected ModalChmod", m.modal)
	}
}

func TestChownModalOpensWithO(t *testing.T) {
	m, _, _ := clickTestModel(t)
	m = cursorOnFirstItem(t, m)

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if m.modal != ModalChown {
		t.Fatalf("'o' opened modal %v, expected ModalChown", m.modal)
	}
	if m.textInput.Placeholder != "user:group" {
		t.Errorf("placeholder = %q, want %q", m.textInput.Placeholder, "user:group")
	}
}

func TestChownModalEmptyInputCancels(t *testing.T) {
	m, _, _ := clickTestModel(t)
	m = cursorOnFirstItem(t, m)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})

	// The input arrives prefilled with the current owner; clear it to test
	// the empty-input cancel path.
	m.textInput.SetValue("")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal != ModalNone {
		t.Fatalf("expected modal closed, got %v", m.modal)
	}
	if cmd != nil {
		t.Errorf("expected no command for empty chown input")
	}
}

func TestChownModalAppliesOnEnter(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	remoteDir := t.TempDir()
	target := filepath.Join(remoteDir, "chown-me.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	m := New(client, "test-host", "", remoteDir, 100, 30)
	m.remotePane.Items = []FileItem{{Name: "chown-me.txt", Path: target}}
	m.remotePane.Cursor = 0
	m.activePane = PaneRemote

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if m.modal != ModalChown {
		t.Fatalf("expected ModalChown, got %v", m.modal)
	}

	spec := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	m.textInput.SetValue(spec)
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected chownCmd to be returned")
	}
	msg, ok := cmd().(FileOpDoneMsg)
	if !ok {
		t.Fatalf("expected FileOpDoneMsg, got %#v", cmd())
	}
	if msg.Op != "Chown" || msg.Err != nil {
		t.Fatalf("chown failed: op=%q err=%v", msg.Op, msg.Err)
	}
}

func TestNameForID(t *testing.T) {
	table := map[string]int{"root": 0, "alice": 1000}
	if got := nameForID(table, 0); got != "root" {
		t.Errorf("nameForID(0) = %q, want %q", got, "root")
	}
	if got := nameForID(table, 1000); got != "alice" {
		t.Errorf("nameForID(1000) = %q, want %q", got, "alice")
	}
	if got := nameForID(table, 42); got != "" {
		t.Errorf("nameForID(42) = %q, want empty", got)
	}
	if got := nameForID(nil, 0); got != "" {
		t.Errorf("nameForID on nil table = %q, want empty", got)
	}
}

func TestCurrentOwnershipLocal(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	m := New(nil, "", dir, "", 100, 30)
	prefill := m.currentOwnership(PaneLocal, target)
	if prefill == "" {
		t.Fatalf("expected non-empty prefill for own file")
	}

	// The prefill only uses names the system tables know, so it must parse
	// back to exactly the file's real owner ids.
	users, groups := m.nameTables(PaneLocal)
	uid, gid, err := parseOwnership(prefill, users, groups)
	if err != nil {
		t.Fatalf("prefill %q does not parse: %v", prefill, err)
	}
	if uid != os.Getuid() || gid != os.Getgid() {
		t.Errorf("prefill %q resolves to %d:%d, want %d:%d", prefill, uid, gid, os.Getuid(), os.Getgid())
	}
}

func TestCurrentOwnershipRemote(t *testing.T) {
	client, cleanup := setupTestSFTPServer(t)
	defer cleanup()

	remoteDir := t.TempDir()
	target := filepath.Join(remoteDir, "f.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	m := New(client, "test-host", "", remoteDir, 100, 30)
	prefill := m.currentOwnership(PaneRemote, target)
	if prefill == "" {
		t.Fatalf("expected non-empty remote prefill")
	}
	users, groups := m.nameTables(PaneRemote)
	uid, gid, err := parseOwnership(prefill, users, groups)
	if err != nil {
		t.Fatalf("prefill %q does not parse: %v", prefill, err)
	}
	if uid != os.Getuid() || gid != os.Getgid() {
		t.Errorf("prefill %q resolves to %d:%d, want %d:%d", prefill, uid, gid, os.Getuid(), os.Getgid())
	}
}

func TestCurrentOwnershipMissingFile(t *testing.T) {
	m := New(nil, "", t.TempDir(), "", 100, 30)
	missing := filepath.Join(t.TempDir(), "nope.txt")
	if got := m.currentOwnership(PaneLocal, missing); got != "" {
		t.Errorf("expected empty prefill for missing file, got %q", got)
	}
}

func TestChownModalPrefillsCurrentOwner(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	m := New(nil, "", dir, "", 100, 30)
	m.localPane.Items = []FileItem{{Name: "f.txt", Path: target}}
	m.localPane.Cursor = 0

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if m.modal != ModalChown {
		t.Fatalf("expected ModalChown, got %v", m.modal)
	}
	val := m.textInput.Value()
	if val == "" {
		t.Fatalf("expected prefilled ownership input, got empty")
	}
	userPart, groupPart, ok := strings.Cut(val, ":")
	if !ok || userPart == "" || groupPart == "" {
		t.Errorf("prefill %q is not a filled user:group", val)
	}
}

func TestParseOwnership(t *testing.T) {
	users := map[string]int{"alice": 1000, "root": 0}
	groups := map[string]int{"staff": 100, "root": 0}

	cases := []struct {
		spec     string
		uid, gid int
		wantErr  string
	}{
		{"alice:staff", 1000, 100, ""},
		{"1000:1001", 1000, 1001, ""},
		{"alice:", 1000, -1, ""},
		{":staff", -1, 100, ""},
		{"0:0", 0, 0, ""},
		{"bob:staff", 0, 0, "unknown user"},
		{"alice:nogroup", 0, 0, "unknown group"},
		{"a:b:c", 0, 0, "expected user:group"},
		{":", 0, 0, "nothing to change"},
		{"-5", 0, 0, "invalid user id"},
	}

	for _, c := range cases {
		uid, gid, err := parseOwnership(c.spec, users, groups)
		if c.wantErr == "" {
			if err != nil {
				t.Errorf("parseOwnership(%q): unexpected error %v", c.spec, err)
				continue
			}
			if uid != c.uid || gid != c.gid {
				t.Errorf("parseOwnership(%q) = %d:%d, want %d:%d", c.spec, uid, gid, c.uid, c.gid)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("parseOwnership(%q): error = %v, want containing %q", c.spec, err, c.wantErr)
		}
	}
}

func TestParseIDTables(t *testing.T) {
	passwd := "# comment\nroot:x:0:0:root:/root:/bin/sh\nalice:x:1000:1000::/home/alice:/bin/zsh\n"
	groups := "root:x:0:root\nstaff:x:100:alice,bob\n"

	users := parsePasswdTable([]byte(passwd))
	if users["root"] != 0 || users["alice"] != 1000 || len(users) != 2 {
		t.Errorf("parsePasswdTable = %v", users)
	}
	groupsMap := parseGroupTable([]byte(groups))
	if groupsMap["root"] != 0 || groupsMap["staff"] != 100 || len(groupsMap) != 2 {
		t.Errorf("parseGroupTable = %v", groupsMap)
	}
}

func TestChownCmdNumericSkipsNameLookup(t *testing.T) {
	// A numeric-only spec must not need /etc/passwd: point the model at a
	// remote with no client is irrelevant here — use the local pane against a
	// harmless self-chown of an existing file.
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	m := New(nil, "", dir, "", 100, 30)
	spec := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	cmd := m.chownCmd(PaneLocal, target, spec)
	msg, ok := cmd().(FileOpDoneMsg)
	if !ok {
		t.Fatalf("expected FileOpDoneMsg, got %#v", msg)
	}
	if msg.Op != "Chown" || msg.Err != nil {
		t.Fatalf("self-chown failed: %v", msg.Err)
	}
}

func itoa(i int) string {
	return strings.TrimSpace(strings.Join([]string{string(rune('0' + i/1000%10)), string(rune('0' + i/100%10)), string(rune('0' + i/10%10)), string(rune('0' + i%10))}, ""))
}
