package sftpview

import (
	"github.com/charmbracelet/lipgloss"
)

var (
	// Active pane border style
	activePaneBorder = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("#7D56F4")).
				Padding(0, 0)

	// Inactive pane border style
	inactivePaneBorder = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("#444444")).
				Padding(0, 0)

	// Pane Header styles
	activeHeaderStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(lipgloss.Color("#5F5FD7")).
				Padding(0, 1)

	inactiveHeaderStyle = lipgloss.NewStyle().
				Bold(false).
				Foreground(lipgloss.Color("#888888")).
				Background(lipgloss.Color("#222222")).
				Padding(0, 1)

	// Column Header style
	columnHeaderStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#A0A0A0")).
				Background(lipgloss.Color("#1C1C1C"))

	// Row styles
	cursorRowStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#3B3B54"))

	selectedRowStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFE700")).
				Background(lipgloss.Color("#2E2B00"))

	cursorSelectedRowStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(lipgloss.Color("#4E4B00"))

	dirItemStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#5FD7FF"))

	fileItemStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E0E0E0"))

	symlinkItemStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#D787FF"))

	// Status and footer styles
	footerBarStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")).
			Background(lipgloss.Color("#181818")).
			Padding(0, 1)

	toastSuccessStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#00FFAF")).
				Background(lipgloss.Color("#003311")).
				Padding(0, 1).
				Bold(true)

	toastErrorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF5F5F")).
			Background(lipgloss.Color("#330000")).
			Padding(0, 1).
			Bold(true)

	// Modal Dialog styles
	modalBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(lipgloss.Color("#FF8700")).
			Background(lipgloss.Color("#1C1C1C")).
			Padding(1, 2)

	modalTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFD700")).
			MarginBottom(1)
)
