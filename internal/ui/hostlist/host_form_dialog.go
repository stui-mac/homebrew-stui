package hostlist

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/theme"
)

// HostFormDialog is an interactive modal form for adding or editing an SSH host.
type HostFormDialog struct {
	OriginalAlias string
	IsEdit        bool

	AliasInput    textinput.Model
	HostNameInput textinput.Model
	UserInput     textinput.Model
	PortInput     textinput.Model
	IdentityInput textinput.Model
	// RestoreInput holds the optional StuiRestore command run after an
	// automatic reconnect (e.g. re-attach tmux). Must be non-interactive.
	RestoreInput textinput.Model

	AvailableKeys   []sshkey.SSHKey
	keyPickerOpen   bool
	keyPickerCursor int

	focusedField int
	width        int
	height       int

	// validationErr is set when the last submitted form failed validation.
	// The hostlist model consumes it to open an ErrorDialog and then clears it.
	validationErr error
}

// ValidateHostAlias checks that an alias is usable as a single ssh_config
// Host pattern. Aliases may not contain whitespace: ssh_config splits the
// Host line on spaces, so "server loadbalancer" is parsed as two separate
// patterns (i.e. two host entries), not one alias with a space in it.
func ValidateHostAlias(alias string) error {
	trimmed := strings.TrimSpace(alias)
	if trimmed == "" {
		return fmt.Errorf("Host alias cannot be empty")
	}
	if i := strings.IndexFunc(trimmed, unicode.IsSpace); i != -1 {
		return fmt.Errorf(
			"Host alias cannot contain spaces (%q)",
			trimmed,
		)
	}
	return nil
}

// NewHostFormDialog creates and initializes a HostFormDialog.
func NewHostFormDialog(entry *sshconfig.HostEntry, keys ...[]sshkey.SSHKey) HostFormDialog {
	alias := textinput.New()
	alias.Placeholder = "e.g. prod-web"
	alias.Focus()

	hostname := textinput.New()
	hostname.Placeholder = "e.g. 192.168.1.100 or server.example.com"

	user := textinput.New()
	user.Placeholder = "e.g. root or ubuntu"

	port := textinput.New()
	port.Placeholder = "22"
	port.CharLimit = 5
	port.Width = 5

	idFile := textinput.New()
	idFile.Placeholder = "e.g. ~/.ssh/id_ed25519"

	restore := textinput.New()
	restore.Placeholder = "optional, e.g. tmux new -A -s main (non-interactive)"

	isEdit := false
	origAlias := ""

	if entry != nil {
		isEdit = true
		origAlias = entry.Alias
		alias.SetValue(entry.Alias)
		hostname.SetValue(entry.HostName)
		user.SetValue(entry.User)
		if entry.Port > 0 {
			port.SetValue(strconv.Itoa(entry.Port))
		}
		if len(entry.IdentityFiles) > 0 {
			idFile.SetValue(strings.Join(entry.IdentityFiles, ", "))
		}
		if entry.RestoreCommand != "" {
			restore.SetValue(entry.RestoreCommand)
		}
	}

	var availKeys []sshkey.SSHKey
	if len(keys) > 0 {
		availKeys = keys[0]
	}

	return HostFormDialog{
		OriginalAlias:   origAlias,
		IsEdit:          isEdit,
		AliasInput:      alias,
		HostNameInput:   hostname,
		UserInput:       user,
		PortInput:       port,
		IdentityInput:   idFile,
		RestoreInput:    restore,
		AvailableKeys:   availKeys,
		keyPickerOpen:   false,
		keyPickerCursor: 0,
		focusedField:    0,
		width:           64,
		height:          16,
	}
}

func (d *HostFormDialog) nextField() {
	d.focusedField = (d.focusedField + 1) % 6
	d.updateFocus()
}

func (d *HostFormDialog) prevField() {
	d.focusedField = (d.focusedField + 5) % 6
	d.updateFocus()
}

func (d *HostFormDialog) updateFocus() {
	d.AliasInput.Blur()
	d.HostNameInput.Blur()
	d.UserInput.Blur()
	d.PortInput.Blur()
	d.IdentityInput.Blur()
	d.RestoreInput.Blur()

	switch d.focusedField {
	case 0:
		d.AliasInput.Focus()
	case 1:
		d.HostNameInput.Focus()
	case 2:
		d.UserInput.Focus()
	case 3:
		d.PortInput.Focus()
	case 4:
		d.IdentityInput.Focus()
	case 5:
		d.RestoreInput.Focus()
	}
}

// Update handles key navigation within the HostFormDialog.
func (d *HostFormDialog) Update(msg tea.Msg) (bool, *sshconfig.HostEntry, tea.Cmd) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		// When key picker is active on field 4
		if d.keyPickerOpen {
			totalOptions := len(d.AvailableKeys) + 1
			switch keyMsg.String() {
			case "esc":
				d.keyPickerOpen = false
				return false, nil, nil

			case "up", "k":
				if d.keyPickerCursor > 0 {
					d.keyPickerCursor--
				}
				return false, nil, nil

			case "down", "j":
				if d.keyPickerCursor < totalOptions-1 {
					d.keyPickerCursor++
				}
				return false, nil, nil

			case "enter":
				if d.keyPickerCursor == 0 {
					d.IdentityInput.SetValue("")
				} else {
					idx := d.keyPickerCursor - 1
					if idx >= 0 && idx < len(d.AvailableKeys) {
						d.IdentityInput.SetValue(sshkey.TildePath(d.AvailableKeys[idx].Path))
					}
				}
				d.keyPickerOpen = false
				return false, nil, nil
			}
			return false, nil, nil
		}

		// Field 4 specific key handling (Identity Picker triggers)
		if d.focusedField == 4 && len(d.AvailableKeys) > 0 {
			switch keyMsg.String() {
			case "p", "ctrl+p":
				d.keyPickerOpen = true
				d.keyPickerCursor = 0
				currentVal := strings.TrimSpace(d.IdentityInput.Value())
				for i, k := range d.AvailableKeys {
					if currentVal == sshkey.TildePath(k.Path) || currentVal == k.Path {
						d.keyPickerCursor = i + 1
						break
					}
				}
				return false, nil, nil

			case "left":
				totalOptions := len(d.AvailableKeys) + 1
				curIdx := 0
				currentVal := strings.TrimSpace(d.IdentityInput.Value())
				for i, k := range d.AvailableKeys {
					if currentVal == sshkey.TildePath(k.Path) || currentVal == k.Path {
						curIdx = i + 1
						break
					}
				}
				newIdx := (curIdx - 1 + totalOptions) % totalOptions
				if newIdx == 0 {
					d.IdentityInput.SetValue("")
				} else {
					d.IdentityInput.SetValue(sshkey.TildePath(d.AvailableKeys[newIdx-1].Path))
				}
				return false, nil, nil

			case "right":
				totalOptions := len(d.AvailableKeys) + 1
				curIdx := 0
				currentVal := strings.TrimSpace(d.IdentityInput.Value())
				for i, k := range d.AvailableKeys {
					if currentVal == sshkey.TildePath(k.Path) || currentVal == k.Path {
						curIdx = i + 1
						break
					}
				}
				newIdx := (curIdx + 1) % totalOptions
				if newIdx == 0 {
					d.IdentityInput.SetValue("")
				} else {
					d.IdentityInput.SetValue(sshkey.TildePath(d.AvailableKeys[newIdx-1].Path))
				}
				return false, nil, nil
			}
		}

		switch keyMsg.String() {
		case "esc":
			return true, nil, nil // Cancelled

		case "tab", "down":
			d.nextField()
			return false, nil, nil

		case "shift+tab", "up":
			d.prevField()
			return false, nil, nil

		case "enter":
			alias := strings.TrimSpace(d.AliasInput.Value())
			if alias == "" {
				return false, nil, nil
			}

			// Reject aliases that would be split into multiple Host patterns
			// by ssh_config (e.g. "server loadbalancer" counts as two hosts).
			if err := ValidateHostAlias(alias); err != nil {
				d.validationErr = err
				return false, nil, nil
			}

			p := 22
			if pStr := strings.TrimSpace(d.PortInput.Value()); pStr != "" {
				if parsed, err := strconv.Atoi(pStr); err == nil && parsed > 0 && parsed < 65536 {
					p = parsed
				}
			}

			var idFiles []string
			if idStr := strings.TrimSpace(d.IdentityInput.Value()); idStr != "" {
				parts := strings.Split(idStr, ",")
				for _, part := range parts {
					if t := strings.TrimSpace(part); t != "" {
						idFiles = append(idFiles, t)
					}
				}
			}

			hn := strings.TrimSpace(d.HostNameInput.Value())
			if hn == "" {
				hn = alias
			}

			entry := &sshconfig.HostEntry{
				Alias:          alias,
				HostName:       hn,
				User:           strings.TrimSpace(d.UserInput.Value()),
				Port:           p,
				IdentityFiles:  idFiles,
				RestoreCommand: strings.TrimSpace(d.RestoreInput.Value()),
			}
			return true, entry, nil
		}
	}

	var cmd tea.Cmd
	switch d.focusedField {
	case 0:
		d.AliasInput, cmd = d.AliasInput.Update(msg)
	case 1:
		d.HostNameInput, cmd = d.HostNameInput.Update(msg)
	case 2:
		d.UserInput, cmd = d.UserInput.Update(msg)
	case 3:
		d.PortInput, cmd = d.PortInput.Update(msg)
	case 4:
		d.IdentityInput, cmd = d.IdentityInput.Update(msg)
	case 5:
		d.RestoreInput, cmd = d.RestoreInput.Update(msg)
	}

	return false, nil, cmd
}

// View renders the HostFormDialog.
func (d HostFormDialog) View() string {
	if d.keyPickerOpen {
		var pickerLines []string
		pickerLines = append(pickerLines, dialogTitleStyle.Render("Pick Identity File / SSH Key"))
		pickerLines = append(pickerLines, "Select an identity key for this host:")
		pickerLines = append(pickerLines, "")

		nonePrefix := "   "
		noneStyle := lipgloss.NewStyle().Foreground(theme.ColorSubtext)
		if d.keyPickerCursor == 0 {
			nonePrefix = " > "
			noneStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorPrimary)
		}
		pickerLines = append(pickerLines, noneStyle.Render(nonePrefix+"[None / No Identity File]"))

		for i, k := range d.AvailableKeys {
			prefix := "   "
			itemStyle := lipgloss.NewStyle().Foreground(theme.ColorText)
			if d.keyPickerCursor == i+1 {
				prefix = " > "
				itemStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorSecondary)
			}
			pathStr := sshkey.TildePath(k.Path)
			typeBadge := keyBadgeStyle.Render("[" + k.ShortType + "]")
			commentStr := ""
			if k.Comment != "" {
				commentStr = lipgloss.NewStyle().Foreground(theme.ColorSubtext).Render(" (" + k.Comment + ")")
			}
			row := fmt.Sprintf("%s%-26s %s%s", prefix, pathStr, typeBadge, commentStr)
			pickerLines = append(pickerLines, itemStyle.Render(row))
		}

		pickerLines = append(pickerLines, dialogHelpStyle.Render("↑/↓ / j/k: Navigate • Enter: Select Key • Esc: Cancel"))
		return dialogBoxStyle.Render(strings.Join(pickerLines, "\n"))
	}

	title := "Add New SSH Host"
	if d.IsEdit {
		title = fmt.Sprintf("Edit SSH Host: %s", d.OriginalAlias)
	}

	labels := []string{"Host Alias:", "HostName / IP:", "User:", "Port:", "Identity File:", "Restore Cmd:"}
	inputs := []string{
		d.AliasInput.View(),
		d.HostNameInput.View(),
		d.UserInput.View(),
		d.PortInput.View(),
		d.IdentityInput.View(),
		d.RestoreInput.View(),
	}

	var lines []string
	lines = append(lines, dialogTitleStyle.Render(title))

	for i := 0; i < 6; i++ {
		lblStyle := fieldLabelStyle
		if d.focusedField == i {
			lblStyle = fieldActiveLabelStyle
		}
		row := lipgloss.JoinHorizontal(lipgloss.Center, lblStyle.Render(labels[i]), inputs[i])
		if i == 4 && len(d.AvailableKeys) > 0 {
			hint := lipgloss.NewStyle().Foreground(theme.ColorMuted).Render(fmt.Sprintf(" [p: List (%d) | ←/→: Cycle]", len(d.AvailableKeys)))
			row = lipgloss.JoinHorizontal(lipgloss.Center, row, hint)
		}
		lines = append(lines, row)
	}

	lines = append(lines, dialogHelpStyle.Render("Tab/↑/↓: Navigate • p/←/→: Pick Key • Enter: Save Host • Esc: Cancel"))

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}
