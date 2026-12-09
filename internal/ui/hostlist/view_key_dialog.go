package hostlist

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// ViewKeyDialog displays the full public key string and metadata.
type ViewKeyDialog struct {
	Key     sshkey.SSHKey
	Copied  bool
	CopyErr error
}

// NewViewKeyDialog creates and initializes a ViewKeyDialog.
func NewViewKeyDialog(key sshkey.SSHKey) ViewKeyDialog {
	if strings.TrimSpace(key.PublicKey) == "" {
		key.PublicKey = sshkey.GetPublicKeyForInsertion(key)
	}
	return ViewKeyDialog{
		Key:     key,
		Copied:  false,
		CopyErr: nil,
	}
}

// Update handles key actions within the ViewKeyDialog.
func (d *ViewKeyDialog) Update(msg tea.Msg) bool {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "esc", "enter", "q":
			return true // Close dialog
		case "c", "y":
			pubKey := sshkey.GetPublicKeyForInsertion(d.Key)
			if pubKey == "" {
				pubKey = strings.TrimSpace(d.Key.PublicKey)
			}
			if pubKey != "" {
				if err := sshkey.CopyToClipboard(pubKey); err != nil {
					d.CopyErr = err
					d.Copied = false
				} else {
					d.Copied = true
					d.CopyErr = nil
				}
			} else {
				d.CopyErr = fmt.Errorf("no public key available to copy")
				d.Copied = false
			}
		}
	}
	return false
}

// View renders the ViewKeyDialog.
func (d ViewKeyDialog) View() string {
	var lines []string
	lines = append(lines, dialogTitleStyle.Render(fmt.Sprintf("SSH Public Key: %s", d.Key.ShortType)))

	lines = append(lines, fmt.Sprintf("Path:        %s", d.Key.PubPath))
	lines = append(lines, fmt.Sprintf("Type:        %s", d.Key.Type))
	lines = append(lines, fmt.Sprintf("Fingerprint: %s", d.Key.Fingerprint))
	if d.Key.Comment != "" {
		lines = append(lines, fmt.Sprintf("Comment:     %s", d.Key.Comment))
	}
	lines = append(lines, "")
	lines = append(lines, "Public Key (authorized_keys format):")

	displayKey := d.Key.PublicKey
	if strings.TrimSpace(displayKey) == "" {
		displayKey = sshkey.GetPublicKeyForInsertion(d.Key)
		if displayKey == "" {
			displayKey = "(no public key available)"
		}
	}

	pubBox := lipgloss.NewStyle().
		Border(lipgloss.NormalBorder()).
		BorderForeground(theme.ColorHighlight).
		Background(theme.ColorDarkBg).
		Padding(0, 1).
		Width(64).
		Render(displayKey)

	lines = append(lines, pubBox)

	if d.Copied {
		lines = append(lines, theme.ToastSuccessStyle.Render("✓ Public key copied to clipboard!"))
	} else if d.CopyErr != nil {
		lines = append(lines, theme.ToastWarnStyle.Render(fmt.Sprintf("Failed to copy: %v", d.CopyErr)))
	}

	lines = append(lines, dialogHelpStyle.Render("c / y: Copy Public Key • Enter / Esc / q: Close"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
