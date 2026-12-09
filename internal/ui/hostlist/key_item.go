package hostlist

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

var (
	badgeAgentStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(theme.ColorGreen).
			Padding(0, 1)

	badgeFIDOStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#11111B")).
			Background(theme.ColorYellow).
			Padding(0, 1)

	badgeKeyTypeStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#CDD6F4")).
				Background(theme.ColorSurface2).
				Padding(0, 1)

	keyNameSelectedStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("229"))

	keyNameNormalStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("252"))

	keyFingerprintStyle = lipgloss.NewStyle().
				Foreground(theme.ColorBlue)

	keyCommentStyle = lipgloss.NewStyle().
			Foreground(theme.ColorSubtext).
			Italic(true)
)

// KeyItem wraps an sshkey.SSHKey for use in bubbles/list.
type KeyItem struct {
	Key sshkey.SSHKey
}

// FilterValue enables fuzzy filtering across key path, comment, algorithm, and fingerprint.
func (i KeyItem) FilterValue() string {
	return fmt.Sprintf("%s %s %s %s",
		i.Key.Path,
		i.Key.ShortType,
		i.Key.Comment,
		i.Key.Fingerprint,
	)
}

// Title returns the key filename or path.
func (i KeyItem) Title() string {
	return i.Key.Path
}

// Description returns key fingerprint and comment details.
func (i KeyItem) Description() string {
	desc := i.Key.Fingerprint
	if i.Key.Comment != "" {
		desc += " (" + i.Key.Comment + ")"
	}
	return desc
}

// KeyDelegate renders each SSH key item in the list.
type KeyDelegate struct{}

func (d KeyDelegate) Height() int {
	return 2
}

func (d KeyDelegate) Spacing() int {
	return 0
}

func (d KeyDelegate) Update(msg tea.Msg, m *list.Model) tea.Cmd {
	return nil
}

func (d KeyDelegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	item, ok := listItem.(KeyItem)
	if !ok {
		return
	}

	isSelected := index == m.Index()

	// 1. Path & Badges line
	var nameText string
	if isSelected {
		nameText = keyNameSelectedStyle.Render(item.Key.Path)
	} else {
		nameText = keyNameNormalStyle.Render(item.Key.Path)
	}

	var badges []string
	badges = append(badges, badgeKeyTypeStyle.Render(item.Key.ShortType))
	if item.Key.IsFIDO {
		badges = append(badges, badgeFIDOStyle.Render("FIDO2/SK"))
	}
	if item.Key.InAgent {
		badges = append(badges, badgeAgentStyle.Render("AGENT"))
	}

	titleLine := fmt.Sprintf("%-34s %s", nameText, strings.Join(badges, " "))

	// 2. Fingerprint & Comment line
	fpText := keyFingerprintStyle.Render(item.Key.Fingerprint)
	if item.Key.Comment != "" {
		fpText += "  " + keyCommentStyle.Render("• "+item.Key.Comment)
	}

	content := fmt.Sprintf("%s\n%s", titleLine, fpText)

	if isSelected {
		fmt.Fprint(w, selectedItemStyle.Render(content))
	} else {
		fmt.Fprint(w, normalItemStyle.Render(content))
	}
}
