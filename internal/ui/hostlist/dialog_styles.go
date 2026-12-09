package hostlist

import (
	"github.com/charmbracelet/lipgloss"

	"stui/internal/ui/theme"
)

var (
	dialogBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(theme.ColorPrimary).
			Background(theme.ColorSurface).
			Padding(1, 2)

	dialogTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(theme.ColorPrimary).
				Padding(0, 1).
				MarginBottom(1)

	fieldLabelStyle = lipgloss.NewStyle().
			Foreground(theme.ColorSubtext).
			Width(18)

	fieldActiveLabelStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(theme.ColorSecondary).
				Width(18)

	dialogHelpStyle = lipgloss.NewStyle().
			Foreground(theme.ColorMuted).
			MarginTop(1)

	keyBadgeStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(theme.ColorSecondary)
)
