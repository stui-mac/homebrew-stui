package hostlist

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshconfig"
)

// The host form exposes the optional StuiRestore command and round-trips it
// into the saved HostEntry.
func TestHostFormRestoreCommandRoundTrip(t *testing.T) {
	entry := sshconfig.HostEntry{
		Alias:          "web-1",
		HostName:       "10.0.0.1",
		RestoreCommand: "tmux new -A -s main",
	}
	d := NewHostFormDialog(&entry)
	if d.RestoreInput.Value() != "tmux new -A -s main" {
		t.Fatalf("restore input not seeded: %q", d.RestoreInput.Value())
	}
	if !strings.Contains(d.View(), "Restore Cmd:") {
		t.Error("form view missing Restore Cmd field")
	}

	// Navigate to the restore field (5 tabs from the top) and type a command.
	for i := 0; i < 5; i++ {
		d.nextField()
	}
	if d.focusedField != 5 {
		t.Fatalf("focusedField = %d, want 5", d.focusedField)
	}
	d.RestoreInput.SetValue("tail -f /var/log/app.log")

	// Submitting produces an entry carrying the command.
	_, saved, _ := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if saved == nil {
		t.Fatal("form did not produce an entry")
	}
	if saved.RestoreCommand != "tail -f /var/log/app.log" {
		t.Errorf("saved.RestoreCommand = %q", saved.RestoreCommand)
	}
}
