package hostlist

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/ui/theme"
)

// ErrorDialog is a simple modal that displays an error message to the user.
// It is dismissed with Enter or Esc.
type ErrorDialog struct {
	Title   string
	Message string
}

// NewErrorDialog creates an ErrorDialog with the given title and message.
func NewErrorDialog(title, message string) ErrorDialog {
	return ErrorDialog{
		Title:   title,
		Message: message,
	}
}

// Update handles key input for the ErrorDialog.
// Returns true when the dialog should be dismissed.
func (d ErrorDialog) Update(msg tea.Msg) bool {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false
	}
	switch keyMsg.String() {
	case "enter", "esc", "q":
		return true
	}
	return false
}

// View renders the ErrorDialog.
func (d ErrorDialog) View() string {
	errStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(theme.ColorRed)

	var lines []string
	lines = append(lines, dialogTitleStyle.Render(d.Title))
	lines = append(lines, errStyle.Render(d.Message))
	lines = append(lines, dialogHelpStyle.Render("Enter/Esc: Dismiss"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
