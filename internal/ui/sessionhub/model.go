package sessionhub

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/ui/theme"
)

// ActionButton identifies one of the interactive action buttons.
type ActionButton int

const (
	ButtonShell ActionButton = iota
	ButtonSFTP
	ButtonDisconnect
	ButtonBack
	ButtonCount
)

type tickMsg time.Time

var (
	cardStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(theme.ColorPrimary).
			Background(theme.ColorSurface).
			Padding(1, 2).
			MarginBottom(1)

	labelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(theme.ColorSubtext).
		// Wide enough for the longest label ("Connection State:" is 17
		// chars); lipgloss word-wraps content that overflows Width.
		Width(18)

	valueStyle = lipgloss.NewStyle().
			Foreground(theme.ColorText)

	highlightValueStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(theme.ColorBlue)

	socketPathStyle = lipgloss.NewStyle().
			Foreground(theme.ColorMuted)

	sectionHeaderStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(theme.ColorYellow).
				MarginTop(1).
				MarginBottom(1)
)

// Model represents the connected session hub dashboard component.
type Model struct {
	Host          sshconfig.HostEntry
	Session       *master.MasterSession
	ConnectedAt   time.Time
	ActiveButton  ActionButton
	Width         int
	Height        int
	StatusMessage string
}

// New creates a new sessionhub Model.
func New(host sshconfig.HostEntry, session *master.MasterSession, width, height int) Model {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}

	return Model{
		Host:         host,
		Session:      session,
		ConnectedAt:  time.Now(),
		ActiveButton: ButtonShell,
		Width:        width,
		Height:       height,
	}
}

// Init starts the periodic timer for uptime tracking.
func (m Model) Init() tea.Cmd {
	return m.tickCmd()
}

func (m Model) tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// SetHost updates the current host and session.
func (m *Model) SetHost(host sshconfig.HostEntry, session *master.MasterSession) {
	m.Host = host
	m.Session = session
	m.ConnectedAt = time.Now()
	m.ActiveButton = ButtonShell
}

// SetSize updates dimensions.
func (m *Model) SetSize(width, height int) {
	m.Width = width
	m.Height = height
}

// Update handles incoming messages for the session hub.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case tickMsg:
		return m, m.tickCmd()

	case SetHostMsg:
		m.SetHost(msg.Host, msg.Session)
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "tab", "right", "l", "j", "down":
			m.ActiveButton = (m.ActiveButton + 1) % ButtonCount
			return m, nil

		case "shift+tab", "left", "h", "k", "up":
			m.ActiveButton = (m.ActiveButton + ButtonCount - 1) % ButtonCount
			return m, nil

		case "enter", " ":
			return m, m.triggerCurrentButton()

		case "s", "S":
			m.ActiveButton = ButtonShell
			return m, m.triggerButton(ButtonShell)

		case "f", "F":
			m.ActiveButton = ButtonSFTP
			return m, m.triggerButton(ButtonSFTP)

		case "d", "D":
			m.ActiveButton = ButtonDisconnect
			return m, m.triggerButton(ButtonDisconnect)

		case "b", "B", "esc", "q", "Q":
			m.ActiveButton = ButtonBack
			return m, m.triggerButton(ButtonBack)
		}
	}

	return m, nil
}

func (m Model) triggerCurrentButton() tea.Cmd {
	return m.triggerButton(m.ActiveButton)
}

func (m Model) triggerButton(btn ActionButton) tea.Cmd {
	sockPath := ""
	if m.Session != nil {
		sockPath = m.Session.SocketPath
	}

	switch btn {
	case ButtonShell:
		return func() tea.Msg {
			return OpenShellMsg{
				Host:       m.Host.Alias,
				SocketPath: sockPath,
				Session:    m.Session,
			}
		}

	case ButtonSFTP:
		return func() tea.Msg {
			return LaunchSFTPMsg{
				Host:       m.Host.Alias,
				SocketPath: sockPath,
				Session:    m.Session,
			}
		}

	case ButtonDisconnect:
		return func() tea.Msg {
			return DisconnectMsg{
				Host: m.Host.Alias,
			}
		}

	case ButtonBack:
		return func() tea.Msg {
			return BackToHostListMsg{}
		}
	}

	return nil
}

// View renders the session hub dashboard.
func (m Model) View() string {
	var b strings.Builder

	// Host Summary Card
	var cardContent strings.Builder

	// Target alias & hostname
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("Target Alias:"), highlightValueStyle.Render(m.Host.Alias)))

	hostName := m.Host.HostName
	if hostName == "" {
		hostName = m.Host.Alias
	}
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("Remote Host:"), valueStyle.Render(hostName)))

	user := m.Host.User
	if user == "" {
		user = "(default)"
	}
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("User:"), valueStyle.Render(user)))

	port := m.Host.Port
	if port <= 0 {
		port = 22
	}
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("Port:"), valueStyle.Render(fmt.Sprintf("%d", port))))

	// Uptime calculation
	uptime := time.Since(m.ConnectedAt).Truncate(time.Second)
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("Session Uptime:"), valueStyle.Render(uptime.String())))

	// Master socket path
	sockPath := "(none)"
	if m.Session != nil && m.Session.SocketPath != "" {
		sockPath = m.Session.SocketPath
	}
	cardContent.WriteString(fmt.Sprintf("%s %s\n", labelStyle.Render("Master Socket:"), socketPathStyle.Render(sockPath)))

	// Status badge
	state := sshconfig.StateConnected
	if m.Session != nil {
		state = m.Session.GetState()
	}
	cardContent.WriteString(fmt.Sprintf("%s %s", labelStyle.Render("Connection State:"), theme.RenderStatusBadge(state)))

	cardWidth := m.Width - 6
	if cardWidth < 20 {
		cardWidth = 20
	}
	if cardWidth > m.Width-2 && m.Width > 2 {
		cardWidth = m.Width - 2
	}

	// Render with Width only: Width sizes the content area and lipgloss adds
	// border + padding on top. A MaxWidth equal to cardWidth would truncate the
	// finished block (border included) and chop off the right border, so long
	// content lines are truncated to the content width up front instead.
	contentWidth := cardWidth
	lines := strings.Split(cardContent.String(), "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, contentWidth, "…")
	}
	b.WriteString(cardStyle.Width(cardWidth).Render(strings.Join(lines, "\n")))
	b.WriteString("\n\n")

	// Actions section
	b.WriteString(sectionHeaderStyle.Render("Available Operations:"))
	b.WriteString("\n")

	// Action buttons
	btnShell := m.renderButton(ButtonShell, "[S] Shell", theme.ColorGreen)
	btnSFTP := m.renderButton(ButtonSFTP, "[F] SFTP", theme.ColorBlue)
	btnDisconnect := m.renderButton(ButtonDisconnect, "[D] Disconnect", theme.ColorRed)
	btnBack := m.renderButton(ButtonBack, "[B] Hosts", theme.ColorMuted)

	var buttonsBlock string
	if m.Width >= 90 {
		buttonsBlock = lipgloss.JoinHorizontal(lipgloss.Top, btnShell, btnSFTP, btnDisconnect, btnBack)
	} else if m.Width >= 50 {
		row1 := lipgloss.JoinHorizontal(lipgloss.Top, btnShell, btnSFTP)
		row2 := lipgloss.JoinHorizontal(lipgloss.Top, btnDisconnect, btnBack)
		buttonsBlock = lipgloss.JoinVertical(lipgloss.Left, row1, row2)
	} else {
		buttonsBlock = lipgloss.JoinVertical(lipgloss.Left, btnShell, btnSFTP, btnDisconnect, btnBack)
	}
	b.WriteString(buttonsBlock)
	b.WriteString("\n\n")

	// Instructions / Hints
	b.WriteString(lipgloss.NewStyle().Foreground(theme.ColorMuted).MaxWidth(m.Width).Render("Use [Tab/Shift+Tab] or [←/→] to select actions, [Enter] or hotkeys [S/F/D/B] to execute."))

	return b.String()
}

func (m Model) renderButton(btn ActionButton, label string, activeColor lipgloss.Color) string {
	if m.ActiveButton == btn {
		return lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(activeColor).
			Padding(0, 1).
			MarginRight(1).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(activeColor).
			Render("▶ " + label)
	}

	return lipgloss.NewStyle().
		Bold(false).
		Foreground(theme.ColorText).
		Background(theme.ColorSurface2).
		Padding(0, 1).
		MarginRight(1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.ColorHighlight).
		Render("  " + label)
}

func (m Model) renderTabBar() string {
	sshLabel := "  1: SSH Session (Active)  "
	sftpLabel := "  2: SFTP Manager  "

	sshTab := theme.ActiveActionButtonStyle.Render(sshLabel)
	sftpTab := theme.ActionButtonStyle.Render(sftpLabel)

	return lipgloss.JoinHorizontal(lipgloss.Center, sshTab, sftpTab)
}
