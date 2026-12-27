package hostlist

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// KeyGenDialog is an interactive modal form for generating a new SSH key.
type KeyGenDialog struct {
	TypeIndex      int
	KeyTypes       []string
	Resident       bool
	VerifyRequired bool
	PathInput      textinput.Model
	CommentInput   textinput.Model
	PassInput      textinput.Model

	focusedField int
	width        int
	height       int
}

// NewKeyGenDialog creates and initializes a KeyGenDialog.
func NewKeyGenDialog() KeyGenDialog {
	path := textinput.New()
	path.Placeholder = "e.g. id_ed25519_custom"
	path.SetValue("id_ed25519")
	path.Focus()

	comment := textinput.New()
	comment.Placeholder = "e.g. user@example.com"

	pass := textinput.New()
	pass.Placeholder = "(optional passphrase)"
	pass.EchoMode = textinput.EchoPassword
	pass.EchoCharacter = '•'

	return KeyGenDialog{
		TypeIndex:      0,
		KeyTypes:       []string{"ed25519", "rsa", "ecdsa", "ed25519-sk", "ecdsa-sk"},
		Resident:       false,
		VerifyRequired: false,
		PathInput:      path,
		CommentInput:   comment,
		PassInput:      pass,
		focusedField:   0,
		width:          60,
		height:         16,
	}
}

func (d KeyGenDialog) isFIDOType() bool {
	kt := d.KeyTypes[d.TypeIndex]
	return strings.Contains(kt, "-sk")
}

func (d KeyGenDialog) totalFields() int {
	if d.isFIDOType() {
		return 6
	}
	return 4
}

func (d *KeyGenDialog) nextField() {
	d.focusedField = (d.focusedField + 1) % d.totalFields()
	d.updateFocus()
}

func (d *KeyGenDialog) prevField() {
	total := d.totalFields()
	d.focusedField = (d.focusedField + total - 1) % total
	d.updateFocus()
}

func (d *KeyGenDialog) updateFocus() {
	d.PathInput.Blur()
	d.CommentInput.Blur()
	d.PassInput.Blur()

	switch d.focusedField {
	case 1:
		d.PathInput.Focus()
	case 2:
		d.CommentInput.Focus()
	case 3:
		d.PassInput.Focus()
	}
}

// Update handles key navigation within the KeyGenDialog.
func (d *KeyGenDialog) Update(msg tea.Msg) (bool, *sshkey.KeyGenOptions, tea.Cmd) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "esc":
			return true, nil, nil // Cancelled

		case "tab", "down":
			d.nextField()
			return false, nil, nil

		case "shift+tab", "up":
			d.prevField()
			return false, nil, nil

		case "left", "h":
			if d.focusedField == 0 {
				d.TypeIndex = (d.TypeIndex + len(d.KeyTypes) - 1) % len(d.KeyTypes)
				d.updateDefaultFilename()
				return false, nil, nil
			} else if d.isFIDOType() && d.focusedField >= 4 {
				if d.focusedField == 4 {
					d.Resident = !d.Resident
				} else {
					d.VerifyRequired = !d.VerifyRequired
				}
				return false, nil, nil
			}

		case "right", "l":
			if d.focusedField == 0 {
				d.TypeIndex = (d.TypeIndex + 1) % len(d.KeyTypes)
				d.updateDefaultFilename()
				return false, nil, nil
			} else if d.isFIDOType() && d.focusedField >= 4 {
				if d.focusedField == 4 {
					d.Resident = !d.Resident
				} else {
					d.VerifyRequired = !d.VerifyRequired
				}
				return false, nil, nil
			}

		case " ":
			if d.isFIDOType() && d.focusedField >= 4 {
				if d.focusedField == 4 {
					d.Resident = !d.Resident
				} else {
					d.VerifyRequired = !d.VerifyRequired
				}
				return false, nil, nil
			}

		case "enter":
			filename := strings.TrimSpace(d.PathInput.Value())
			if filename == "" {
				filename = "id_" + d.KeyTypes[d.TypeIndex]
			}

			opts := &sshkey.KeyGenOptions{
				Type:           d.KeyTypes[d.TypeIndex],
				Filename:       filename,
				Comment:        strings.TrimSpace(d.CommentInput.Value()),
				Passphrase:     d.PassInput.Value(),
				Resident:       d.isFIDOType() && d.Resident,
				VerifyRequired: d.isFIDOType() && d.VerifyRequired,
			}
			// Memory hygiene: release the passphrase from the text input as
			// soon as it has been handed to the options (the dialog is closed
			// right after; the bubbles input keeps no other copies once the
			// value is replaced).
			d.PassInput.SetValue("")
			return true, opts, nil
		}
	}

	var cmd tea.Cmd
	switch d.focusedField {
	case 1:
		d.PathInput, cmd = d.PathInput.Update(msg)
	case 2:
		d.CommentInput, cmd = d.CommentInput.Update(msg)
	case 3:
		d.PassInput, cmd = d.PassInput.Update(msg)
	}

	return false, nil, cmd
}

func (d *KeyGenDialog) updateDefaultFilename() {
	kt := d.KeyTypes[d.TypeIndex]
	switch kt {
	case "rsa":
		d.PathInput.SetValue("id_rsa")
	case "ecdsa":
		d.PathInput.SetValue("id_ecdsa")
	case "ed25519-sk":
		d.PathInput.SetValue("id_ed25519_sk")
	case "ecdsa-sk":
		d.PathInput.SetValue("id_ecdsa_sk")
	default:
		d.PathInput.SetValue("id_ed25519")
	}
}

// View renders the KeyGenDialog.
func (d KeyGenDialog) View() string {
	var typeButtons []string
	for i, t := range d.KeyTypes {
		label := strings.ToUpper(t)
		if i == d.TypeIndex {
			typeButtons = append(typeButtons, theme.ActiveActionButtonStyle.Render("["+label+"]"))
		} else {
			typeButtons = append(typeButtons, theme.ActionButtonStyle.Render(" "+label+" "))
		}
	}
	typeRow := strings.Join(typeButtons, " ")

	labels := []string{"Key Type:", "Key Filename:", "Comment / Email:", "Passphrase:"}
	inputs := []string{
		typeRow,
		d.PathInput.View(),
		d.CommentInput.View(),
		d.PassInput.View(),
	}

	if d.isFIDOType() {
		labels = append(labels, "Resident Key:")
		var resBtn string
		if d.Resident {
			resBtn = theme.ActiveActionButtonStyle.Render("[YES - Store on YubiKey]")
		} else {
			resBtn = theme.ActionButtonStyle.Render(" NO (file stub only) ")
		}
		inputs = append(inputs, resBtn)

		labels = append(labels, "Verify Required:")
		var vrBtn string
		if d.VerifyRequired {
			vrBtn = theme.ActiveActionButtonStyle.Render("[YES - Require PIN/Touch]")
		} else {
			vrBtn = theme.ActionButtonStyle.Render(" NO (key-only auth) ")
		}
		inputs = append(inputs, vrBtn)
	}

	var lines []string
	lines = append(lines, dialogTitleStyle.Render("Generate New SSH Key"))

	for i := 0; i < len(labels); i++ {
		lblStyle := fieldLabelStyle
		if d.focusedField == i {
			lblStyle = fieldActiveLabelStyle
		}
		row := lipgloss.JoinHorizontal(lipgloss.Center, lblStyle.Render(labels[i]), inputs[i])
		lines = append(lines, row)
	}

	lines = append(lines, dialogHelpStyle.Render("←/→: Select / Toggle • Tab/↑/↓: Navigate • Enter: Generate • Esc: Cancel"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
