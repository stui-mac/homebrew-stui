package hostlist

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
)

var (
	badgeDisconnectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("240"))

	badgeConnectingStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("220")).
				Bold(true)

	badgeConnectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("42")).
				Bold(true)

	badgeLostStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("196")).
			Bold(true)

	// badgeReconnectingStyle: amber, near the Lost styling but distinct.
	badgeReconnectingStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("214")).
				Bold(true)

	// Known-hosts awareness badges: green known, yellow new, red changed.
	badgeHostKeyKnownStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("42"))

	badgeHostKeyNewStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("220"))

	badgeHostKeyChangedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("196")).
					Bold(true)

	selectedItemStyle = lipgloss.NewStyle().
				Border(lipgloss.NormalBorder(), false, false, false, true).
				BorderForeground(lipgloss.Color("63")).
				PaddingLeft(1)

	normalItemStyle = lipgloss.NewStyle().
			PaddingLeft(2)

	hostAliasSelectedStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("229"))

	hostAliasNormalStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("252"))

	targetStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("244"))

	metaStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241")).
			Italic(true)
)

// RenderBadge formats a ConnectionState badge with styled Lip Gloss colors.
func RenderBadge(state sshconfig.ConnectionState) string {
	badgeText := state.Badge()
	switch state {
	case sshconfig.StateDisconnected:
		return badgeDisconnectedStyle.Render(badgeText)
	case sshconfig.StateConnecting:
		return badgeConnectingStyle.Render(badgeText)
	case sshconfig.StateConnected:
		return badgeConnectedStyle.Render(badgeText)
	case sshconfig.StateLost:
		return badgeLostStyle.Render(badgeText)
	case sshconfig.StateReconnecting:
		return badgeReconnectingStyle.Render(badgeText)
	default:
		return badgeDisconnectedStyle.Render(badgeText)
	}
}

// RenderHostKeyBadge formats the known-hosts status badge ("✓ known" /
// "? new" / "⚠ changed"); an empty status renders nothing.
func RenderHostKeyBadge(status string) string {
	switch status {
	case "known":
		return badgeHostKeyKnownStyle.Render("✓ known")
	case "new":
		return badgeHostKeyNewStyle.Render("? new")
	case "changed":
		return badgeHostKeyChangedStyle.Render("⚠ changed")
	default:
		return ""
	}
}

// HostItem wraps an sshconfig.HostEntry for use in bubbles/list.
type HostItem struct {
	Host sshconfig.HostEntry
	// ReconnectAttempt and ReconnectMax carry the reconnect supervisor
	// progress ("⟳ reconnecting (2/10)") while the host is in
	// StateReconnecting. Both are zero otherwise.
	ReconnectAttempt int
	ReconnectMax     int
	// HostKeyStatus is the known-hosts badge: "known" (✓ green), "new"
	// (? yellow) or "changed" (⚠ red). Empty when not probed yet.
	HostKeyStatus string
}

// FilterValue enables fuzzy filtering across alias, hostname, user, port, and jump host.
func (i HostItem) FilterValue() string {
	return fmt.Sprintf("%s %s %s %d %s",
		i.Host.Alias,
		i.Host.HostName,
		i.Host.User,
		i.Host.Port,
		i.Host.ProxyJump,
	)
}

// Title returns the host alias.
func (i HostItem) Title() string {
	return i.Host.Alias
}

// Description returns target connection information.
func (i HostItem) Description() string {
	desc := i.Host.Target()
	if i.Host.ProxyJump != "" {
		desc += fmt.Sprintf(" (via %s)", i.Host.ProxyJump)
	}
	return desc
}

// HostDelegate renders each host item with status badges and details.
type HostDelegate struct{}

// Height returns item line height.
func (d HostDelegate) Height() int {
	return 2
}

// Spacing returns empty line spacing between items.
func (d HostDelegate) Spacing() int {
	return 0
}

// Update handles item-specific events if any.
func (d HostDelegate) Update(msg tea.Msg, m *list.Model) tea.Cmd {
	return nil
}

// Render writes the formatted host item to the terminal view.
func (d HostDelegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	item, ok := listItem.(HostItem)
	if !ok {
		return
	}

	isSelected := index == m.Index()

	// 1. Alias & Badge line
	var aliasText string
	if isSelected {
		aliasText = hostAliasSelectedStyle.Render(item.Host.Alias)
	} else {
		aliasText = hostAliasNormalStyle.Render(item.Host.Alias)
	}

	badge := RenderBadge(item.Host.ConnectionState)
	if item.Host.ConnectionState == sshconfig.StateReconnecting && item.ReconnectAttempt > 0 {
		badge += " " + badgeReconnectingStyle.Render(fmt.Sprintf("(%d/%d)", item.ReconnectAttempt, item.ReconnectMax))
	}
	if kh := RenderHostKeyBadge(item.HostKeyStatus); kh != "" {
		badge += "  " + kh
	}
	titleLine := fmt.Sprintf("%-28s %s", aliasText, badge)

	// 2. Details line
	details := targetStyle.Render(item.Host.Target())
	var metaParts []string
	if item.Host.ProxyJump != "" {
		metaParts = append(metaParts, fmt.Sprintf("jump: %s", item.Host.ProxyJump))
	}
	if len(item.Host.IdentityFiles) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("keys: %d", len(item.Host.IdentityFiles)))
	}
	if len(item.Host.Forwards) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("fwds: %d", len(item.Host.Forwards)))
	}
	if len(metaParts) > 0 {
		details += "  " + metaStyle.Render(strings.Join(metaParts, " • "))
	}

	content := fmt.Sprintf("%s\n%s", titleLine, details)

	if isSelected {
		fmt.Fprint(w, selectedItemStyle.Render(content))
	} else {
		fmt.Fprint(w, normalItemStyle.Render(content))
	}
}
