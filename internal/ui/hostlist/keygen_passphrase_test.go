package hostlist

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Submitting the keygen dialog must hand the passphrase to KeyGenOptions but
// immediately release it from the text input (TASK-secrets-hygiene.md Part 1:
// no lingering in-process copies of passphrases).
func TestKeyGenDialogClearsPassphraseAfterSubmit(t *testing.T) {
	d := NewKeyGenDialog()

	// Focus the passphrase field (field 3) and type a fake passphrase.
	d.focusedField = 3
	d.updateFocus()
	for _, r := range "s3cret-pass" {
		d.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if d.PassInput.Value() != "s3cret-pass" {
		t.Fatalf("precondition: passphrase not in input: %q", d.PassInput.Value())
	}

	done, opts, _ := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || opts == nil {
		t.Fatal("expected dialog submission with options")
	}
	if opts.Passphrase != "s3cret-pass" {
		t.Errorf("KeyGenOptions.Passphrase = %q, want the typed passphrase", opts.Passphrase)
	}
	if v := d.PassInput.Value(); v != "" {
		t.Errorf("passphrase not cleared from input after submit: %q", v)
	}
}
