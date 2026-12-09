package connecting

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
	"stui/internal/ui/shellrunner"
	"stui/internal/ui/theme"
)

var (
	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(theme.ColorSecondary).
			MarginBottom(1)

	subHeaderStyle = lipgloss.NewStyle().
			Foreground(theme.ColorSubtext).
			MarginBottom(1)

	terminalBoxStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(theme.ColorHighlight).
				Background(theme.ColorSurface).
				Padding(0, 1)

	cancelHintStyle = lipgloss.NewStyle().
			Foreground(theme.ColorMuted).
			MarginTop(1)
)

// Model represents the connecting view state machine. The master connection
// runs attached to a PTY whose terminal is rendered here, so any interactive
// OpenSSH prompt (password, security key touch, host key fingerprint) can be
// answered directly in the TUI instead of via special-purpose dialogs.
type Model struct {
	Host    sshconfig.HostEntry
	Spinner spinner.Model
	Term    *shellrunner.EmbeddedTerminal
	Width   int
	Height  int
}

// New creates a new connecting Model for the target host.
func New(host sshconfig.HostEntry, width, height int) Model {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(theme.ColorOrange).Bold(true)

	return Model{
		Host:    host,
		Spinner: sp,
		Width:   width,
		Height:  height,
	}
}

// Init initializes the spinner component.
func (m Model) Init() tea.Cmd {
	return m.Spinner.Tick
}

// terminalArea computes the terminal viewport dimensions inside the framed box.
func terminalArea(width, height int) (cols, rows int) {
	cols = width - 4 // rounded border (2) + horizontal padding (2)
	if cols < 20 {
		cols = 20
	}
	rows = height - 8 // header + subheader + hint lines + border (2)
	if rows < 3 {
		rows = 3
	}
	return cols, rows
}

// SetSize updates layout dimensions and resizes the attached terminal.
func (m *Model) SetSize(width, height int) {
	m.Width = width
	m.Height = height
	if m.Term != nil {
		cols, rows := terminalArea(width, height)
		m.Term.Resize(cols, rows)
	}
}

// SetTerminal attaches the PTY-backed terminal of an in-flight master
// connection and sizes it to the current layout.
func (m *Model) SetTerminal(term *shellrunner.EmbeddedTerminal) {
	m.Term = term
	if term != nil {
		cols, rows := terminalArea(m.Width, m.Height)
		term.Resize(cols, rows)
	}
}

// Update handles incoming messages for connecting view.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case TerminalReadyMsg:
		if msg.Host == m.Host.Alias {
			m.SetTerminal(msg.Term)
		}
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.Spinner, cmd = m.Spinner.Update(msg)
		return m, cmd

	case tea.KeyMsg:
		// Once the terminal is attached, all keys belong to OpenSSH:
		// passwords, YubiKey prompts and fingerprint questions are answered
		// straight on the PTY. Ctrl+C reaches ssh and aborts the attempt.
		if m.Term != nil && !m.Term.Exited() {
			if b := shellrunner.KeyToBytes(msg); len(b) > 0 {
				m.Term.WriteInput(b)
			}
			return m, nil
		}

		switch msg.String() {
		case "esc", "q", "ctrl+c":
			// Fallback only while no terminal is attached yet (terminal
			// startup failed or is still pending): abort the attempt.
			return m, func() tea.Msg {
				return CancelConnectMsg{Host: m.Host.Alias}
			}
		}
	}

	return m, nil
}

// View renders the connecting screen with the embedded terminal.
func (m Model) View() string {
	var b strings.Builder

	// Title + Spinner
	targetInfo := m.Host.Alias
	if m.Host.HostName != "" && m.Host.HostName != m.Host.Alias {
		targetInfo = fmt.Sprintf("%s (%s)", m.Host.Alias, m.Host.HostName)
	}
	if m.Host.User != "" {
		targetInfo = fmt.Sprintf("%s@%s", m.Host.User, targetInfo)
	}
	if m.Host.Port > 0 && m.Host.Port != 22 {
		targetInfo = fmt.Sprintf("%s:%d", targetInfo, m.Host.Port)
	}

	titleLine := fmt.Sprintf("%s Connecting to %s...", m.Spinner.View(), targetInfo)
	b.WriteString(headerStyle.Render(titleLine))
	b.WriteString("\n")

	b.WriteString(subHeaderStyle.Render("Establishing master OpenSSH connection. Answer any prompts (password, security key, fingerprint) below:"))
	b.WriteString("\n")

	if m.Term != nil {
		cols, rows := terminalArea(m.Width, m.Height)
		_ = cols // terminal keeps its own size; box just frames the rendered screen
		_ = rows
		b.WriteString(terminalBoxStyle.Render(m.Term.View()))
	} else {
		b.WriteString(terminalBoxStyle.Render("Starting OpenSSH master connection..."))
	}
	b.WriteString("\n")

	hint := "[Ctrl+C] interrupt connection attempt"
	if m.Term == nil {
		hint += "  •  [Esc] cancel"
	}
	b.WriteString(cancelHintStyle.Render(hint))

	return b.String()
}
