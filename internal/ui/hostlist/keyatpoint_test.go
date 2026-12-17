package hostlist

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshkey"
)

func probeKeys(n int) []sshkey.SSHKey {
	keys := make([]sshkey.SSHKey, n)
	for i := range keys {
		keys[i] = sshkey.SSHKey{
			Path:        "/home/u/.ssh/key" + string(rune('a'+i)),
			Type:        "ssh-ed25519",
			Bits:        255,
			Fingerprint: "SHA256:probe" + string(rune('a'+i)),
		}
	}
	return keys
}

func TestKeyAtPoint_HitsEachKeyRow(t *testing.T) {
	keys := probeKeys(5)
	m := New(nil, "/tmp/config", 80, 20)
	m.SetKeys(keys)
	m.SetActiveTab(TabKeys)

	// Same chrome as the hosts list: empty title line + 2-line status bar,
	// then two-line item blocks.
	const chrome = 3
	for i := range keys {
		for _, offset := range []int{0, 1} {
			y := chrome + i*2 + offset
			got, ok := m.KeyAtPoint(y)
			if !ok {
				t.Errorf("KeyAtPoint(%d): miss on key %q row line %d", y, keys[i].Path, offset)
				continue
			}
			if got.Path != keys[i].Path {
				t.Errorf("KeyAtPoint(%d): got %q, want %q", y, got.Path, keys[i].Path)
			}
		}
	}
}

func TestKeyAtPoint_MissesChromeAndEmptySpace(t *testing.T) {
	keys := probeKeys(3)
	m := New(nil, "/tmp/config", 80, 20)
	m.SetKeys(keys)
	m.SetActiveTab(TabKeys)

	for _, y := range []int{-1, 0, 1, 2, 9, 19, 100} {
		if _, ok := m.KeyAtPoint(y); ok {
			t.Errorf("KeyAtPoint(%d): expected miss on chrome/empty space", y)
		}
	}
}

func TestKeyAtPoint_RequiresKeysTabAndNoDialog(t *testing.T) {
	keys := probeKeys(3)
	m := New(nil, "/tmp/config", 80, 20)
	m.SetKeys(keys)

	// Hosts tab active: key clicks must not resolve.
	if _, ok := m.KeyAtPoint(3); ok {
		t.Errorf("KeyAtPoint on Hosts tab: expected miss")
	}

	m.SetActiveTab(TabKeys)
	if _, ok := m.KeyAtPoint(3); !ok {
		t.Fatalf("KeyAtPoint on Keys tab: expected hit")
	}

	withDialog, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	if !withDialog.IsDialogOpen() {
		t.Fatalf("expected view-key dialog to open")
	}
	if _, ok := withDialog.KeyAtPoint(3); ok {
		t.Errorf("KeyAtPoint with dialog open: expected miss")
	}
}

func TestKeyAtPoint_OpenViewKeyDialogFor(t *testing.T) {
	keys := probeKeys(2)
	m := New(nil, "/tmp/config", 80, 20)
	m.SetKeys(keys)
	m.SetActiveTab(TabKeys)

	got, ok := m.KeyAtPoint(3)
	if !ok {
		t.Fatalf("KeyAtPoint(3): miss")
	}
	m.OpenViewKeyDialogFor(got)
	if !m.IsDialogOpen() {
		t.Fatalf("OpenViewKeyDialogFor did not open the dialog")
	}
	if view := m.View(); view == "" {
		t.Errorf("expected dialog view content")
	}
}
