package theme

import (
	"github.com/charmbracelet/lipgloss"
	"stui/internal/sshconfig"
)

var (
	// Palette Colors
	ColorPrimary   = lipgloss.Color("#7D56F4")
	ColorSecondary = lipgloss.Color("#CBA6F7")
	ColorBlue      = lipgloss.Color("#89B4FA")
	ColorGreen     = lipgloss.Color("#A6E3A1")
	ColorYellow    = lipgloss.Color("#F9E2AF")
	ColorOrange    = lipgloss.Color("#FAB387")
	ColorRed       = lipgloss.Color("#F38BA8")
	ColorMuted     = lipgloss.Color("#6C7086")
	ColorSubtext   = lipgloss.Color("#A6ADC8")
	ColorText      = lipgloss.Color("#CDD6F4")
	ColorDarkBg    = lipgloss.Color("#181825")
	ColorSurface   = lipgloss.Color("#1E1E2E")
	ColorSurface2  = lipgloss.Color("#313244")
	ColorHighlight = lipgloss.Color("#45475A")

	// Header Styles
	AppTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(ColorPrimary).
			Padding(0, 1)

	VersionStyle = lipgloss.NewStyle().
			Foreground(ColorSubtext).
			Background(ColorSurface2).
			Padding(0, 1)

	HeaderBarStyle = lipgloss.NewStyle().
			Background(ColorDarkBg).
			Padding(0, 1).
			Height(1)

	HeaderHostStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorBlue).
			Padding(0, 1)

	// Status Badges
	BadgeDisconnected = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(ColorMuted).
				Padding(0, 1)

	BadgeConnecting = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(ColorYellow).
			Padding(0, 1)

	BadgeConnected = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(ColorGreen).
			Padding(0, 1)

	BadgeLost = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(ColorRed).
			Padding(0, 1)

	// BadgeReconnecting: amber family, between Connecting (yellow) and Lost (red).
	BadgeReconnecting = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#11111B")).
				Background(ColorOrange).
				Padding(0, 1)

	// Footer & Keymap Styles
	FooterBarStyle = lipgloss.NewStyle().
			Background(ColorDarkBg).
			Padding(0, 1)

	HelpKeyStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorSecondary)

	HelpDescStyle = lipgloss.NewStyle().
			Foreground(ColorMuted)

	HelpSepStyle = lipgloss.NewStyle().
			Foreground(ColorHighlight)

	// Toast & Alert Styles
	ToastSuccessStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#11111B")).
				Background(ColorGreen).
				Padding(0, 1)

	ToastErrorStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(ColorRed).
			Padding(0, 1)

	ToastInfoStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(ColorBlue).
			Padding(0, 1)

	ToastWarnStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(ColorYellow).
			Padding(0, 1)

	// Panel & Box Styles
	PanelStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorPrimary).
			Background(ColorSurface).
			Padding(1, 2)

	SubtlePanelStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(ColorHighlight).
				Background(ColorSurface).
				Padding(1, 2)

	// Button Styles
	ActionButtonStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(ColorText).
				Background(ColorSurface2).
				Padding(0, 2).
				MarginRight(1)

	ActiveActionButtonStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#11111B")).
				Background(ColorGreen).
				Padding(0, 2).
				MarginRight(1)

	DangerActionButtonStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(ColorRed).
				Padding(0, 2).
				MarginRight(1)
)

// RenderStatusBadge returns the styled status badge for a ConnectionState.
func RenderStatusBadge(state sshconfig.ConnectionState) string {
	switch state {
	case sshconfig.StateConnected:
		return BadgeConnected.Render("CONNECTED")
	case sshconfig.StateConnecting:
		return BadgeConnecting.Render("CONNECTING")
	case sshconfig.StateLost:
		return BadgeLost.Render("LOST")
	case sshconfig.StateReconnecting:
		return BadgeReconnecting.Render("RECONNECTING")
	default:
		return BadgeDisconnected.Render("DISCONNECTED")
	}
}
