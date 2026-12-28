package hostlist

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/knownhosts"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/forwardview"
	"stui/internal/ui/theme"
)

var (
	warningBannerStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FFAF00")).
				Background(lipgloss.Color("#3A2A00")).
				Padding(0, 1).
				MarginBottom(1)

	// configPathStyle renders the "which SSH config is loaded" line in the
	// Hosts tab so a custom config (set via -config/-c) is always visible.
	configPathStyle = lipgloss.NewStyle().
			Foreground(theme.ColorMuted).
			Padding(0, 1)
)

// Tab represents the active management tab.
type Tab int

const (
	// TabHosts represents the SSH Host Management tab.
	TabHosts Tab = iota
	// TabKeys represents the SSH Keys and Identities tab.
	TabKeys
	// TabForwards represents the Port Forwarding tab of the selected host.
	TabForwards
)

// DialogState indicates which modal dialog is currently visible.
type DialogState int

const (
	DialogNone DialogState = iota
	DialogHostForm
	DialogKeyGen
	DialogViewKey
	DialogConfirmDelete
	DialogImportYubiKey
	DialogPickIdentity
	DialogAssignKey
	DialogError
	DialogHostKeyAccept
	DialogHostKeyChanged
	DialogKnownHosts
)

// Model represents the Host and Key Management component.
type Model struct {
	activeTab    Tab
	activeDialog DialogState

	hostList list.Model
	keyList  list.Model

	hosts      []sshconfig.HostEntry
	keys       []sshkey.SSHKey
	warnings   []sshconfig.ValidationWarning
	configPath string
	keyDir     string

	// Modals
	hostDialog         HostFormDialog
	keyGenDialog       KeyGenDialog
	viewKeyDialog      ViewKeyDialog
	confirmDialog      ConfirmDeleteDialog
	yubiKeyDialog      ImportYubiKeyDialog
	pickIdentityDialog PickIdentityDialog
	assignKeyDialog    AssignKeyToHostDialog
	errorDialog        ErrorDialog

	// Host-key awareness dialogs and per-host status badges.
	acceptDialog     HostKeyAcceptDialog
	changedDialog    HostKeyChangedDialog
	knownHostsDialog KnownHostsDialog
	// hostKeyStatus caches known/new/changed per lowercased alias so badges
	// survive reloads, mirroring reconnectInfo.
	hostKeyStatus map[string]string

	// forwardsView manages the port forwarding rules of the host selected
	// in the Hosts tab; it is created lazily when the Forwards tab is first
	// opened. fwdAlias/fwdConnected/fwdActive carry the live connection
	// context pushed in by the app via SetForwardContext.
	forwardsView *forwardview.Model
	fwdAlias     string
	fwdConnected bool
	fwdActive    map[string]bool

	// returnToDialogAfterError remembers which dialog to restore once the
	// error dialog is dismissed (e.g. back to the host form with input intact).
	returnToDialogAfterError DialogState

	// reconnectInfo tracks reconnect supervisor progress per host (lowercased
	// alias -> [attempt, max]) so the badge survives item rebuilds.
	reconnectInfo map[string][2]int

	width  int
	height int
	err    error
}

// New creates and initializes a Host and Key Manager Model.
func New(hosts []sshconfig.HostEntry, configPath string, width, height int) Model {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}

	// 1. Hosts List
	hostItems := make([]list.Item, len(hosts))
	for i, h := range hosts {
		hostItems[i] = HostItem{Host: h}
	}

	hostDelegate := HostDelegate{}
	hl := list.New(hostItems, hostDelegate, width, height)
	hl.SetShowTitle(false)
	hl.SetShowStatusBar(true)
	hl.SetFilteringEnabled(true)
	hl.SetShowHelp(false)

	hl.AdditionalShortHelpKeys = func() []key.Binding {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "connect")),
			key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add host")),
			key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit host")),
			key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "pick identity")),
			key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete host")),
			key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "known hosts")),
			key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch tab")),
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload")),
			key.NewBinding(key.WithKeys("C"), key.WithHelp("C", "cancel reconnect")),
		}
	}

	// 2. Keys List
	keyDelegate := KeyDelegate{}
	kl := list.New([]list.Item{}, keyDelegate, width, height)
	kl.SetShowTitle(false)
	kl.SetShowStatusBar(true)
	kl.SetFilteringEnabled(true)
	kl.SetShowHelp(false)

	kl.AdditionalShortHelpKeys = func() []key.Binding {
		return []key.Binding{
			key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "generate key")),
			key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy pubkey")),
			key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "import yubikey")),
			key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "assign to host")),
			key.NewBinding(key.WithKeys("v", "enter"), key.WithHelp("v/enter", "view pubkey")),
			key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "add to agent")),
			key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete key")),
			key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch tab")),
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload")),
		}
	}

	keyDir := sshkey.DefaultKeyDir()

	m := Model{
		activeTab:    TabHosts,
		activeDialog: DialogNone,
		hostList:     hl,
		keyList:      kl,
		hosts:        hosts,
		configPath:   configPath,
		keyDir:       keyDir,
		width:        width,
		height:       height,
	}
	m.resizeLists()

	return m
}

// Init initializes the component commands.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.ReloadKeysCmd(), m.ScanHostKeyBadgesCmd())
}

// ActiveTab returns the currently selected tab.
func (m Model) ActiveTab() Tab {
	return m.activeTab
}

// SetActiveTab sets the currently active tab.
// SetActiveTab switches the management tab, syncing the embedded port
// forwarding view when the Forwards tab is activated.
func (m *Model) SetActiveTab(tab Tab) {
	m.activeTab = tab
	if tab == TabForwards {
		m.syncForwardsView()
	}
	m.resizeLists()
}

// IsDialogOpen reports whether any modal dialog is currently active.
func (m Model) IsDialogOpen() bool {
	return m.activeDialog != DialogNone
}

// itemIndexAt maps a click y coordinate inside a rendered bubbles list view
// to an index into the list's visible items. The y origin is the top of the
// list's own View(); itemHeight is the delegate's per-item line count.
// Returns false when y lands on list chrome (filter prompt, status bar) or
// empty space below the last item of the page.
func itemIndexAt(l list.Model, itemHeight int, y int) (int, bool) {
	// bubbles/list chrome above the first item: the (empty) title section is
	// one line, replaced by the two-line filter prompt while filtering; the
	// status bar always renders two lines (text + bottom padding).
	if l.FilterState() == list.Filtering {
		y -= 2
	} else {
		y--
	}
	y -= 2
	if y < 0 {
		return 0, false
	}

	items := l.VisibleItems()
	if len(items) == 0 {
		return 0, false
	}

	// Items are contiguous blocks of itemHeight lines (no spacing) starting
	// at the top of the current page.
	start, end := l.Paginator.GetSliceBounds(len(items))
	idx := start + y/itemHeight
	if idx < start || idx >= end {
		return 0, false
	}
	return idx, true
}

// HostAtPoint maps a click position to the host row under the pointer. The
// y coordinate is measured in terminal cells from the top of this component's
// rendered view (the application header row excluded), matching View()'s
// layout. The bool reports whether the click landed on a host row; clicks on
// chrome (banner, filter prompt, status bar) or empty space report false.
func (m Model) HostAtPoint(y int) (sshconfig.HostEntry, bool) {
	if m.activeTab != TabHosts || m.activeDialog != DialogNone {
		return sshconfig.HostEntry{}, false
	}

	// Warning banner occupies one line above the list.
	if len(m.warnings) > 0 {
		y--
	}

	idx, ok := itemIndexAt(m.hostList, HostDelegate{}.Height(), y)
	if !ok {
		return sshconfig.HostEntry{}, false
	}
	item, ok := m.hostList.VisibleItems()[idx].(HostItem)
	if !ok {
		return sshconfig.HostEntry{}, false
	}
	return item.Host, true
}

// KeyAtPoint maps a click position to the SSH key row under the pointer, with
// the same coordinate conventions as HostAtPoint. The bool reports whether the
// click landed on a key row.
func (m Model) KeyAtPoint(y int) (sshkey.SSHKey, bool) {
	if m.activeTab != TabKeys || m.activeDialog != DialogNone {
		return sshkey.SSHKey{}, false
	}

	if len(m.warnings) > 0 {
		y--
	}

	idx, ok := itemIndexAt(m.keyList, KeyDelegate{}.Height(), y)
	if !ok {
		return sshkey.SSHKey{}, false
	}
	item, ok := m.keyList.VisibleItems()[idx].(KeyItem)
	if !ok {
		return sshkey.SSHKey{}, false
	}
	return item.Key, true
}

// OpenViewKeyDialogFor opens the public-key viewer for key, mirroring the
// "v"/"p"/enter keybinding on the Keys tab. It backs click-to-view.
func (m *Model) OpenViewKeyDialogFor(key sshkey.SSHKey) {
	m.viewKeyDialog = NewViewKeyDialog(key)
	m.activeDialog = DialogViewKey
}

// IsFiltering returns true if either host or key list search filter is currently active.
func (m Model) IsFiltering() bool {
	if m.activeTab == TabHosts {
		return m.hostList.FilterState() == list.Filtering
	}
	return m.keyList.FilterState() == list.Filtering
}

// Update handles incoming messages and events.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)

	case SetHostStateMsg:
		m.SetHostState(msg.Alias, msg.State)

	case HostsLoadedMsg:
		// Carry over runtime connection states across the reload so live
		// sessions don't lose their badges just because the SSH config was
		// re-read from disk (fresh entries carry a zero-value state).
		prevStates := make(map[string]sshconfig.ConnectionState, len(m.hosts))
		for _, h := range m.hosts {
			prevStates[h.Alias] = h.ConnectionState
		}
		for i := range msg.Hosts {
			if s, ok := prevStates[msg.Hosts[i].Alias]; ok {
				msg.Hosts[i].ConnectionState = s
				log.Printf("[hostlist] Reload preserved connection state for %q: %v", msg.Hosts[i].Alias, s)
			}
		}
		m.SetHosts(msg.Hosts)
		m.SetWarnings(msg.Warnings)
		if m.activeTab == TabForwards {
			// Refresh the rule list from the reloaded config.
			m.syncForwardsView()
		}
		// Refresh known-hosts badges off the UI loop (async, cached).
		return m, m.ScanHostKeyBadgesCmd()

	case KeysLoadedMsg:
		m.SetKeys(msg.Keys)

	case HostKeyBadgesScannedMsg:
		for alias, status := range msg.Statuses {
			m.SetHostKeyStatus(alias, status)
		}

	case ReloadMsg:
		return m, tea.Batch(m.ReloadCmd(), m.ReloadKeysCmd())
	}

	// 1. Route events to active Modal Dialog if open
	if m.activeDialog != DialogNone {
		return m.updateDialog(msg)
	}

	// 1b. The Port Forwarding tab owns all input while active: keys go to
	// the embedded forwarding view (including Tab, which navigates its form
	// fields), esc/q (IsClosed) closes the view; the host list falls back to
	// the Hosts tab and the app layer redirects to the host's SSH tab.
	if m.activeTab == TabForwards {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			// 'r' reloads the config — but only outside the add/edit form,
			// where 'r' is typeable text.
			if keyMsg.String() == "r" && !m.ForwardsFormOpen() {
				return m, tea.Batch(m.ReloadCmd(), m.ReloadKeysCmd())
			}
		}
		if m.forwardsView == nil {
			m.syncForwardsView()
		}
		if m.forwardsView != nil {
			model, cmd := m.forwardsView.Update(msg)
			*m.forwardsView = model
			if model.IsClosed() {
				m.forwardsView = nil
				m.activeTab = TabHosts
				m.resizeLists()
				return m, nil
			}
			return m, cmd
		}
		return m, nil
	}

	// 2. Normal tab and list navigation
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		// When filter input is active, delegate typing to active list model
		if m.activeTab == TabHosts && m.hostList.FilterState() == list.Filtering {
			var cmd tea.Cmd
			m.hostList, cmd = m.hostList.Update(msg)
			return m, cmd
		}
		if m.activeTab == TabKeys && m.keyList.FilterState() == list.Filtering {
			var cmd tea.Cmd
			m.keyList, cmd = m.keyList.Update(msg)
			return m, cmd
		}

		switch keyMsg.String() {
		case "tab":
			// Cycle Hosts <-> Keys. The Port Forwards tab is not part of
			// this cycle: it is connection-scoped, entered via the header
			// tab, and left with esc/q.
			if m.activeTab == TabHosts {
				m.activeTab = TabKeys
			} else {
				m.activeTab = TabHosts
			}
			m.resizeLists()
			return m, nil

		case "r":
			return m, tea.Batch(m.ReloadCmd(), m.ReloadKeysCmd())
		}

		// Tab-specific keybindings
		if m.activeTab == TabHosts {
			switch keyMsg.String() {
			case "enter":
				if item, ok := m.hostList.SelectedItem().(HostItem); ok {
					return m, func() tea.Msg {
						return ConnectMsg{Host: item.Host}
					}
				}

			case "a", "n":
				// Open Add Host dialog
				m.hostDialog = NewHostFormDialog(nil, m.keys)
				m.activeDialog = DialogHostForm
				return m, nil

			case "e":
				// Open Edit Host dialog
				if item, ok := m.hostList.SelectedItem().(HostItem); ok {
					m.hostDialog = NewHostFormDialog(&item.Host, m.keys)
					m.activeDialog = DialogHostForm
					return m, nil
				}

			case "i":
				// Open Pick Identity Key dialog
				if item, ok := m.hostList.SelectedItem().(HostItem); ok {
					m.pickIdentityDialog = NewPickIdentityDialog(item.Host.Alias, m.keys)
					m.activeDialog = DialogPickIdentity
					return m, nil
				}

			case "x", "d":
				// Open Confirm Delete Host dialog
				if item, ok := m.hostList.SelectedItem().(HostItem); ok {
					m.confirmDialog = NewConfirmDeleteDialog("Delete SSH Host", item.Host.Alias, false)
					m.activeDialog = DialogConfirmDelete
					return m, nil
				}

			case "o":
				// Open the known_hosts entry manager for the selected host.
				if item, ok := m.hostList.SelectedItem().(HostItem); ok {
					return m.OpenKnownHostsDialogFor(item.Host)
				}
			}
		} else if m.activeTab == TabKeys {
			switch keyMsg.String() {
			case "a", "n":
				// Open KeyGen dialog
				m.keyGenDialog = NewKeyGenDialog()
				m.activeDialog = DialogKeyGen
				return m, nil

			case "c", "y":
				// Copy public key to clipboard directly from list
				if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
					return m, func() tea.Msg {
						return CopyPublicKeyMsg{Key: item.Key}
					}
				}

			case "i":
				// Open Import YubiKey dialog
				m.yubiKeyDialog = NewImportYubiKeyDialog(m.keyDir)
				m.activeDialog = DialogImportYubiKey
				return m, nil

			case "s", "u":
				// Open Assign Key to Host dialog
				if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
					m.assignKeyDialog = NewAssignKeyToHostDialog(item.Key, m.hosts)
					m.activeDialog = DialogAssignKey
					return m, nil
				}

			case "v", "p", "enter":
				// Open View Public Key dialog
				if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
					m.viewKeyDialog = NewViewKeyDialog(item.Key)
					m.activeDialog = DialogViewKey
					return m, nil
				}

			case "l":
				// Load key into ssh-agent
				if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
					return m, func() tea.Msg {
						return LoadKeyToAgentMsg{Path: item.Key.Path}
					}
				}

			case "x", "d":
				// Open Confirm Delete Key dialog
				if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
					m.confirmDialog = NewConfirmDeleteDialog("Delete SSH Key", item.Key.Path, true)
					m.activeDialog = DialogConfirmDelete
					return m, nil
				}
			}
		}
	}

	// 3. Delegate to underlying active list
	if m.activeTab == TabHosts {
		var cmd tea.Cmd
		m.hostList, cmd = m.hostList.Update(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	} else {
		var cmd tea.Cmd
		m.keyList, cmd = m.keyList.Update(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	return m, tea.Batch(cmds...)
}

func (m Model) updateDialog(msg tea.Msg) (Model, tea.Cmd) {
	switch m.activeDialog {
	case DialogHostForm:
		done, entry, cmd := m.hostDialog.Update(msg)
		if m.hostDialog.validationErr != nil {
			// Form validation failed (e.g. alias contains spaces): show the
			// error dialog and return to the form afterwards so input is kept.
			m.errorDialog = NewErrorDialog("Invalid Host Alias", m.hostDialog.validationErr.Error())
			m.hostDialog.validationErr = nil
			m.returnToDialogAfterError = DialogHostForm
			m.activeDialog = DialogError
			return m, cmd
		}
		if done {
			m.activeDialog = DialogNone
			if entry != nil {
				orig := m.hostDialog.OriginalAlias
				return m, func() tea.Msg {
					return SaveHostMsg{Host: *entry, OriginalAlias: orig}
				}
			}
		}
		return m, cmd

	case DialogError:
		if m.errorDialog.Update(msg) {
			if m.returnToDialogAfterError != DialogNone {
				m.activeDialog = m.returnToDialogAfterError
				m.returnToDialogAfterError = DialogNone
			} else {
				m.activeDialog = DialogNone
			}
		}
		return m, nil

	case DialogKeyGen:
		done, opts, cmd := m.keyGenDialog.Update(msg)
		if done {
			m.activeDialog = DialogNone
			if opts != nil {
				return m, func() tea.Msg {
					return GenerateKeyMsg{Options: *opts}
				}
			}
		}
		return m, cmd

	case DialogViewKey:
		closed := m.viewKeyDialog.Update(msg)
		if closed {
			m.activeDialog = DialogNone
		}
		return m, nil

	case DialogImportYubiKey:
		done, opts, cmd := m.yubiKeyDialog.Update(msg)
		if done {
			m.activeDialog = DialogNone
			if opts != nil {
				return m, func() tea.Msg {
					return ImportYubiKeyMsg{Options: *opts}
				}
			}
			return m, nil
		}
		return m, cmd

	case DialogConfirmDelete:
		done, confirmed := m.confirmDialog.Update(msg)
		if done {
			m.activeDialog = DialogNone
			if confirmed {
				if m.confirmDialog.IsKey {
					path := m.confirmDialog.ItemName
					return m, func() tea.Msg {
						return DeleteKeyMsg{Path: path}
					}
				}
				alias := m.confirmDialog.ItemName
				return m, func() tea.Msg {
					return DeleteHostMsg{Alias: alias}
				}
			}
		}
		return m, nil

	case DialogPickIdentity:
		done, selectedPath, cancelled := m.pickIdentityDialog.Update(msg)
		if done {
			m.activeDialog = DialogNone
			if !cancelled {
				alias := m.pickIdentityDialog.HostAlias
				return m, func() tea.Msg {
					return AssignIdentityMsg{Alias: alias, IdentityPath: selectedPath}
				}
			}
		}
		return m, nil

	case DialogAssignKey:
		done, selectedHost, cancelled := m.assignKeyDialog.Update(msg)
		if done {
			m.activeDialog = DialogNone
			if !cancelled && selectedHost != "" {
				path := m.assignKeyDialog.KeyPath
				return m, func() tea.Msg {
					return AssignIdentityMsg{Alias: selectedHost, IdentityPath: path}
				}
			}
		}
		return m, nil

	case DialogHostKeyAccept:
		if m.acceptDialog.Update(msg) {
			host := m.acceptDialog.Host
			m.activeDialog = DialogNone
			if m.acceptDialog.accepted && m.acceptDialog.sel < len(m.acceptDialog.Keys) {
				key := m.acceptDialog.Keys[m.acceptDialog.sel]
				return m, func() tea.Msg {
					return AcceptHostKeyMsg{Host: host, Key: key}
				}
			}
			return m, func() tea.Msg {
				return AbortHostKeyMsg{Host: host}
			}
		}
		return m, nil

	case DialogHostKeyChanged:
		if m.changedDialog.Update(msg) {
			host := m.changedDialog.Host
			stored := m.changedDialog.Stored
			key := m.changedDialog.Key
			updated := m.changedDialog.update
			m.activeDialog = DialogNone
			if updated {
				return m, func() tea.Msg {
					return UpdateHostKeyMsg{Host: host, Stored: stored, Key: key}
				}
			}
			return m, func() tea.Msg {
				return AbortHostKeyMsg{Host: host}
			}
		}
		return m, nil

	case DialogKnownHosts:
		// KnownHostsLoadedMsg refreshes the entry list even while idle.
		if lk, ok := msg.(KnownHostsLoadedMsg); ok {
			m.knownHostsDialog.Update(lk)
			return m, nil
		}
		if m.knownHostsDialog.Update(msg) {
			host := m.knownHostsDialog.Host
			remove := m.knownHostsDialog.RemoveReq
			copyFp := m.knownHostsDialog.CopyReq
			m.activeDialog = DialogNone
			var cmds []tea.Cmd
			if remove != nil {
				cmds = append(cmds, func() tea.Msg {
					return RemoveKnownHostEntryMsg{Host: host, Entry: *remove}
				})
			}
			if copyFp != "" {
				cmds = append(cmds, func() tea.Msg {
					return CopyFingerprintMsg{Fingerprint: copyFp}
				})
			}
			return m, tea.Batch(cmds...)
		}
		return m, nil
	}

	return m, nil
}

// ReloadCmd returns a tea.Cmd that re-reads the SSH configuration from disk.
func (m Model) ReloadCmd() tea.Cmd {
	path := m.configPath
	return func() tea.Msg {
		cfg, err := sshconfig.LoadConfig(path)
		if err != nil {
			return ErrorMsg{Err: err}
		}

		hosts, err := sshconfig.ListHosts(cfg)
		if err != nil {
			return ErrorMsg{Err: err}
		}

		warnings, _ := sshconfig.LintFile(path)

		return HostsLoadedMsg{
			Hosts:    hosts,
			Warnings: warnings,
		}
	}
}

// ReloadKeysCmd returns a tea.Cmd that scans the key directory for SSH keys.
func (m Model) ReloadKeysCmd() tea.Cmd {
	dir := m.keyDir
	return func() tea.Msg {
		keys, err := sshkey.ListKeys(dir)
		if err != nil {
			return ErrorMsg{Err: err}
		}
		return KeysLoadedMsg{Keys: keys}
	}
}

// View renders the Host and Key Management component.
func (m Model) View() string {
	var view strings.Builder

	// 1. Warnings banner if present
	if len(m.warnings) > 0 {
		warnText := fmt.Sprintf("⚠️  %d Apple SSH compatibility warning(s) detected (e.g. %s)", len(m.warnings), m.warnings[0].Directive)
		view.WriteString(warningBannerStyle.Width(m.width).MaxWidth(m.width).Render(warnText))
		view.WriteString("\n")
	}

	// 2. Render Modal Dialog if active
	if m.activeDialog != DialogNone {
		var dlgContent string
		switch m.activeDialog {
		case DialogHostForm:
			dlgContent = m.hostDialog.View()
		case DialogKeyGen:
			dlgContent = m.keyGenDialog.View()
		case DialogViewKey:
			dlgContent = m.viewKeyDialog.View()
		case DialogConfirmDelete:
			dlgContent = m.confirmDialog.View()
		case DialogImportYubiKey:
			dlgContent = m.yubiKeyDialog.View()
		case DialogPickIdentity:
			dlgContent = m.pickIdentityDialog.View()
		case DialogAssignKey:
			dlgContent = m.assignKeyDialog.View()
		case DialogError:
			dlgContent = m.errorDialog.View()
		case DialogHostKeyAccept:
			dlgContent = m.acceptDialog.View()
		case DialogHostKeyChanged:
			dlgContent = m.changedDialog.View()
		case DialogKnownHosts:
			dlgContent = m.knownHostsDialog.View()
		}
		if m.width > 0 && m.height > 0 {
			return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, dlgContent)
		}
		view.WriteString(dlgContent)
		return view.String()
	}

	// 3. Render Active Tab Content
	switch m.activeTab {
	case TabHosts:
		if m.configPath != "" {
			view.WriteString(configPathStyle.Render("SSH config: " + sshkey.TildePath(m.configPath)))
			view.WriteString("\n")
		}
		view.WriteString(m.hostList.View())
	case TabKeys:
		view.WriteString(m.keyList.View())
	case TabForwards:
		if m.forwardsView != nil {
			view.WriteString(m.forwardsView.View())
		} else {
			view.WriteString(lipgloss.NewStyle().Foreground(theme.ColorMuted).Render(
				"Connect to a host to manage its port forwarding rules."))
		}
	}

	return view.String()
}

// SetForwardContext refreshes the live connection context of the Port
// Forwarding tab. The app calls it on every update cycle with the connected
// host's state (alias, connected, active rule keys); an empty alias means no
// connection and dismisses the view.
func (m *Model) SetForwardContext(alias string, connected bool, active map[string]bool) {
	m.fwdAlias = alias
	m.fwdConnected = connected
	m.fwdActive = active
	// Always sync while the tab is active — no change detection here: a
	// missed detection would leave the view stale until the user navigates
	// away and back. SetHost itself no-ops on an unchanged context, so form
	// state survives and the cost is nil.
	if m.activeTab == TabForwards {
		m.syncForwardsView()
	}
}

// syncForwardsView (re)creates the embedded forwarding view for the host of
// the current forward context, using the live connection state. An empty
// context (no live connection) clears the view.
func (m *Model) syncForwardsView() {
	entry := m.hostByAlias(m.fwdAlias)
	if entry == nil {
		m.forwardsView = nil
		return
	}
	if m.forwardsView == nil {
		view := forwardview.New(*entry, m.fwdConnected, m.fwdActive, m.width, m.height)
		m.forwardsView = &view
		return
	}
	m.forwardsView.SetHost(*entry, m.fwdConnected, m.fwdActive)
}

func (m *Model) hostByAlias(alias string) *sshconfig.HostEntry {
	if alias == "" {
		return nil
	}
	for i := range m.hosts {
		if strings.EqualFold(m.hosts[i].Alias, alias) {
			h := m.hosts[i]
			return &h
		}
	}
	return nil
}

// ForwardsFormOpen reports whether the Port Forwards tab is active and its
// add/edit rule form is currently shown.
func (m Model) ForwardsFormOpen() bool {
	return m.activeTab == TabForwards && m.forwardsView != nil && m.forwardsView.FormOpen()
}

func sameForwardActive(a, b map[string]bool) bool {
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

// SelectedHost returns the currently highlighted HostEntry or nil if none.
func (m Model) SelectedHost() *sshconfig.HostEntry {
	if item, ok := m.hostList.SelectedItem().(HostItem); ok {
		h := item.Host
		return &h
	}
	return nil
}

// SelectedKey returns the currently highlighted SSHKey or nil if none.
func (m Model) SelectedKey() *sshkey.SSHKey {
	if item, ok := m.keyList.SelectedItem().(KeyItem); ok {
		k := item.Key
		return &k
	}
	return nil
}

// SetHostState updates the runtime connection state of a host by alias.
func (m *Model) SetHostState(alias string, state sshconfig.ConnectionState) {
	for i := range m.hosts {
		if strings.EqualFold(m.hosts[i].Alias, alias) {
			m.hosts[i].ConnectionState = state
		}
	}

	items := m.hostList.Items()
	for i, it := range items {
		if hItem, ok := it.(HostItem); ok {
			if strings.EqualFold(hItem.Host.Alias, alias) {
				hItem.Host.ConnectionState = state
				if state != sshconfig.StateReconnecting {
					hItem.ReconnectAttempt = 0
					hItem.ReconnectMax = 0
				} else if info, ok := m.reconnectInfo[strings.ToLower(alias)]; ok {
					hItem.ReconnectAttempt = info[0]
					hItem.ReconnectMax = info[1]
				}
				m.hostList.SetItem(i, hItem)
			}
		}
	}
}

// SetReconnectInfo records the reconnect supervisor progress for a host and
// refreshes its badge ("⟳ reconnecting (N/M)"). attempt/max are ignored for
// hosts not in StateReconnecting.
func (m *Model) SetReconnectInfo(alias string, attempt, max int) {
	if m.reconnectInfo == nil {
		m.reconnectInfo = make(map[string][2]int)
	}
	m.reconnectInfo[strings.ToLower(alias)] = [2]int{attempt, max}
	m.SetHostState(alias, sshconfig.StateReconnecting)
}

// SetHosts replaces all host entries in the model and updates the list.
func (m *Model) SetHosts(hosts []sshconfig.HostEntry) {
	m.hosts = hosts
	items := make([]list.Item, len(hosts))
	for i, h := range hosts {
		item := HostItem{Host: h}
		if info, ok := m.reconnectInfo[strings.ToLower(h.Alias)]; ok && h.ConnectionState == sshconfig.StateReconnecting {
			item.ReconnectAttempt = info[0]
			item.ReconnectMax = info[1]
		}
		if st, ok := m.hostKeyStatus[strings.ToLower(h.Alias)]; ok {
			item.HostKeyStatus = st
		}
		items[i] = item
	}
	m.hostList.SetItems(items)
}

// SetHostKeyStatus records the known/new/changed badge for a host ("" clears
// it) and refreshes its list row.
func (m *Model) SetHostKeyStatus(alias, status string) {
	if m.hostKeyStatus == nil {
		m.hostKeyStatus = make(map[string]string)
	}
	if status == "" {
		delete(m.hostKeyStatus, strings.ToLower(alias))
	} else {
		m.hostKeyStatus[strings.ToLower(alias)] = status
	}
	items := m.hostList.Items()
	for i, it := range items {
		if hItem, ok := it.(HostItem); ok && strings.EqualFold(hItem.Host.Alias, alias) {
			hItem.HostKeyStatus = status
			m.hostList.SetItem(i, hItem)
		}
	}
}

// HostKeyStatus returns the cached known/new/changed status for a host.
func (m Model) HostKeyStatus(alias string) string {
	return m.hostKeyStatus[strings.ToLower(alias)]
}

// OpenHostKeyAcceptDialog shows the first-connect fingerprint dialog for a
// newly probed host key set.
func (m *Model) OpenHostKeyAcceptDialog(host sshconfig.HostEntry, keys []knownhosts.ProbedKey) {
	m.acceptDialog = NewHostKeyAcceptDialog(host, keys)
	m.activeDialog = DialogHostKeyAccept
}

// OpenHostKeyChangedDialog shows the changed-key verification dialog.
func (m *Model) OpenHostKeyChangedDialog(host sshconfig.HostEntry, stored []knownhosts.Entry, key knownhosts.ProbedKey) {
	m.changedDialog = NewHostKeyChangedDialog(host, stored, key)
	m.activeDialog = DialogHostKeyChanged
}

// OpenKnownHostsDialogFor opens the known_hosts entry manager for a host and
// kicks off the async entry load.
func (m *Model) OpenKnownHostsDialogFor(host sshconfig.HostEntry) (Model, tea.Cmd) {
	m.knownHostsDialog = NewKnownHostsDialog(host)
	m.activeDialog = DialogKnownHosts
	return *m, m.LoadKnownHostsCmd(host)
}

// LoadKnownHostsCmd reads all known_hosts entries matching the host (all key
// types, all files) off the UI loop.
func (m Model) LoadKnownHostsCmd(host sshconfig.HostEntry) tea.Cmd {
	files := knownhosts.DefaultFiles(host.KnownHostsFile, host.GlobalKnownHostsFile)
	hostname := host.KnownHostName()
	port := host.Port
	alias := host.Alias
	return func() tea.Msg {
		entries, err := knownhosts.Lookup(hostname, port, files)
		if err != nil {
			log.Printf("[hostlist] known_hosts lookup for %q failed: %v", alias, err)
		}
		return KnownHostsLoadedMsg{
			Host:    sshconfig.HostEntry{Alias: alias},
			Entries: entries,
		}
	}
}

// ScanHostKeyBadgesCmd classifies every configured host against the local
// known_hosts files (known / new; "changed" only surfaces via the connect
// flow or a post-hoc banner) without blocking the UI loop. Hosts with
// StrictHostKeyChecking no/off stay badge-free by user choice.
func (m Model) ScanHostKeyBadgesCmd() tea.Cmd {
	hosts := append([]sshconfig.HostEntry(nil), m.hosts...)
	return func() tea.Msg {
		statuses := make(map[string]string, len(hosts))
		// Parse each distinct file set once per host is fine at this scale,
		// but cache parsed files across hosts to keep reloads cheap.
		cache := map[string][]knownhosts.Entry{}
		for _, h := range hosts {
			shc := strings.ToLower(strings.TrimSpace(h.StrictHostKeyChecking))
			if shc == "no" || shc == "off" {
				continue
			}
			files := knownhosts.DefaultFiles(h.KnownHostsFile, h.GlobalKnownHostsFile)
			var all []knownhosts.Entry
			for _, f := range files {
				if entries, ok := cache[f]; ok {
					all = append(all, entries...)
					continue
				}
				entries, err := knownhosts.ParseFile(f)
				if err != nil && !os.IsNotExist(err) {
					log.Printf("[hostlist] known_hosts scan: %s: %v", f, err)
				}
				cache[f] = entries
				all = append(all, entries...)
			}
			var effective int
			for _, e := range all {
				if e.Ignored || e.IsCA {
					continue
				}
				if knownhosts.MatchesPattern(e, h.KnownHostName(), h.Port) {
					effective++
				}
			}
			if effective > 0 {
				statuses[h.Alias] = "known"
			} else {
				statuses[h.Alias] = "new"
			}
		}
		return HostKeyBadgesScannedMsg{Statuses: statuses}
	}
}

// homeDir resolves the user's home directory for ~-contraction of file paths.
func homeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return os.Getenv("HOME")
}

// SetKeys replaces all SSH key entries in the model and updates the list.
func (m *Model) SetKeys(keys []sshkey.SSHKey) {
	m.keys = keys
	items := make([]list.Item, len(keys))
	for i, k := range keys {
		items[i] = KeyItem{Key: k}
	}
	m.keyList.SetItems(items)
}

// SetSize updates the dimensions of the host and key lists.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.resizeLists()
}

// resizeLists (re)applies the current geometry to the embedded lists. The
// content area receives the full tab height, so every chrome line rendered
// above the list in View (the warnings banner, the Hosts tab's config path
// line) must be subtracted here or the view overflows the terminal and the
// header tab bar scrolls out of sight.
func (m *Model) resizeLists() {
	listH := m.height
	if len(m.warnings) > 0 {
		listH--
	}
	if m.activeTab == TabHosts && m.configPath != "" {
		listH--
	}
	if listH < 4 {
		listH = 4
	}
	m.hostList.SetSize(m.width, listH)
	m.keyList.SetSize(m.width, listH)
	if m.forwardsView != nil {
		m.forwardsView.SetSize(m.width, listH)
	}
}

// SetWarnings updates validation/lint warnings.
func (m *Model) SetWarnings(warnings []sshconfig.ValidationWarning) {
	m.warnings = warnings
	m.SetSize(m.width, m.height)
}

// Hosts returns all configured host entries.
func (m Model) Hosts() []sshconfig.HostEntry {
	return m.hosts
}

// Keys returns all discovered SSH keys.
func (m Model) Keys() []sshkey.SSHKey {
	return m.keys
}

// Warnings returns all current validation warnings.
func (m Model) Warnings() []sshconfig.ValidationWarning {
	return m.warnings
}
