package helpfooter

import (
	"reflect"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/ui/theme"
)

// ScreenState represents which screen is currently visible.
type ScreenState int

const (
	ScreenHostList ScreenState = iota
	ScreenKeyList
	ScreenForwards
	ScreenForwardsForm
	ScreenConnecting
	ScreenSessionHub
	ScreenSFTP
	ScreenShell
	ScreenTmux
)

// KeyMap defines the keybindings for different screen states.
type KeyMap struct {
	// Global
	Quit key.Binding
	Help key.Binding

	// Per-tab quit: "q" closes the app from the Hosts and Keys tabs only;
	// on every other screen q means "back" (see BackToList, SFTPClose,
	// and the forwards list view).
	QuitTab key.Binding

	// HostList & Key Management
	Up           key.Binding
	Down         key.Binding
	Filter       key.Binding
	Connect      key.Binding
	SwitchTab    key.Binding
	AddHost      key.Binding
	EditHost     key.Binding
	PickIdentity key.Binding
	DeleteHost   key.Binding
	GenKey       key.Binding
	CopyKey      key.Binding
	ImportKey    key.Binding
	ViewKey      key.Binding
	AgentAdd     key.Binding
	DeleteKey    key.Binding
	ReloadConf   key.Binding

	// Port Forwards tab
	FwdAdd     key.Binding
	FwdEdit    key.Binding
	FwdDelete  key.Binding
	FwdOnLogin key.Binding
	FwdToggle  key.Binding
	FwdCopy    key.Binding
	FwdBack    key.Binding

	// Port Forwards add/edit form
	FwdField    key.Binding
	FwdToggleK  key.Binding
	FwdSave     key.Binding
	FwdFormBack key.Binding

	// Connecting
	CancelConnect key.Binding
	ScrollLogs    key.Binding

	// SessionHub
	OpenShell    key.Binding
	LaunchSFTP   key.Binding
	OpenTmux     key.Binding
	OpenForwards key.Binding
	Disconnect   key.Binding
	BackToList   key.Binding
	NextAction   key.Binding
	SelectBtn    key.Binding

	// Shell (embedded terminal)
	Detach key.Binding

	// Tmux (embedded terminal with session switcher)
	TmuxMenu   key.Binding
	TmuxRename key.Binding
	TmuxPrev   key.Binding
	TmuxNext   key.Binding
	TmuxClose  key.Binding
	TmuxNew    key.Binding

	// SFTP
	SwitchPane key.Binding
	SFTPMark   key.Binding
	SFTPUpload key.Binding
	SFTPDown   key.Binding
	SFTPNewDir key.Binding
	SFTPRename key.Binding
	SFTPDelete key.Binding
	SFTPChmod  key.Binding
	SFTPChown  key.Binding
	SFTPCopy   key.Binding
	SFTPMove   key.Binding
	SFTPEdit   key.Binding
	SFTPClose  key.Binding

	// SFTP refresh (re-list both panes)
	SFTPRefresh key.Binding

	// SFTP transfer queue dialog
	SFTPQueue key.Binding

	// Host list: known_hosts entry manager
	KnownHosts key.Binding
}

// DefaultKeyMap returns the standard key bindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Quit:         key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		Help:         key.NewBinding(key.WithKeys("h"), key.WithHelp("h", "toggle help")),
		QuitTab:      key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit")),
		Up:           key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:         key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		Filter:       key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "filter")),
		Connect:      key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "connect")),
		SwitchTab:    key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch tab")),
		AddHost:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add host")),
		EditHost:     key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		PickIdentity: key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "identity")),
		DeleteHost:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete")),
		KnownHosts:   key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "known hosts")),
		GenKey:       key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "gen key")),
		CopyKey:      key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy pubkey")),
		ImportKey:    key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "import yubikey")),
		ViewKey:      key.NewBinding(key.WithKeys("v", "enter"), key.WithHelp("v", "view key")),
		AgentAdd:     key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "load agent")),
		DeleteKey:    key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete key")),
		ReloadConf:   key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload")),

		FwdAdd:     key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add rule")),
		FwdEdit:    key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit rule")),
		FwdDelete:  key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete rule")),
		FwdOnLogin: key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "on-login")),
		FwdToggle:  key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "establish/cancel")),
		FwdCopy:    key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy proxy (dynamic)")),
		FwdBack:    key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc/q", "back")),

		FwdField:    key.NewBinding(key.WithKeys("tab", "up", "down"), key.WithHelp("tab/↑/↓", "field")),
		FwdToggleK:  key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "toggle")),
		FwdSave:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save rule")),
		FwdFormBack: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),

		CancelConnect: key.NewBinding(key.WithKeys("esc", "ctrl+c"), key.WithHelp("ctrl+c", "interrupt")),
		ScrollLogs:    key.NewBinding(key.WithKeys("pgup", "pgdown"), key.WithHelp("pgup/pgdn", "scroll")),

		OpenShell:    key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "shell")),
		LaunchSFTP:   key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "sftp")),
		OpenTmux:     key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "tmux")),
		OpenForwards: key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "forwards")),
		Disconnect:   key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "disconnect")),
		BackToList:   key.NewBinding(key.WithKeys("q", "b", "esc"), key.WithHelp("q", "back to host list")),
		NextAction:   key.NewBinding(key.WithKeys("tab", "left", "right"), key.WithHelp("tab/←/→", "navigate")),
		SelectBtn:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "select")),

		Detach: key.NewBinding(key.WithKeys("f12"), key.WithHelp("f12", "detach shell")),

		TmuxMenu:   key.NewBinding(key.WithKeys("f5"), key.WithHelp("f5", "browse sessions")),
		TmuxRename: key.NewBinding(key.WithKeys("f6"), key.WithHelp("f6", "rename session")),
		TmuxPrev:   key.NewBinding(key.WithKeys("f7"), key.WithHelp("f7", "prev session")),
		TmuxNew:    key.NewBinding(key.WithKeys("f8"), key.WithHelp("f8", "new session")),
		TmuxNext:   key.NewBinding(key.WithKeys("f9"), key.WithHelp("f9", "next session")),
		TmuxClose:  key.NewBinding(key.WithKeys("f10"), key.WithHelp("f10", "close session")),

		SwitchPane: key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch pane")),
		SFTPMark:   key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "mark")),
		SFTPUpload: key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "upload")),
		SFTPDown:   key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "download")),
		SFTPNewDir: key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "mkdir")),
		SFTPRename: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rename")),
		SFTPDelete: key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete")),
		SFTPChmod:  key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "chmod")),
		SFTPChown:  key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "chown")),
		SFTPCopy:   key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy here")),
		SFTPMove:   key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "move here")),
		SFTPEdit:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		SFTPClose:  key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc/q", "back")),

		SFTPRefresh: key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "refresh (ls)")),
		SFTPQueue:   key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "queue")),
	}
}

// Model coordinates the dynamic footer keybindings help display.
type Model struct {
	help        help.Model
	keys        KeyMap
	activeState ScreenState
	width       int
	showAll     bool
	// tmuxSupported gates the "t tmux" binding in the session hub help; the
	// app sets it from the active session's remote tmux probe result.
	tmuxSupported bool
}

// New creates a new HelpFooter model.
func New(width int) Model {
	h := help.New()
	h.Styles.ShortKey = theme.HelpKeyStyle
	h.Styles.ShortDesc = theme.HelpDescStyle
	h.Styles.ShortSeparator = theme.HelpSepStyle
	h.Styles.FullKey = theme.HelpKeyStyle
	h.Styles.FullDesc = theme.HelpDescStyle
	h.Styles.FullSeparator = theme.HelpSepStyle

	if width <= 0 {
		width = 80
	}
	h.Width = width

	return Model{
		help:        h,
		keys:        DefaultKeyMap(),
		activeState: ScreenHostList,
		width:       width,
		showAll:     false,
	}
}

// SetState updates active screen state.
func (m *Model) SetState(s ScreenState) {
	m.activeState = s
}

// State returns the currently active screen state.
func (m Model) State() ScreenState {
	return m.activeState
}

// SetTmuxSupported toggles the tmux binding in the session hub help.
func (m *Model) SetTmuxSupported(supported bool) {
	m.tmuxSupported = supported
}

// SetWidth updates width.
func (m *Model) SetWidth(w int) {
	m.width = w
	helpW := w - 2
	if helpW < 10 {
		helpW = 10
	}
	m.help.Width = helpW
}

// ToggleShowAll toggles expanded help mode.
func (m *Model) ToggleShowAll() {
	m.showAll = !m.showAll
	m.help.ShowAll = m.showAll
}

// ---------------------------------------------------------------------------
// Help footer factory
// ---------------------------------------------------------------------------

// footerCategory is a positional bucket in the canonical help-footer order.
// Every screen's binding list passes through orderedHelp before rendering,
// so bindings always appear in the same section order on every tab:
//
//	actions → navigation → back/close → quit → help
type footerCategory int

const (
	catAction footerCategory = iota
	catNav
	catBack
	catQuit
	catHelp
)

// category classifies a binding into its canonical footer section by
// identity against the known KeyMap entries. key.Binding is a struct and not
// comparable with ==, but the factory is always handed the very binding
// objects held by the KeyMap, so reflect.DeepEqual (which short-circuits on
// identical pointers) is an exact identity test here. Bindings the KeyMap
// does not know (display-only hints such as the mouse "drag" binding) are
// treated as actions and keep their relative position.
func (k KeyMap) category(b key.Binding) footerCategory {
	same := func(other key.Binding) bool { return reflect.DeepEqual(other, b) }
	switch {
	case same(k.Help):
		return catHelp
	case same(k.Quit), same(k.QuitTab):
		return catQuit
	case same(k.SwitchTab), same(k.NextAction), same(k.ScrollLogs):
		return catNav
	case same(k.BackToList), same(k.FwdBack), same(k.FwdFormBack), same(k.SFTPClose), same(k.CancelConnect):
		return catBack
	default:
		return catAction
	}
}

// orderedHelp is the help footer factory: it returns the given bindings in
// the canonical footer order regardless of the order they were supplied in.
// The sort is stable, so bindings within one category keep their authored
// relative order (e.g. F5→F10 on the tmux tab).
func (k KeyMap) orderedHelp(bindings []key.Binding) []key.Binding {
	out := make([]key.Binding, len(bindings))
	copy(out, bindings)
	sort.SliceStable(out, func(i, j int) bool {
		return k.category(out[i]) < k.category(out[j])
	})
	return out
}

// orderedRows applies orderedHelp to every expanded-help row and orders the
// rows themselves by the category of their first binding, so expanded help
// (h toggle) reads in the same section order as the short footer.
func (k KeyMap) orderedRows(rows [][]key.Binding) [][]key.Binding {
	out := make([][]key.Binding, 0, len(rows))
	for _, r := range rows {
		if len(r) == 0 {
			continue
		}
		out = append(out, k.orderedHelp(r))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return k.category(out[i][0]) < k.category(out[j][0])
	})
	return out
}

// ordered is the Model-level shortcut into the factory.
func (m Model) ordered(bindings ...key.Binding) []key.Binding {
	return m.keys.orderedHelp(bindings)
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetWidth(msg.Width)
	}
	return m, nil
}

// ShortHelp returns keybindings for current screen state in short mode.
// The list is assembled here in any convenient order; the footer factory
// (ordered) normalizes it into the canonical section order so every tab's
// footer reads consistently: actions → navigation → back/close → quit → help.
func (m Model) ShortHelp() []key.Binding {
	switch m.activeState {
	case ScreenHostList:
		return m.ordered(m.keys.Connect, m.keys.SwitchTab, m.keys.AddHost, m.keys.EditHost, m.keys.PickIdentity, m.keys.DeleteHost, m.keys.KnownHosts, m.keys.Up, m.keys.Down, m.keys.Filter, m.keys.ReloadConf, m.keys.Help, m.keys.Quit, m.keys.QuitTab)
	case ScreenKeyList:
		return m.ordered(m.keys.SwitchTab, m.keys.GenKey, m.keys.CopyKey, m.keys.ImportKey, m.keys.ViewKey, m.keys.AgentAdd, m.keys.DeleteKey, m.keys.Up, m.keys.Down, m.keys.Filter, m.keys.ReloadConf, m.keys.Help, m.keys.Quit, m.keys.QuitTab)
	case ScreenForwards:
		// No Help/Quit bindings here: on this tab "h" is reserved for text
		// input and "q" means "back" (list mode) or nothing (form mode) —
		// esc is the universal way out, quit is ctrl+c.
		return m.ordered(m.keys.FwdAdd, m.keys.FwdEdit, m.keys.FwdDelete, m.keys.FwdOnLogin, m.keys.FwdToggle, m.keys.FwdCopy, m.keys.FwdBack, m.keys.SwitchTab, m.keys.ReloadConf)
	case ScreenForwardsForm:
		// Add/edit rule form: only the form bindings apply; no reload (r is
		// typeable text), no tab switching (tab navigates fields).
		return m.ordered(m.keys.FwdToggleK, m.keys.FwdField, m.keys.FwdSave, m.keys.FwdFormBack)
	case ScreenConnecting:
		return m.ordered(m.keys.CancelConnect)
	case ScreenSessionHub:
		bindings := []key.Binding{m.keys.OpenShell, m.keys.LaunchSFTP}
		if m.tmuxSupported {
			bindings = append(bindings, m.keys.OpenTmux)
		}
		bindings = append(bindings, m.keys.OpenForwards, m.keys.Disconnect, m.keys.BackToList, m.keys.NextAction, m.keys.Help)
		return m.ordered(bindings...)
	case ScreenSFTP:
		return m.ordered(m.keys.SwitchPane, m.keys.SFTPMark, m.keys.SFTPUpload, m.keys.SFTPDown, m.keys.SFTPRefresh, m.keys.SFTPNewDir, m.keys.SFTPRename, m.keys.SFTPDelete, m.keys.SFTPChmod, m.keys.SFTPChown, m.keys.SFTPCopy, m.keys.SFTPMove, m.keys.SFTPEdit, m.keys.SFTPQueue, m.keys.SFTPClose)
	case ScreenShell:
		// No Help binding: while the shell is focused every key except F12
		// is forwarded to the PTY, so "h" never reaches the help toggle.
		return m.ordered(m.keys.Detach, mouseHelpBinding())
	case ScreenTmux:
		// Same forwarding caveat as ScreenShell; F5-F10 and F12 are
		// intercepted by the app before bytes reach the PTY.
		return m.ordered(m.keys.TmuxMenu, m.keys.TmuxRename, m.keys.TmuxPrev, m.keys.TmuxNew, m.keys.TmuxNext, m.keys.TmuxClose, m.keys.Detach, mouseHelpBinding())
	default:
		return m.ordered(m.keys.Help, m.keys.Quit)
	}
}

func (m Model) renderShortHelpLines() []string {
	bindings := m.ShortHelp()
	availWidth := m.width - 2
	if availWidth < 10 {
		availWidth = 10
	}

	sep := theme.HelpSepStyle.Render(" • ")
	sepWidth := lipgloss.Width(sep)

	var lines []string
	var currentLineParts []string
	currentLineWidth := 0
	maxLines := 4 // Max 3 lines taller than original 1-line footer

	for _, b := range bindings {
		if !b.Enabled() || b.Help().Key == "" {
			continue
		}
		item := theme.HelpKeyStyle.Render(b.Help().Key) + " " + theme.HelpDescStyle.Render(b.Help().Desc)
		itemWidth := lipgloss.Width(item)

		if len(currentLineParts) == 0 {
			currentLineParts = append(currentLineParts, item)
			currentLineWidth = itemWidth
		} else {
			if currentLineWidth+sepWidth+itemWidth <= availWidth {
				currentLineParts = append(currentLineParts, item)
				currentLineWidth += sepWidth + itemWidth
			} else {
				lines = append(lines, strings.Join(currentLineParts, sep))
				if len(lines) >= maxLines {
					currentLineParts = nil
					break
				}
				currentLineParts = []string{item}
				currentLineWidth = itemWidth
			}
		}
	}

	if len(currentLineParts) > 0 && len(lines) < maxLines {
		lines = append(lines, strings.Join(currentLineParts, sep))
	}

	if len(lines) == 0 {
		lines = []string{""}
	}

	return lines
}

// Height returns the number of lines occupied by the footer.
func (m Model) Height() int {
	if m.showAll {
		adapter := customKeyMapAdapter{
			short: m.ShortHelp(),
			full:  m.FullHelp(),
		}
		helpStr := strings.TrimSpace(m.help.View(adapter))
		if helpStr == "" {
			return 1
		}
		return strings.Count(helpStr, "\n") + 1
	}
	lines := m.renderShortHelpLines()
	if len(lines) == 0 {
		return 1
	}
	return len(lines)
}

// FullHelp returns keybindings for current screen state in expanded mode.
// Like ShortHelp, every row passes through the footer factory: bindings
// inside a row are normalized into the canonical section order and the rows
// themselves are ordered by their leading section (actions first, then
// navigation, back/close, quit, help).
func (m Model) FullHelp() [][]key.Binding {
	switch m.activeState {
	case ScreenHostList:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.Up, m.keys.Down, m.keys.Connect, m.keys.SwitchTab},
			{m.keys.AddHost, m.keys.EditHost, m.keys.PickIdentity, m.keys.DeleteHost, m.keys.KnownHosts},
			{m.keys.Filter, m.keys.ReloadConf, m.keys.QuitTab, m.keys.Help, m.keys.Quit},
		})
	case ScreenKeyList:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.Up, m.keys.Down, m.keys.SwitchTab},
			{m.keys.GenKey, m.keys.CopyKey, m.keys.ImportKey, m.keys.ViewKey, m.keys.AgentAdd, m.keys.DeleteKey},
			{m.keys.Filter, m.keys.ReloadConf, m.keys.QuitTab, m.keys.Help, m.keys.Quit},
		})
	case ScreenForwards:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.FwdAdd, m.keys.FwdEdit, m.keys.FwdDelete, m.keys.FwdOnLogin, m.keys.FwdToggle, m.keys.FwdCopy},
			{m.keys.FwdBack, m.keys.SwitchTab, m.keys.ReloadConf},
		})
	case ScreenForwardsForm:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.FwdToggleK, m.keys.FwdField, m.keys.FwdSave, m.keys.FwdFormBack},
		})
	case ScreenConnecting:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.CancelConnect},
		})
	case ScreenSessionHub:
		row := []key.Binding{m.keys.OpenShell, m.keys.LaunchSFTP}
		if m.tmuxSupported {
			row = append(row, m.keys.OpenTmux)
		}
		row = append(row, m.keys.OpenForwards, m.keys.Disconnect)
		return m.keys.orderedRows([][]key.Binding{
			row,
			{m.keys.BackToList, m.keys.NextAction, m.keys.SelectBtn, m.keys.Help},
		})
	case ScreenSFTP:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.SwitchPane, m.keys.SFTPMark, m.keys.SFTPUpload, m.keys.SFTPDown, m.keys.SFTPRefresh},
			{m.keys.SFTPNewDir, m.keys.SFTPRename, m.keys.SFTPDelete, m.keys.SFTPChmod, m.keys.SFTPChown, m.keys.SFTPCopy, m.keys.SFTPMove, m.keys.SFTPEdit, m.keys.SFTPQueue, m.keys.SFTPClose},
		})
	case ScreenShell:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.Detach},
		})
	case ScreenTmux:
		return m.keys.orderedRows([][]key.Binding{
			{m.keys.TmuxMenu, m.keys.TmuxRename, m.keys.TmuxPrev, m.keys.TmuxNew, m.keys.TmuxNext, m.keys.TmuxClose},
			{m.keys.Detach},
		})
	default:
		return m.keys.orderedRows([][]key.Binding{{m.keys.Quit}})
	}
}

type customKeyMapAdapter struct {
	short []key.Binding
	full  [][]key.Binding
}

func (a customKeyMapAdapter) ShortHelp() []key.Binding {
	return a.short
}

func (a customKeyMapAdapter) FullHelp() [][]key.Binding {
	return a.full
}

// View renders the help line(s). The footer deliberately has no explicit
// background: it inherits the terminal's default background, so no bar color
// is painted. (Previously an outer Background(ColorDarkBg) combined with
// nested child styles whose ESC[0m resets cleared it, which painted the
// background inconsistently.)
func (m Model) View() string {
	if m.showAll {
		adapter := customKeyMapAdapter{
			short: m.ShortHelp(),
			full:  m.FullHelp(),
		}

		return lipgloss.NewStyle().
			Width(m.width).
			MaxWidth(m.width).
			Padding(0, 1).
			Render(strings.TrimSpace(m.help.View(adapter)))
	}

	lines := m.renderShortHelpLines()
	return lipgloss.NewStyle().
		Width(m.width).
		MaxWidth(m.width).
		Padding(0, 1).
		Render(strings.Join(lines, "\n"))
}

// mouseHelpBinding is a display-only hint for the embedded-terminal mouse
// support: left-drag marks text (copied on release), right-click pastes.
func mouseHelpBinding() key.Binding {
	return key.NewBinding(key.WithKeys("drag"), key.WithHelp("drag", "copy"))
}
