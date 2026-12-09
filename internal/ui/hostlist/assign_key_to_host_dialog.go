package hostlist

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// AssignKeyToHostDialog is an interactive modal dialog for assigning an SSH key to a selected host.
type AssignKeyToHostDialog struct {
	Title   string
	KeyPath string
	KeyType string
	Hosts   []sshconfig.HostEntry
	Cursor  int
	width   int
	height  int
}

// NewAssignKeyToHostDialog creates an AssignKeyToHostDialog.
func NewAssignKeyToHostDialog(key sshkey.SSHKey, hosts []sshconfig.HostEntry) AssignKeyToHostDialog {
	return AssignKeyToHostDialog{
		Title:   fmt.Sprintf("Assign %s Key (%s) to Host", key.ShortType, sshkey.TildePath(key.Path)),
		KeyPath: sshkey.TildePath(key.Path),
		KeyType: key.ShortType,
		Hosts:   hosts,
		Cursor:  0,
		width:   68,
		height:  16,
	}
}

// Update handles navigation within AssignKeyToHostDialog.
// Returns (done bool, selectedHost string, cancelled bool)
func (d *AssignKeyToHostDialog) Update(msg tea.Msg) (bool, string, bool) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "esc", "q":
			return true, "", true
		case "up", "k":
			if d.Cursor > 0 {
				d.Cursor--
			}
			return false, "", false
		case "down", "j":
			if d.Cursor < len(d.Hosts)-1 {
				d.Cursor++
			}
			return false, "", false
		case "enter":
			if len(d.Hosts) > 0 && d.Cursor >= 0 && d.Cursor < len(d.Hosts) {
				return true, d.Hosts[d.Cursor].Alias, false
			}
			return true, "", true
		}
	}
	return false, "", false
}

// View renders the AssignKeyToHostDialog.
func (d AssignKeyToHostDialog) View() string {
	var lines []string
	lines = append(lines, dialogTitleStyle.Render(d.Title))
	lines = append(lines, "Select a host to associate with this identity key:")
	lines = append(lines, "")

	if len(d.Hosts) == 0 {
		lines = append(lines, lipgloss.NewStyle().Foreground(theme.ColorSubtext).Render("  No SSH hosts available in configuration."))
	} else {
		for i, h := range d.Hosts {
			prefix := "   "
			itemStyle := lipgloss.NewStyle().Foreground(theme.ColorText)
			if d.Cursor == i {
				prefix = " > "
				itemStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorSecondary)
			}

			userHost := h.HostName
			if h.User != "" {
				userHost = h.User + "@" + h.HostName
			}
			row := fmt.Sprintf("%s%-20s %s", prefix, h.Alias, lipgloss.NewStyle().Foreground(theme.ColorSubtext).Render("("+userHost+")"))
			lines = append(lines, itemStyle.Render(row))
		}
	}

	lines = append(lines, dialogHelpStyle.Render("↑/↓ / j/k: Navigate • Enter: Assign Key to Host • Esc: Cancel"))
	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
