package hostlist

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// ImportYubiKeyDialog is an interactive modal form for discovering and importing keys from a YubiKey.
type ImportYubiKeyDialog struct {
	ModeIndex     int
	Modes         []string
	TypeIndex     int
	Types         []string
	DirInput      textinput.Model
	ProviderInput textinput.Model

	focusedField int
	width        int
	height       int
}

// NewImportYubiKeyDialog creates and initializes an ImportYubiKeyDialog.
func NewImportYubiKeyDialog(defaultDir string) ImportYubiKeyDialog {
	if defaultDir == "" {
		defaultDir = sshkey.DefaultKeyDir()
	}

	dir := textinput.New()
	dir.Placeholder = "~/.ssh"
	dir.SetValue(defaultDir)

	provider := textinput.New()
	provider.Placeholder = "(optional PKCS#11/FIDO provider path, leave empty for auto)"

	return ImportYubiKeyDialog{
		ModeIndex:     0,
		Modes:         []string{"FIDO2 Resident Keys (ssh-keygen -K)", "PIV Smartcard (PKCS#11)"},
		TypeIndex:     0,
		Types:         []string{"ed25519-sk", "ecdsa-sk", "all"},
		DirInput:      dir,
		ProviderInput: provider,
		focusedField:  0,
		width:         64,
		height:        14,
	}
}

func (d *ImportYubiKeyDialog) nextField() {
	d.focusedField = (d.focusedField + 1) % 4
	if d.ModeIndex == 1 && d.focusedField == 1 {
		d.focusedField = 2
	}
	d.updateFocus()
}

func (d *ImportYubiKeyDialog) prevField() {
	d.focusedField = (d.focusedField + 3) % 4
	if d.ModeIndex == 1 && d.focusedField == 1 {
		d.focusedField = 0
	}
	d.updateFocus()
}

func (d *ImportYubiKeyDialog) updateFocus() {
	d.DirInput.Blur()
	d.ProviderInput.Blur()

	switch d.focusedField {
	case 2:
		d.DirInput.Focus()
	case 3:
		d.ProviderInput.Focus()
	}
}

// Update handles key navigation within the ImportYubiKeyDialog.
func (d *ImportYubiKeyDialog) Update(msg tea.Msg) (bool, *sshkey.ImportYubiKeyOptions, tea.Cmd) {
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
				d.ModeIndex = (d.ModeIndex + len(d.Modes) - 1) % len(d.Modes)
				if d.ModeIndex == 1 && d.focusedField == 1 {
					d.focusedField = 2
				}
				d.updateFocus()
				return false, nil, nil
			}
			if d.focusedField == 1 && d.ModeIndex == 0 {
				d.TypeIndex = (d.TypeIndex + len(d.Types) - 1) % len(d.Types)
				return false, nil, nil
			}

		case "right", "l":
			if d.focusedField == 0 {
				d.ModeIndex = (d.ModeIndex + 1) % len(d.Modes)
				if d.ModeIndex == 1 && d.focusedField == 1 {
					d.focusedField = 2
				}
				d.updateFocus()
				return false, nil, nil
			}
			if d.focusedField == 1 && d.ModeIndex == 0 {
				d.TypeIndex = (d.TypeIndex + 1) % len(d.Types)
				return false, nil, nil
			}

		case "enter":
			modeStr := "fido2"
			if d.ModeIndex == 1 {
				modeStr = "piv"
			}
			opts := &sshkey.ImportYubiKeyOptions{
				Mode:      modeStr,
				KeyType:   d.Types[d.TypeIndex],
				TargetDir: strings.TrimSpace(d.DirInput.Value()),
				Provider:  strings.TrimSpace(d.ProviderInput.Value()),
			}
			return true, opts, nil
		}
	}

	var cmd tea.Cmd
	switch d.focusedField {
	case 2:
		d.DirInput, cmd = d.DirInput.Update(msg)
	case 3:
		d.ProviderInput, cmd = d.ProviderInput.Update(msg)
	}

	return false, nil, cmd
}

// View renders the ImportYubiKeyDialog.
func (d ImportYubiKeyDialog) View() string {
	var modeButtons []string
	for i, m := range d.Modes {
		if i == d.ModeIndex {
			modeButtons = append(modeButtons, theme.ActiveActionButtonStyle.Render("["+m+"]"))
		} else {
			modeButtons = append(modeButtons, theme.ActionButtonStyle.Render(" "+m+" "))
		}
	}
	modeRow := strings.Join(modeButtons, " ")

	labels := []string{"Import Source:"}
	inputs := []string{modeRow}

	if d.ModeIndex == 0 {
		var typeButtons []string
		for i, t := range d.Types {
			label := strings.ToUpper(t)
			if i == d.TypeIndex {
				typeButtons = append(typeButtons, theme.ActiveActionButtonStyle.Render("["+label+"]"))
			} else {
				typeButtons = append(typeButtons, theme.ActionButtonStyle.Render(" "+label+" "))
			}
		}
		labels = append(labels, "Key Format (-t):")
		inputs = append(inputs, strings.Join(typeButtons, " "))
	}

	labels = append(labels, "Destination Dir:", "Provider Lib:")
	inputs = append(inputs, d.DirInput.View(), d.ProviderInput.View())

	var lines []string
	lines = append(lines, dialogTitleStyle.Render("Import SSH Keys from YubiKey / Hardware Token"))

	for i := 0; i < len(labels); i++ {
		fieldIdx := i
		if d.ModeIndex == 1 && i >= 1 {
			fieldIdx = i + 1
		}
		lblStyle := fieldLabelStyle
		if d.focusedField == fieldIdx {
			lblStyle = fieldActiveLabelStyle
		}
		row := lipgloss.JoinHorizontal(lipgloss.Center, lblStyle.Render(labels[i]), inputs[i])
		lines = append(lines, row)
	}

	lines = append(lines, dialogHelpStyle.Render("←/→: Select / Format • Tab/↑/↓: Navigate • Enter: Import • Esc: Cancel"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
