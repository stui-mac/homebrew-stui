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
	// ButtonTmux is only reachable and rendered when the remote host
	// provides tmux (see Model.TmuxSupported); navigation skips it otherwise.
	ButtonTmux
	// ButtonForwards opens the Port Forwards tab of the connected host.
	ButtonForwards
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
	// TmuxSupported reports whether the remote host provides tmux; it gates
	// the [T] Tmux button and hotkey. Updated by the app once the post-connect
	// probe finishes.
	TmuxSupported bool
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

// SetTmuxSupported toggles availability of the tmux action (button, hotkey
// and tab-bar entry are all gated on it).
func (m *Model) SetTmuxSupported(supported bool) {
	m.TmuxSupported = supported
	if !supported && m.ActiveButton == ButtonTmux {
		m.ActiveButton = ButtonShell
	}
}

// stepButton moves the active button by delta positions, skipping actions
// that are not currently available (tmux on hosts without tmux).
func (m Model) stepButton(delta int) ActionButton {
	n := int(ButtonCount)
	b := int(m.ActiveButton)
	for i := 0; i < n; i++ {
		b = (b + delta + n) % n
		if ActionButton(b) == ButtonTmux && !m.TmuxSupported {
			continue
		}
		return ActionButton(b)
	}
	return m.ActiveButton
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
			m.ActiveButton = m.stepButton(1)
			return m, nil

		case "shift+tab", "left", "h", "k", "up":
			m.ActiveButton = m.stepButton(-1)
			return m, nil

		case "enter", " ":
			return m, m.triggerCurrentButton()

		case "s", "S":
			m.ActiveButton = ButtonShell
			return m, m.triggerButton(ButtonShell)

		case "t", "T":
			if !m.TmuxSupported {
				return m, nil
			}
			m.ActiveButton = ButtonTmux
			return m, m.triggerButton(ButtonTmux)

		case "f", "F":
			m.ActiveButton = ButtonSFTP
			return m, m.triggerButton(ButtonSFTP)

		case "p", "P":
			m.ActiveButton = ButtonForwards
			return m, m.triggerButton(ButtonForwards)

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

	case ButtonTmux:
		if !m.TmuxSupported {
			return nil
		}
		return func() tea.Msg {
			return OpenTmuxMsg{
				Host:       m.Host.Alias,
				SocketPath: sockPath,
				Session:    m.Session,
			}
		}

	case ButtonForwards:
		return func() tea.Msg {
			return OpenForwardsMsg{
				Host: m.Host.Alias,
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

// ActionAtPoint maps a click position to the action button under the pointer.
// The x and y coordinates are measured in terminal cells from the top-left of
// this pane's View() output (the application header row excluded). The bool
// reports whether the click landed on a button; clicks on the summary card,
// hints, or empty space report false.
func (m Model) ActionAtPoint(x, y int) (ActionButton, bool) {
	defs := m.actionButtonDefs()
	if len(defs) == 0 {
		return 0, false
	}

	// Anchor on the rendered view instead of recomputing the card/header
	// margins: the first button's label sits on the middle line of the first
	// button row, so the block starts exactly one line above it.
	labelLine := -1
	for i, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, defs[0].label) {
			labelLine = i
			break
		}
	}
	if labelLine < 0 {
		return 0, false
	}
	rel := y - (labelLine - 1)
	if rel < 0 {
		return 0, false
	}

	// Row packing mirrors View(): one wide row, pairs, or a single column.
	perRow := 1
	switch {
	case m.Width >= 90:
		perRow = len(defs)
	case m.Width >= 50:
		perRow = 2
	}
	row := rel / buttonHeight
	if row < 0 || row*perRow >= len(defs) {
		return 0, false
	}

	offset := 0
	end := min(row*perRow+perRow, len(defs))
	for _, d := range defs[row*perRow : end] {
		// lipgloss.Width already includes the button's one-cell right
		// margin; the margin cell is dead space, only the box itself hits.
		w := lipgloss.Width(m.renderButton(d.btn, d.label, d.color))
		if x >= offset && x < offset+w-1 {
			return d.btn, true
		}
		offset += w
	}
	return 0, false
}

// ClickActionAt triggers the action button under a click position. Like the
// keyboard hotkeys it also moves the active-button highlight, and returns the
// command that runs the action (with ok == false when the click missed).
func (m *Model) ClickActionAt(x, y int) (tea.Cmd, bool) {
	btn, ok := m.ActionAtPoint(x, y)
	if !ok {
		return nil, false
	}
	m.ActiveButton = btn
	return m.triggerButton(btn), true
}

// summaryCard renders the host summary card at the top of the dashboard.
func (m Model) summaryCard() string {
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

	// Stretch the card to the full terminal width, like the Port Forwards
	// box: lipgloss's Width sizes the box minus its two border columns (the
	// padding lives inside the width), so Width-2 makes the finished block
	// exactly m.Width wide. A MaxWidth equal to that would truncate the
	// finished block (border included) and chop off the right border, so
	// long content lines are truncated up front instead: the width budget
	// less the 2-column horizontal padding on each side.
	cardWidth := m.Width - 2
	if cardWidth < 20 {
		cardWidth = 20
	}
	contentWidth := cardWidth - 4
	if contentWidth < 1 {
		contentWidth = 1
	}
	lines := strings.Split(cardContent.String(), "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, contentWidth, "…")
	}
	return cardStyle.Width(cardWidth).Render(strings.Join(lines, "\n"))
}

// actionButtonDef describes one rendered action button.
type actionButtonDef struct {
	btn   ActionButton
	label string
	color lipgloss.Color
}

// actionButtonDefs returns the action buttons in render order. The tmux entry
// is omitted when the host provides no tmux.
func (m Model) actionButtonDefs() []actionButtonDef {
	defs := []actionButtonDef{
		{ButtonShell, "[S] Shell", theme.ColorGreen},
		{ButtonSFTP, "[F] SFTP", theme.ColorBlue},
	}
	if m.TmuxSupported {
		defs = append(defs, actionButtonDef{ButtonTmux, "[T] Tmux", theme.ColorYellow})
	}
	return append(defs,
		actionButtonDef{ButtonForwards, "[P] Forwards", theme.ColorOrange},
		actionButtonDef{ButtonDisconnect, "[D] Disconnect", theme.ColorRed},
		actionButtonDef{ButtonBack, "[B] Hosts", theme.ColorMuted},
	)
}

// buttonHeight is the rendered height of an action button: one line of
// content plus the rounded top and bottom borders.
const buttonHeight = 3

// View renders the session hub dashboard.
func (m Model) View() string {
	var b strings.Builder

	b.WriteString(m.summaryCard())
	b.WriteString("\n\n")

	// Actions section
	b.WriteString(sectionHeaderStyle.Render("Available Operations:"))
	b.WriteString("\n")

	// Action buttons
	defs := m.actionButtonDefs()
	buttons := make([]string, len(defs))
	for i, d := range defs {
		buttons[i] = m.renderButton(d.btn, d.label, d.color)
	}

	var buttonsBlock string
	if m.Width >= 90 {
		buttonsBlock = lipgloss.JoinHorizontal(lipgloss.Top, buttons...)
	} else if m.Width >= 50 {
		var rows []string
		for i := 0; i < len(buttons); i += 2 {
			end := i + 2
			if end > len(buttons) {
				end = len(buttons)
			}
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, buttons[i:end]...))
		}
		buttonsBlock = lipgloss.JoinVertical(lipgloss.Left, rows...)
	} else {
		buttonsBlock = lipgloss.JoinVertical(lipgloss.Left, buttons...)
	}
	b.WriteString(buttonsBlock)
	b.WriteString("\n\n")

	// Instructions / Hints
	hotkeys := "[S/F/P/D/B]"
	if m.TmuxSupported {
		hotkeys = "[S/F/T/P/D/B]"
	}
	b.WriteString(lipgloss.NewStyle().Foreground(theme.ColorMuted).MaxWidth(m.Width).Render("Use [Tab/Shift+Tab] or [←/→] to select actions, [Enter] or hotkeys " + hotkeys + " to execute, or click a button."))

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
