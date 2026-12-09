package hostlist

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// PickIdentityDialog is an interactive modal dialog for picking an identity key to assign to a host.
type PickIdentityDialog struct {
	Title     string
	HostAlias string
	Keys      []sshkey.SSHKey
	Cursor    int
	width     int
	height    int
}

// NewPickIdentityDialog creates and initializes a PickIdentityDialog.
func NewPickIdentityDialog(hostAlias string, keys []sshkey.SSHKey) PickIdentityDialog {
	title := "Pick Identity Key"
	if hostAlias != "" {
		title = fmt.Sprintf("Assign Identity Key to Host: %s", hostAlias)
	}
	return PickIdentityDialog{
		Title:     title,
		HostAlias: hostAlias,
		Keys:      keys,
		Cursor:    0,
		width:     68,
		height:    16,
	}
}

// Update handles navigation within PickIdentityDialog.
// Returns (done bool, selectedPath string, cancelled bool)
func (d *PickIdentityDialog) Update(msg tea.Msg) (bool, string, bool) {
	totalOptions := len(d.Keys) + 1 // Option 0: [None / Clear Identity]
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "esc", "q":
			return true, "", true // Cancelled
		case "up", "k":
			if d.Cursor > 0 {
				d.Cursor--
			}
			return false, "", false
		case "down", "j":
			if d.Cursor < totalOptions-1 {
				d.Cursor++
			}
			return false, "", false
		case "enter":
			if d.Cursor == 0 {
				return true, "", false // Cleared identity
			}
			idx := d.Cursor - 1
			if idx >= 0 && idx < len(d.Keys) {
				return true, sshkey.TildePath(d.Keys[idx].Path), false
			}
			return true, "", false
		}
	}
	return false, "", false
}

// View renders the PickIdentityDialog.
func (d PickIdentityDialog) View() string {
	var lines []string
	lines = append(lines, dialogTitleStyle.Render(d.Title))
	lines = append(lines, "Select an identity file / SSH key to assign:")
	lines = append(lines, "")

	if len(d.Keys) == 0 {
		lines = append(lines, lipgloss.NewStyle().Foreground(theme.ColorSubtext).Render("  No SSH keys discovered in ~/.ssh directory."))
		lines = append(lines, lipgloss.NewStyle().Foreground(theme.ColorMuted).Render("  Generate a key in the Keys tab (press 'a') first."))
	} else {
		// Option 0: None
		nonePrefix := "   "
		noneStyle := lipgloss.NewStyle().Foreground(theme.ColorSubtext)
		if d.Cursor == 0 {
			nonePrefix = " > "
			noneStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorPrimary)
		}
		lines = append(lines, noneStyle.Render(nonePrefix+"[None / Clear Identity File]"))

		// Keys
		for i, k := range d.Keys {
			prefix := "   "
			itemStyle := lipgloss.NewStyle().Foreground(theme.ColorText)
			if d.Cursor == i+1 {
				prefix = " > "
				itemStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorSecondary)
			}

			pathStr := sshkey.TildePath(k.Path)
			typeBadge := keyBadgeStyle.Render("[" + k.ShortType + "]")
			commentStr := ""
			if k.Comment != "" {
				commentStr = lipgloss.NewStyle().Foreground(theme.ColorSubtext).Render(" (" + k.Comment + ")")
			}
			agentStr := ""
			if k.InAgent {
				agentStr = lipgloss.NewStyle().Foreground(theme.ColorGreen).Render(" [agent]")
			}

			row := fmt.Sprintf("%s%-26s %s%s%s", prefix, pathStr, typeBadge, commentStr, agentStr)
			lines = append(lines, itemStyle.Render(row))
		}
	}

	lines = append(lines, dialogHelpStyle.Render("↑/↓ / j/k: Navigate • Enter: Select Identity Key • Esc: Cancel"))
	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
