package hostlist

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
	"stui/internal/ui/theme"
)

// Host key dialogs: first-connect acceptance, changed-key verification and
// the known_hosts entry manager. All three live in the hostlist component
// (their natural home until they grow beyond a couple of modals).

var (
	dangerTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(lipgloss.Color("196")).
				Padding(0, 1).
				MarginBottom(1)

	dangerBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("196")).
			Background(theme.ColorSurface).
			Padding(1, 2)

	okStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("42"))

	warnStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("214"))

	selectedEntryStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("229"))

	entryStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("252"))
)

// HostKeyAcceptDialog is the first-connect fingerprint dialog. It shows the
// probed server keys and requires an explicit accept; fingerprint-compare
// mode (f) lets the user verify against an out-of-band value first.
type HostKeyAcceptDialog struct {
	Host sshconfig.HostEntry
	Keys []knownhosts.ProbedKey
	sel  int

	input      textinput.Model
	compare    bool
	matchState int // 0 = none, 1 = match, 2 = mismatch

	done      bool
	accepted  bool
	cancelled bool
}

// NewHostKeyAcceptDialog creates the first-connect acceptance dialog.
func NewHostKeyAcceptDialog(host sshconfig.HostEntry, keys []knownhosts.ProbedKey) HostKeyAcceptDialog {
	ti := textinput.New()
	ti.Prompt = "expected fingerprint: "
	ti.CharLimit = 128
	ti.Width = 48
	return HostKeyAcceptDialog{Host: host, Keys: keys, input: ti}
}

// Update routes keys; returns true when the dialog is finished.
func (d *HostKeyAcceptDialog) Update(msg tea.Msg) bool {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false
	}

	if d.compare {
		switch keyMsg.String() {
		case "esc":
			d.compare = false
			d.matchState = 0
			d.input.Blur()
			return false
		case "enter":
			expected := strings.TrimSpace(d.input.Value())
			if expected != "" && d.sel < len(d.Keys) &&
				strings.EqualFold(expected, d.Keys[d.sel].Fingerprint) {
				d.matchState = 1
			} else {
				d.matchState = 2
			}
			return false
		}
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		_ = cmd
		return false
	}

	switch keyMsg.String() {
	case "a", "y", "enter":
		if len(d.Keys) == 0 {
			return false
		}
		d.done, d.accepted = true, true
	case "esc", "q", "n":
		d.done, d.cancelled = true, false
	case "f", "v":
		d.compare = true
		d.matchState = 0
		d.input.SetValue("")
		d.input.Focus()
	case "tab", "down":
		if d.sel < len(d.Keys)-1 {
			d.sel++
		}
	case "shift+tab", "up":
		if d.sel > 0 {
			d.sel--
		}
	}
	return d.done
}

// View renders the acceptance dialog.
func (d HostKeyAcceptDialog) View() string {
	hostLabel := d.Host.Alias
	if d.Host.KnownHostName() != "" && d.Host.KnownHostName() != d.Host.Alias {
		hostLabel = fmt.Sprintf("%s (%s)", d.Host.Alias, d.Host.KnownHostName())
	}
	port := d.Host.Port
	if port == 0 {
		port = 22
	}

	var lines []string
	lines = append(lines, dialogTitleStyle.Render("New host key"))
	lines = append(lines, fmt.Sprintf("New host: %s (%s:%d)", hostLabel, d.Host.KnownHostName(), port))
	lines = append(lines, "")
	for i, k := range d.Keys {
		marker := "  "
		style := entryStyle
		if i == d.sel {
			marker = "> "
			style = selectedEntryStyle
		}
		lines = append(lines, style.Render(fmt.Sprintf("%s%-24s %s", marker, k.KeyType, k.Fingerprint)))
	}
	lines = append(lines, "")

	if d.compare {
		lines = append(lines, "Paste the fingerprint you verified out-of-band, then press Enter:")
		lines = append(lines, d.input.View())
		switch d.matchState {
		case 1:
			lines = append(lines, okStyle.Render("✓ Fingerprint matches — press a to accept"))
		case 2:
			lines = append(lines, warnStyle.Render("✗ Fingerprint does NOT match — do not accept unless you understand why"))
		}
		lines = append(lines, dialogHelpStyle.Render("Enter: compare • Esc: back • Esc Esc: cancel"))
	} else {
		lines = append(lines, warnStyle.Render("The server's key was not in your known_hosts. Verify it if you can!"))
		lines = append(lines, dialogHelpStyle.Render("a: accept and save • f: fingerprint mode • n/p: select key • Esc: cancel"))
	}

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}

// HostKeyChangedDialog is the danger-styled verification dialog shown when
// the stored host key no longer matches the server: possible MITM or key
// rotation. Update requires an explicit "u" plus confirmation.
type HostKeyChangedDialog struct {
	Host   sshconfig.HostEntry
	Stored []knownhosts.Entry
	Key    knownhosts.ProbedKey

	input      textinput.Model
	compare    bool
	matchState int

	confirm bool

	done   bool
	update bool
}

// NewHostKeyChangedDialog creates the changed-key dialog.
func NewHostKeyChangedDialog(host sshconfig.HostEntry, stored []knownhosts.Entry, key knownhosts.ProbedKey) HostKeyChangedDialog {
	ti := textinput.New()
	ti.Prompt = "server fingerprint: "
	ti.CharLimit = 128
	ti.Width = 48
	return HostKeyChangedDialog{Host: host, Stored: stored, Key: key, input: ti}
}

// Update routes keys; returns true when the dialog is finished.
func (d *HostKeyChangedDialog) Update(msg tea.Msg) bool {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false
	}

	if d.compare {
		switch keyMsg.String() {
		case "esc":
			d.compare = false
			d.matchState = 0
			d.input.Blur()
			return false
		case "enter":
			expected := strings.TrimSpace(d.input.Value())
			if expected != "" && strings.EqualFold(expected, d.Key.Fingerprint) {
				d.matchState = 1
			} else {
				d.matchState = 2
			}
			return false
		}
		d.input.Update(msg)
		return false
	}

	switch keyMsg.String() {
	case "u":
		if !d.confirm {
			d.confirm = true
			return false
		}
		d.done, d.update = true, true
	case "esc", "q":
		d.done = true
	case "v", "f":
		d.compare = true
		d.matchState = 0
		d.input.SetValue(d.Key.Fingerprint)
		d.input.Focus()
	}
	return d.done
}

// View renders the changed-key dialog.
func (d HostKeyChangedDialog) View() string {
	var lines []string
	lines = append(lines, dangerTitleStyle.Render(fmt.Sprintf("⚠ HOST KEY CHANGED — %s", d.Host.Alias)))
	lines = append(lines, "")
	for _, e := range d.Stored {
		lines = append(lines, fmt.Sprintf("Stored:  %-24s %s  (%s line %d)", e.KeyType, e.Fingerprint, shortFile(e.File), e.Line))
	}
	if d.Key.Fingerprint != "" {
		lines = append(lines, fmt.Sprintf("Server:  %-24s %s", d.Key.KeyType, d.Key.Fingerprint))
	}
	lines = append(lines, "")
	lines = append(lines, warnStyle.Render("This may indicate a MITM attack — or a rebuilt/reinstalled server."))
	lines = append(lines, "")

	if d.compare {
		lines = append(lines, "Compare with the fingerprint you verified out-of-band:")
		lines = append(lines, d.input.View())
		switch d.matchState {
		case 1:
			lines = append(lines, okStyle.Render("✓ Matches the server key shown above"))
		case 2:
			lines = append(lines, warnStyle.Render("✗ Does not match"))
		}
		lines = append(lines, dialogHelpStyle.Render("Enter: compare • Esc: back"))
	} else if d.confirm {
		lines = append(lines, warnStyle.Render("Press u again to update the stored key, or Esc to abort."))
		lines = append(lines, dialogHelpStyle.Render("u: confirm update • Esc: abort"))
	} else {
		lines = append(lines, dialogHelpStyle.Render("u u: update stored key • v: verify out-of-band • Esc: abort"))
	}

	content := strings.Join(lines, "\n")
	return dangerBoxStyle.Render(content)
}

// KnownHostsDialog lists all known_hosts entries for one host across all
// files, with actions to delete entries and copy fingerprints.
type KnownHostsDialog struct {
	Host    sshconfig.HostEntry
	Entries []knownhosts.Entry
	Loading bool

	cursor int
	done   bool

	// RemoveReq is set once the user confirms deleting the entry under the
	// cursor; the hostlist model turns it into RemoveKnownHostEntryMsg.
	RemoveReq *knownhosts.Entry
	CopyReq   string

	confirmDelete bool
}

// NewKnownHostsDialog creates the loading placeholder for the entry manager.
func NewKnownHostsDialog(host sshconfig.HostEntry) KnownHostsDialog {
	return KnownHostsDialog{Host: host, Loading: true}
}

// Update routes keys; returns true when the dialog is finished.
func (d *KnownHostsDialog) Update(msg tea.Msg) bool {
	if lk, ok := msg.(KnownHostsLoadedMsg); ok && lk.Host.Alias == d.Host.Alias {
		d.Entries = lk.Entries
		d.Loading = false
		d.cursor = 0
		return false
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false
	}

	if d.confirmDelete {
		switch keyMsg.String() {
		case "y", "enter":
			if d.cursor < len(d.Entries) {
				e := d.Entries[d.cursor]
				d.RemoveReq = &e
			}
			d.done = true
		case "n", "esc", "q":
			d.confirmDelete = false
		}
		return d.done
	}

	switch keyMsg.String() {
	case "esc", "q":
		d.done = true
	case "down", "j":
		if d.cursor < len(d.Entries)-1 {
			d.cursor++
		}
	case "up", "k":
		if d.cursor > 0 {
			d.cursor--
		}
	case "x", "d":
		if len(d.Entries) > 0 {
			d.confirmDelete = true
		}
	case "c", "y":
		if len(d.Entries) > 0 {
			d.CopyReq = d.Entries[d.cursor].Fingerprint
		}
	}
	return d.done
}

// View renders the entry list.
func (d KnownHostsDialog) View() string {
	var lines []string
	lines = append(lines, dialogTitleStyle.Render(fmt.Sprintf("Known hosts — %s", d.Host.Alias)))
	lines = append(lines, "")

	if d.Loading {
		lines = append(lines, "Loading known_hosts entries...")
	} else if len(d.Entries) == 0 {
		lines = append(lines, "No stored entries for this host.")
	} else {
		for i, e := range d.Entries {
			marker, style := "  ", entryStyle
			if i == d.cursor {
				marker, style = "> ", selectedEntryStyle
			}
			flags := ""
			if e.Hashed {
				flags += " [hashed]"
			}
			if e.IsCA {
				flags += " [CA]"
			}
			if e.Revoked {
				flags += " [revoked]"
			}
			if e.Deprecated() {
				flags += " [deprecated]"
			}
			lines = append(lines, style.Render(fmt.Sprintf("%s%-24s %s%s", marker, e.KeyType, e.Fingerprint, flags)))
			lines = append(lines, entryStyle.Render(fmt.Sprintf("     %s:%d", shortFile(e.File), e.Line)))
		}
	}
	lines = append(lines, "")

	if d.confirmDelete {
		name := ""
		if d.cursor < len(d.Entries) {
			name = d.Entries[d.cursor].Fingerprint
		}
		lines = append(lines, warnStyle.Render(fmt.Sprintf("Delete entry %s?", name)))
		lines = append(lines, dialogHelpStyle.Render("y: delete • n/Esc: keep"))
	} else {
		lines = append(lines, dialogHelpStyle.Render("↑/↓: select • x: delete • c: copy fingerprint • Esc: close"))
	}

	content := strings.Join(lines, "\n")
	return dialogBoxStyle.Render(content)
}

// shortFile renders a path relative to the home directory when possible.
func shortFile(p string) string {
	if p == "" {
		return "?"
	}
	if home := homeDir(); home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
