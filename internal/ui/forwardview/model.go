// Package forwardview provides the port forwarding management view: a modal
// screen listing a host's forwarding rules with add/edit/delete, an on-login
// toggle and runtime establish/cancel actions.
package forwardview

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
	"stui/internal/ui/theme"
)

// Mode distinguishes the rule list from the add/edit form.
type Mode int

const (
	modeList Mode = iota
	modeForm
)

// formField identifies the focused field in the rule form.
type formField int

const (
	fieldType formField = iota
	fieldListen
	fieldTarget
	fieldOnLogin
	fieldCount
)

var (
	boxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(theme.ColorPrimary).
			Background(theme.ColorSurface).
			Padding(1, 2)

	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(theme.ColorPrimary).
			Padding(0, 1).
			MarginBottom(1)

	errorStyle = lipgloss.NewStyle().Foreground(theme.ColorRed)
)

// Model is the port forwarding management view for a single host.
type Model struct {
	host      sshconfig.HostEntry
	connected bool

	// active tracks which rules are established on the live master
	// connection, keyed by sshconfig.ForwardRule.Key().
	active map[string]bool

	rules  []sshconfig.ForwardRule
	cursor int
	mode   Mode

	// Rule form state.
	form       [fieldCount]string // type, listen, target, on-login values
	formFocus  formField
	editingIdx int // index into rules being edited, -1 for new

	err    string
	closed bool

	width  int
	height int
}

// New creates the forwarding view with an initial host context. active
// carries the rule keys already established on the live master connection
// (may be nil).
func New(host sshconfig.HostEntry, connected bool, active map[string]bool, width, height int) Model {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	return Model{
		host:       host,
		connected:  connected,
		active:     copyActive(active),
		rules:      copyRules(host.Forwards),
		editingIdx: -1,
		width:      width,
		height:     height,
	}
}

func copyActive(active map[string]bool) map[string]bool {
	a := make(map[string]bool, len(active))
	for k, v := range active {
		a[k] = v
	}
	return a
}

func copyRules(rules []sshconfig.ForwardRule) []sshconfig.ForwardRule {
	if rules == nil {
		return []sshconfig.ForwardRule{}
	}
	out := make([]sshconfig.ForwardRule, len(rules))
	copy(out, rules)
	return out
}

func sameActiveMap(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// SetHost switches the view to a new host context or refreshes the current
// one with updated rules/connection state. A different host always resets to
// the rule list; an unchanged context is a no-op so in-progress form editing
// survives context pushes from the app.
func (m *Model) SetHost(host sshconfig.HostEntry, connected bool, active map[string]bool) {
	sameHost := host.Alias == m.host.Alias
	sameContext := sameHost && connected == m.connected && sameActiveMap(m.active, active) &&
		sameRules(m.rules, host.Forwards)
	if sameContext {
		return
	}

	m.host = host
	m.connected = connected
	m.active = copyActive(active)
	m.rules = copyRules(host.Forwards)
	m.cursor = 0
	m.mode = modeList
	m.err = ""
	m.editingIdx = -1
}

func sameRules(a, b []sshconfig.ForwardRule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// SetSize updates the view geometry.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
}

// IsClosed reports whether the user asked to leave the view (esc/q on the
// rule list). The embedding tab reads this and navigates away; the flag is
// reset by the caller.
func (m Model) IsClosed() bool { return m.closed }

// Update handles messages for the view.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}

	if m.mode == modeForm {
		return m.updateForm(keyMsg)
	}
	return m.updateList(keyMsg)
}

func (m Model) updateList(keyMsg tea.KeyMsg) (Model, tea.Cmd) {
	m.err = ""
	switch keyMsg.String() {
	case "esc", "q":
		// Leaving the tab is decided by the embedding host list, which
		// polls IsClosed after Update returns.
		m.closed = true
		return m, nil

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}

	case "down", "j":
		if m.cursor < len(m.rules)-1 {
			m.cursor++
		}

	case "a", "n":
		m.startForm(-1)

	case "e":
		if len(m.rules) > 0 {
			m.startForm(m.cursor)
		}

	case "x", "d":
		if len(m.rules) > 0 {
			m.rules = append(m.rules[:m.cursor], m.rules[m.cursor+1:]...)
			if m.cursor >= len(m.rules) && m.cursor > 0 {
				m.cursor--
			}
			return m, m.emitSaved()
		}

	case " ":
		// Toggle the on-login flag of the selected rule.
		if len(m.rules) > 0 {
			r := m.rules[m.cursor]
			r.OnLogin = !r.OnLogin
			m.rules[m.cursor] = r
			return m, m.emitSaved()
		}

	case "enter":
		// Establish/cancel the selected rule on the live connection. The
		// dot flips optimistically for instant feedback; the app pushes the
		// authoritative active set back through SetForwardContext, which
		// reverts the dot if the runtime action fails.
		if len(m.rules) > 0 {
			r := m.rules[m.cursor]
			enable := !m.active[r.Key()]
			if m.active == nil {
				m.active = make(map[string]bool)
			}
			if enable {
				m.active[r.Key()] = true
			} else {
				delete(m.active, r.Key())
			}
			host := m.host.Alias
			return m, func() tea.Msg {
				return ToggleMsg{Host: host, Rule: r, Enable: enable}
			}
		}

	case "c":
		// Copy the SOCKS proxy usage snippet of a selected dynamic rule.
		if len(m.rules) > 0 && m.rules[m.cursor].Dynamic {
			r := m.rules[m.cursor]
			return m, func() tea.Msg {
				return CopyProxyMsg{Host: m.host.Alias, Rule: r}
			}
		}
	}
	return m, nil
}

func (m *Model) startForm(idx int) {
	m.editingIdx = idx
	m.formFocus = fieldType
	m.err = ""
	m.form = [fieldCount]string{"local", "", "", "no"}
	if idx >= 0 && idx < len(m.rules) {
		r := m.rules[idx]
		switch {
		case r.Dynamic:
			m.form[fieldType] = "dynamic"
		case r.Remote:
			m.form[fieldType] = "remote"
		}
		listen := strconv.Itoa(r.ListenPort)
		if r.ListenHost != "" {
			listen = r.ListenHost + ":" + listen
		}
		m.form[fieldListen] = listen
		if !r.Dynamic {
			m.form[fieldTarget] = fmt.Sprintf("%s:%d", r.TargetHost, r.TargetPort)
		}
		if r.OnLogin {
			m.form[fieldOnLogin] = "yes"
		} else {
			m.form[fieldOnLogin] = "no"
		}
	}
	m.mode = modeForm
}

// isDynamicForm reports whether the form currently edits a dynamic (SOCKS)
// rule. Dynamic rules hide the target and on-login fields.
func (m Model) isDynamicForm() bool { return m.form[fieldType] == "dynamic" }

// visibleFields lists the form fields shown for the current rule type, in
// tab order. Dynamic rules have no target and cannot be on-login.
func (m Model) visibleFields() []formField {
	if m.isDynamicForm() {
		return []formField{fieldType, fieldListen}
	}
	return []formField{fieldType, fieldListen, fieldTarget, fieldOnLogin}
}

// moveFocus steps the form focus by dir (±1) through the visible fields.
func (m *Model) moveFocus(dir int) {
	fields := m.visibleFields()
	if len(fields) == 0 {
		return
	}
	for i, f := range fields {
		if f == m.formFocus {
			m.formFocus = fields[(i+dir+len(fields))%len(fields)]
			return
		}
	}
	m.formFocus = fields[0]
}

// focusVisible reports whether the focused field is currently shown.
func (m Model) focusVisible() bool {
	for _, f := range m.visibleFields() {
		if f == m.formFocus {
			return true
		}
	}
	return false
}

func (m Model) updateForm(keyMsg tea.KeyMsg) (Model, tea.Cmd) {
	s := keyMsg.String()

	// Type and on-login fields are toggles; the rest receive text.
	switch m.formFocus {
	case fieldType:
		switch s {
		case "left", "right", " ":
			switch m.form[fieldType] {
			case "local":
				m.form[fieldType] = "remote"
			case "remote":
				m.form[fieldType] = "dynamic"
			default:
				m.form[fieldType] = "local"
			}
			// The type change may hide the focused field (dynamic rules have
			// no target / on-login); fall back to the direction field.
			if !m.focusVisible() {
				m.formFocus = fieldType
			}
			return m, nil
		}
	case fieldOnLogin:
		switch s {
		case "left", "right", " ", "y", "n":
			if s == "y" {
				m.form[fieldOnLogin] = "yes"
			} else if s == "n" {
				m.form[fieldOnLogin] = "no"
			} else if m.form[fieldOnLogin] == "yes" {
				m.form[fieldOnLogin] = "no"
			} else {
				m.form[fieldOnLogin] = "yes"
			}
			return m, nil
		}
	}

	switch s {
	case "esc":
		m.mode = modeList
		m.err = ""
		return m, nil

	case "tab", "down":
		m.moveFocus(1)
		return m, nil

	case "shift+tab", "up":
		m.moveFocus(-1)
		return m, nil

	case "enter":
		rule, err := m.buildFormRule()
		if err != nil {
			m.err = err.Error()
			return m, nil
		}
		if m.editingIdx >= 0 && m.editingIdx < len(m.rules) {
			m.rules[m.editingIdx] = rule
			m.cursor = m.editingIdx
		} else {
			m.rules = append(m.rules, rule)
			m.cursor = len(m.rules) - 1
		}
		m.mode = modeList
		m.err = ""
		return m, m.emitSaved()
	}

	// Text editing for listen/target fields.
	if m.formFocus == fieldListen || m.formFocus == fieldTarget {
		runes := []rune(s)
		cur := []rune(m.form[m.formFocus])
		switch {
		case s == "backspace":
			if len(cur) > 0 {
				cur = cur[:len(cur)-1]
			}
		case len(runes) == 1 && (runes[0] >= 32 && runes[0] < 127):
			cur = append(cur, runes[0])
		default:
			return m, nil
		}
		m.form[m.formFocus] = string(cur)
	}
	return m, nil
}

func (m Model) buildFormRule() (sshconfig.ForwardRule, error) {
	var rule sshconfig.ForwardRule
	rule.Dynamic = m.form[fieldType] == "dynamic"
	rule.Remote = m.form[fieldType] == "remote"
	rule.OnLogin = m.form[fieldOnLogin] == "yes" && !rule.Dynamic

	listen := strings.TrimSpace(m.form[fieldListen])
	if listen == "" && rule.Dynamic {
		// Dynamic rules default to the conventional SOCKS port on loopback.
		listen = "1080"
	}
	if listen == "" {
		return rule, fmt.Errorf("listen address/port cannot be empty")
	}
	// Accept "port" or "[host]:port" / "host:port".
	if !strings.Contains(listen, ":") {
		port, err := strconv.Atoi(listen)
		if err != nil {
			return rule, fmt.Errorf("invalid listen port %q", listen)
		}
		rule.ListenPort = port
		if rule.Dynamic && rule.ListenHost == "" {
			rule.ListenHost = "127.0.0.1"
		}
	} else {
		idx := strings.LastIndex(listen, ":")
		host := strings.Trim(listen[:idx], "[]")
		port, err := strconv.Atoi(listen[idx+1:])
		if err != nil || host == "" {
			return rule, fmt.Errorf("invalid listen address %q (want host:port)", listen)
		}
		rule.ListenHost = host
		rule.ListenPort = port
	}

	if !rule.Dynamic {
		target := strings.TrimSpace(m.form[fieldTarget])
		idx := strings.LastIndex(target, ":")
		if idx <= 0 || idx == len(target)-1 {
			return rule, fmt.Errorf("target must be host:port, got %q", target)
		}
		rule.TargetHost = strings.Trim(target[:idx], "[]")
		port, err := strconv.Atoi(target[idx+1:])
		if err != nil {
			return rule, fmt.Errorf("invalid target port in %q", target)
		}
		rule.TargetPort = port
	}

	if err := rule.Validate(); err != nil {
		return rule, err
	}
	return rule, nil
}

func (m Model) emitSaved() tea.Cmd {
	host := m.host
	host.Forwards = m.rules
	return func() tea.Msg { return SavedMsg{Host: host} }
}

// View renders the port forwarding manager.
func (m Model) View() string {
	var lines []string

	lines = append(lines, titleStyle.Render(fmt.Sprintf(" Port Forwarding: %s ", m.host.Alias)))
	lines = append(lines, m.renderConnectionStatus())
	lines = append(lines, "")

	if m.mode == modeForm {
		lines = append(lines, m.renderForm()...)
	} else {
		lines = append(lines, m.renderList()...)
	}

	if m.err != "" {
		lines = append(lines, errorStyle.Render("✗ "+m.err))
	}

	// No inline help line here: the app-level footer renders the key
	// bindings for this view (and its form mode), avoiding a duplicated,
	// second help bar inside the box.

	content := strings.Join(lines, "\n")
	// Stretch the box to the full available width. lipgloss Width covers the
	// content and padding; only the border (1 column per side) sits outside,
	// so subtract it to land on exactly m.width total.
	if m.width > 2 {
		return boxStyle.Width(m.width - 2).MaxWidth(m.width).Render(content)
	}
	return boxStyle.Render(content)
}

// FormOpen reports whether the add/edit rule form is currently shown.
func (m Model) FormOpen() bool { return m.mode == modeForm }

// Column geometry shared by the rule table, the form and the status line so
// every column starts at the same x position regardless of content.
const (
	colActive  = 8  // ● / ○ indicator
	colType    = 6  // [L] / [R]
	colListen  = 28 // listen address:port
	colTarget  = 28 // target host:port
	formLabelW = 12 // form label column
	formValueW = 33 // form value column (fits longest placeholder)
)

// rowCell renders one table cell as a SINGLE foreground+background segment:
// text and its right padding go into one lipgloss Render call. Styling the
// text and the padding as nested segments would emit reset codes that strip
// the box background from everything after them, leaving terminal-black gaps
// in the table instead of the surface color all the way to the edge.
func rowCell(text string, w int, fg lipgloss.TerminalColor, bold bool) string {
	pad := w - lipgloss.Width(text)
	if pad < 0 {
		pad = 0
	}
	st := lipgloss.NewStyle().Background(theme.ColorSurface).Foreground(fg)
	if bold {
		st = st.Bold(true)
	}
	return st.Render(text + strings.Repeat(" ", pad))
}

func tableRow(cells ...string) string {
	return lipgloss.JoinHorizontal(lipgloss.Top, cells...)
}

func (m Model) renderConnectionStatus() string {
	stateFG, state := theme.ColorMuted, "no live connection"
	if m.connected {
		stateFG, state = theme.ColorGreen, "connected"
	}
	return tableRow(
		rowCell("Connection:", formLabelW, theme.ColorSubtext, false),
		rowCell(state, 0, stateFG, false),
	)
}

func (m Model) renderList() []string {
	// The ON LOGIN column stretches to the box's inner right edge (border 2
	// + horizontal padding 4) so the surface background reaches the end of
	// the table instead of stopping at the last word.
	onLoginW := m.width - 6 - (colActive + colType + colListen + colTarget)
	if onLoginW < lipgloss.Width("ON LOGIN") {
		onLoginW = lipgloss.Width("ON LOGIN")
	}

	var lines []string
	lines = append(lines, tableRow(
		rowCell("ACTIVE", colActive, theme.ColorSubtext, true),
		rowCell("TYPE", colType, theme.ColorSubtext, true),
		rowCell("LISTEN", colListen, theme.ColorSubtext, true),
		rowCell("TARGET", colTarget, theme.ColorSubtext, true),
		rowCell("ON LOGIN", onLoginW, theme.ColorSubtext, true),
	))

	if len(m.rules) == 0 {
		lines = append(lines, lipgloss.NewStyle().Background(theme.ColorSurface).Foreground(theme.ColorMuted).Render(
			"No port forwarding rules defined. Press 'a' to add one."))
		return lines
	}

	for i, r := range m.rules {
		sel := i == m.cursor

		dot, dotFG, dotBold := "○", theme.ColorMuted, false
		if m.active[r.Key()] {
			dot, dotFG, dotBold = "●", theme.ColorGreen, true
		}
		if sel {
			dotBold = true
		}

		typ := "[L]"
		typFG := theme.ColorBlue
		if r.Dynamic {
			typ, typFG = "[D]", theme.ColorOrange
		} else if r.Remote {
			typ, typFG = "[R]", theme.ColorBlue
		}
		// ":port" when nothing is bound explicitly, "host:port" otherwise.
		listen := fmt.Sprintf(":%d", r.ListenPort)
		if r.ListenHost != "" {
			listen = fmt.Sprintf("%s:%d", r.ListenHost, r.ListenPort)
		}
		target := "any"
		if !r.Dynamic {
			target = fmt.Sprintf("%s:%d", r.TargetHost, r.TargetPort)
		}

		onLogin, onLoginFG := "no", theme.ColorMuted
		if r.OnLogin {
			onLogin, onLoginFG = "yes", theme.ColorGreen
		}

		// The selection highlight becomes per-cell (bold + secondary color)
		// so every cell keeps its own background segment.
		textFG, textBold := theme.ColorText, false
		if sel {
			textFG, textBold = theme.ColorSecondary, true
		}

		lines = append(lines, tableRow(
			rowCell(dot, colActive, dotFG, dotBold),
			rowCell(typ, colType, typFG, true),
			rowCell(listen, colListen, textFG, textBold),
			rowCell(target, colTarget, textFG, textBold),
			rowCell(onLogin, onLoginW, onLoginFG, textBold),
		))
	}
	return lines
}

func (m Model) renderForm() []string {
	labels := []string{"Direction:", "Listen:", "Target:", "On login:"}
	// Placeholders are direction-aware: for local forwards the listen port
	// lives on this machine and the target is reached via the server; for
	// remote forwards that flips — the listen port opens on the server and
	// the target resolves from this machine. Dynamic rules only bind a local
	// SOCKS port; destinations are resolved per-connection.
	placeholders := map[formField]string{}
	switch m.form[fieldType] {
	case "dynamic":
		placeholders[fieldListen] = "e.g. 1080 or 127.0.0.1:1080"
	default:
		if m.form[fieldType] == "remote" {
			placeholders[fieldListen] = "e.g. 9090 or 0.0.0.0:9090"
			placeholders[fieldTarget] = "e.g. localhost:22 (your PC)"
		} else {
			placeholders[fieldListen] = "e.g. 8080 or 127.0.0.1:8080"
			placeholders[fieldTarget] = "e.g. localhost:80 (your server)"
		}
	}
	toggles := map[formField]bool{fieldType: true, fieldOnLogin: true}

	var lines []string
	action := "Add Forwarding Rule"
	if m.editingIdx >= 0 {
		action = "Edit Forwarding Rule"
	}
	lines = append(lines, lipgloss.NewStyle().Bold(true).Foreground(theme.ColorText).Render(action))
	lines = append(lines, "")

	for _, f := range m.visibleFields() {
		lblFG, lblBold := theme.ColorSubtext, false
		if m.formFocus == f {
			lblFG, lblBold = theme.ColorSecondary, true
		}
		lbl := rowCell(labels[f], formLabelW, lblFG, lblBold)

		var val, hint string
		if toggles[f] {
			val = rowCell(m.form[f], formValueW, theme.ColorGreen, false)
			hint = rowCell("←/→ to toggle", 0, theme.ColorMuted, false)
		} else {
			text := m.form[f]
			if text == "" {
				val = rowCell(placeholders[f], formValueW, theme.ColorMuted, false)
			} else {
				cursorW := 0
				if m.formFocus == f {
					cursorW = 1
				}
				val = rowCell(text, formValueW-cursorW, theme.ColorText, false)
				if cursorW > 0 {
					val += rowCell("█", 1, theme.ColorSecondary, false)
				}
			}
		}

		lines = append(lines, tableRow(lbl, val, hint))
	}

	if m.isDynamicForm() {
		lines = append(lines, "")
		lines = append(lines, lipgloss.NewStyle().Foreground(theme.ColorMuted).Render(
			"SOCKS proxy: unauthenticated, loopback binds only. After enabling, use e.g. "+
				"export HTTPS_PROXY=socks5h://127.0.0.1:<port> ('c' on a dynamic rule copies it)."))
	}
	return lines
}
