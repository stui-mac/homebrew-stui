package hostlist

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ui/theme"
)

// ConfirmDeleteDialog is a confirmation dialog before deleting a Host or Key.
type ConfirmDeleteDialog struct {
	Title       string
	ItemName    string
	IsKey       bool
	Confirmed   bool
	IsCompleted bool
}

// NewConfirmDeleteDialog creates a confirmation prompt.
func NewConfirmDeleteDialog(title, itemName string, isKey bool) ConfirmDeleteDialog {
	return ConfirmDeleteDialog{
		Title:    title,
		ItemName: itemName,
		IsKey:    isKey,
	}
}

// Update handles confirmation keys.
func (d *ConfirmDeleteDialog) Update(msg tea.Msg) (bool, bool) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		switch keyMsg.String() {
		case "y", "enter":
			d.Confirmed = true
			d.IsCompleted = true
			return true, true
		case "n", "esc", "q":
			d.Confirmed = false
			d.IsCompleted = true
			return true, false
		}
	}
	return false, false
}

// View renders the ConfirmDeleteDialog.
func (d ConfirmDeleteDialog) View() string {
	var lines []string
	lines = append(lines, dialogTitleStyle.Render(d.Title))
	lines = append(lines, fmt.Sprintf("Are you sure you want to delete %q?", d.ItemName))
	if d.IsKey {
		lines = append(lines, theme.ToastWarnStyle.Render("Warning: This will permanently delete both private and public key files from disk!"))
	}
	lines = append(lines, "")
	lines = append(lines, dialogHelpStyle.Render("y / Enter: Confirm Delete • n / Esc: Cancel"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
