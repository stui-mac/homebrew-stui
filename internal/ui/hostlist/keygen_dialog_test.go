package hostlist

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// FIDO (-sk) key types must expose a verify-required toggle that maps to
// KeyGenOptions.VerifyRequired (ssh-keygen -O verify-required).
func TestKeyGenDialogVerifyRequiredToggle(t *testing.T) {
	d := NewKeyGenDialog()

	// Non-FIDO default (ed25519) has no toggles and 4 fields.
	if d.totalFields() != 4 {
		t.Fatalf("totalFields for ed25519 = %d, want 4", d.totalFields())
	}
	if strings.Contains(d.View(), "Verify Required") {
		t.Error("verify-required toggle should not be shown for non-FIDO key types")
	}

	// Switch to ed25519-sk.
	d.TypeIndex = 3
	d.updateDefaultFilename()
	if !d.isFIDOType() {
		t.Fatalf("expected FIDO type, got %q", d.KeyTypes[d.TypeIndex])
	}
	if d.totalFields() != 6 {
		t.Fatalf("totalFields for FIDO type = %d, want 6", d.totalFields())
	}

	// Navigate to field 5 (Verify Required) and toggle it.
	d.focusedField = 5
	d.updateFocus()
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !d.VerifyRequired {
		t.Error("expected VerifyRequired to be true after toggling")
	}

	// Verify the toggle is rendered.
	if !strings.Contains(d.View(), "Verify Required") {
		t.Error("verify-required toggle should be rendered for FIDO key types")
	}

	// Toggling back off again via space.
	d.Update(tea.KeyMsg{Type: tea.KeySpace})
	if d.VerifyRequired {
		t.Error("expected VerifyRequired to be false after second toggle")
	}

	// Field 4 must still toggle Resident, not VerifyRequired.
	d.focusedField = 4
	d.updateFocus()
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !d.Resident || d.VerifyRequired {
		t.Errorf("field 4 should toggle Resident only: resident=%v verify=%v", d.Resident, d.VerifyRequired)
	}
}

// Submitting the dialog with verify-required enabled must populate the
// generated KeyGenOptions accordingly.
func TestKeyGenDialogVerifyRequiredInOptions(t *testing.T) {
	d := NewKeyGenDialog()

	// Move to ed25519-sk.
	d.TypeIndex = 3
	d.updateDefaultFilename()

	// Enable verify-required (field 5).
	d.focusedField = 5
	d.updateFocus()
	d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})

	// Submit.
	done, opts, _ := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || opts == nil {
		t.Fatal("expected dialog submission with options")
	}
	if !opts.VerifyRequired {
		t.Error("expected KeyGenOptions.VerifyRequired to be true")
	}
	if opts.Resident {
		t.Error("expected Resident to remain false")
	}
}

// Verify-required must never leak into non-FIDO key options.
func TestKeyGenDialogVerifyRequiredNotForNonFIDO(t *testing.T) {
	d := NewKeyGenDialog()
	d.VerifyRequired = true // stale state, e.g. toggled before switching type

	done, opts, _ := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || opts == nil {
		t.Fatal("expected dialog submission with options")
	}
	if opts.VerifyRequired {
		t.Error("expected VerifyRequired to be false for non-FIDO type")
	}
}
