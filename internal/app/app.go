package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/creack/pty"

	"stui/internal/bundle"
	sftpclient "stui/internal/sftp/client"
	"stui/internal/ssh/master"
	"stui/internal/ssh/shell"
	"stui/internal/ssh/socket"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/connecting"
	"stui/internal/ui/helpfooter"
	"stui/internal/ui/hostlist"
	"stui/internal/ui/sessionhub"
	"stui/internal/ui/sftpview"
	"stui/internal/ui/shellrunner"
	"stui/internal/ui/theme"
)

// AppModel is the top-level Bubble Tea model coordinating all stui components.
type AppModel struct {
	Config AppConfig

	// Screen & Dimensions
	ActiveScreen  Screen
	ActiveHost    string
	ActiveTabType ScreenTabType
	Width         int
	Height        int

	// Multi-server sessions
	Sessions     map[string]*ServerSession
	SessionOrder []string

	// Active State (pointers kept for backward compatibility and active focus)
	SelectedHost  *sshconfig.HostEntry
	ActiveSession *master.MasterSession
	SFTPClient    *sftpclient.Client
	SFTPView      sftpview.Model
	SessionHub    sessionhub.Model

	// Sub-models
	HostList   hostlist.Model
	Connecting connecting.Model
	Footer     helpfooter.Model

	// Background Services
	MasterManager *master.Manager
	Bundle        *bundle.Bundle

	// Notifications
	ToastMessage string
	ToastIsError bool
	ToastExpiry  time.Time

	// Connection context. Tracked per host so that starting a connection to
	// one host never cancels another host's live master session (ssh runs
	// under exec.CommandContext tied to this context).
	connectCancels map[string]context.CancelFunc

	connectingHost string

	mu       sync.Mutex
	shutdown bool
}

// tokenScanner watches a raw output stream for a completion token that may be
// split across chunk boundaries (e.g. the STUI_READY echo from ssh's
// LocalCommand arriving on the PTY of a master connection).
type tokenScanner struct {
	token string
	tail  []byte
	fired bool
}

func newTokenScanner(token string) *tokenScanner {
	return &tokenScanner{token: token}
}

// Feed consumes a chunk of output and reports whether the token was observed.
func (s *tokenScanner) Feed(p []byte) bool {
	if s.fired {
		return false
	}
	s.tail = append(s.tail, p...)
	keep := 4 * len(s.token)
	if len(s.tail) > keep {
		s.tail = s.tail[len(s.tail)-keep:]
	}
	if strings.Contains(string(s.tail), s.token) {
		s.fired = true
		return true
	}
	return false
}

// New creates and initializes the root AppModel.
func New(cfg AppConfig) (*AppModel, error) {
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = sshconfig.DefaultConfigPath()
	}

	if cfg.Version == "" {
		cfg.Version = "v0.1.0"
	}

	log.Printf("[app] Initializing stui (configPath=%q, bundlePath=%q, targetHost=%q)", cfg.ConfigPath, cfg.BundlePath, cfg.TargetHost)

	// Resolve OpenSSH Bundle
	var b *bundle.Bundle
	var err error
	if cfg.BundlePath != "" {
		b = bundle.New(cfg.BundlePath)
		if valErr := b.Validate(); valErr == nil {
			log.Printf("[app] Using custom OpenSSH bundle at %s", b.Root())
		} else {
			log.Printf("[app] Configured bundlePath %q invalid (%v), trying bundle.Find()", cfg.BundlePath, valErr)
			foundBundle, findErr := bundle.Find()
			if findErr == nil {
				b = foundBundle
				log.Printf("[app] OpenSSH bundle resolved at: %s", b.Root())
			} else {
				log.Printf("[app] No OpenSSH bundle found (%v), using system PATH fallback", findErr)
				b = nil
			}
		}
	} else {
		b, err = bundle.Find()
		if err != nil {
			log.Printf("[app] No OpenSSH bundle found (%v), using system PATH fallback", err)
			b = nil
		} else {
			log.Printf("[app] OpenSSH bundle resolved at: %s", b.Root())
		}
	}

	// Initialize MasterManager
	mgr := master.NewManager(b)

	// Load Hosts from ~/.ssh/config
	var hosts []sshconfig.HostEntry
	var warnings []sshconfig.ValidationWarning
	if sshCfg, loadErr := sshconfig.LoadConfig(cfg.ConfigPath); loadErr == nil {
		hosts, _ = sshconfig.ListHosts(sshCfg)
		warnings, _ = sshconfig.LintFile(cfg.ConfigPath)
		log.Printf("[app] Loaded %d host entries from %s (%d lint warnings)", len(hosts), cfg.ConfigPath, len(warnings))
	} else {
		log.Printf("[app] Failed to load SSH config from %s: %v", cfg.ConfigPath, loadErr)
	}

	w, h := 80, 24
	footerModel := helpfooter.New(w)
	contentH := h - 2 - footerModel.Height()
	if contentH < 5 {
		contentH = 5
	}

	hlModel := hostlist.New(hosts, cfg.ConfigPath, w, contentH)
	hlModel.SetWarnings(warnings)

	dummyHost := sshconfig.HostEntry{Alias: "stui"}
	connModel := connecting.New(dummyHost, w, contentH)
	hubModel := sessionhub.New(dummyHost, nil, w, contentH)

	app := &AppModel{
		Config:         cfg,
		ActiveScreen:   ScreenHostList,
		Width:          w,
		Height:         h,
		Sessions:       make(map[string]*ServerSession),
		SessionOrder:   nil,
		connectCancels: make(map[string]context.CancelFunc),
		HostList:       hlModel,
		Connecting:     connModel,
		SessionHub:     hubModel,
		Footer:         footerModel,
		MasterManager:  mgr,
		Bundle:         b,
	}

	// If initial TargetHost was requested via CLI, queue it
	if cfg.TargetHost != "" {
		matched := matchHost(hosts, cfg.TargetHost)
		if matched != nil {
			app.SelectedHost = matched
			app.ActiveScreen = ScreenConnecting
			app.Connecting = connecting.New(*matched, w, h-2)
			app.Footer.SetState(helpfooter.ScreenConnecting)
			log.Printf("[app] Target host %q matched in SSH config: %s", cfg.TargetHost, matched.Alias)
		} else {
			log.Printf("[app] Target host %q was NOT found in SSH config %s (discovered %d hosts). Adding host to config...", cfg.TargetHost, cfg.ConfigPath, len(hosts))
			newEntry, addErr := sshconfig.AppendHostToConfig(cfg.ConfigPath, cfg.TargetHost)
			if addErr != nil {
				log.Printf("[app] Failed to append host %q to SSH config: %v", cfg.TargetHost, addErr)
			} else {
				// Reload configuration
				if sshCfg, loadErr := sshconfig.LoadConfig(cfg.ConfigPath); loadErr == nil {
					hosts, _ = sshconfig.ListHosts(sshCfg)
					warnings, _ = sshconfig.LintFile(cfg.ConfigPath)
					app.HostList.SetHosts(hosts)
					app.HostList.SetWarnings(warnings)
				}
				if newEntry != nil {
					if m := matchHost(hosts, newEntry.Alias); m != nil {
						newEntry = m
					}
					app.SelectedHost = newEntry
					app.ActiveScreen = ScreenConnecting
					app.Connecting = connecting.New(*newEntry, w, h-2)
					app.Footer.SetState(helpfooter.ScreenConnecting)
					log.Printf("[app] Added target host %q (%s) to config and queued connection", cfg.TargetHost, newEntry.Alias)
				}
			}
		}
	}

	return app, nil
}

// Init initializes the sub-models and starts background event listeners.
func (m *AppModel) Init() tea.Cmd {
	log.Printf("[app] Program starting, active screen: %v", m.ActiveScreen)
	cmds := []tea.Cmd{
		m.HostList.Init(),
	}

	if m.Config.TargetHost != "" && m.SelectedHost != nil {
		log.Printf("[app] Auto-connecting to target host: %s", m.SelectedHost.Alias)
		m.connectingHost = m.SelectedHost.Alias
		cmds = append(cmds, m.startConnectCmd(*m.SelectedHost))
	}

	return tea.Batch(cmds...)
}

func (m *AppModel) listenSessionStateCmd(session *master.MasterSession) tea.Cmd {
	if session == nil {
		return nil
	}
	return func() tea.Msg {
		update, ok := <-session.StateChan
		if !ok {
			return nil
		}
		return MasterStateMsg{Update: update}
	}
}

// listenShellCmd re-registers the listener for embedded shell events so that
// terminal output and process-exit notifications keep flowing into Update.
func (m *AppModel) listenShellCmd(s *shellrunner.EmbeddedShell) tea.Cmd {
	if s == nil {
		return nil
	}
	return func() tea.Msg {
		return <-s.Events()
	}
}

// listenTerminalEvents re-registers the listener for embedded terminal events
// (connecting-screen terminal or session shells) so output and exit
// notifications keep flowing into Update.
func (m *AppModel) listenTerminalEvents(term *shellrunner.EmbeddedTerminal) tea.Cmd {
	if term == nil {
		return nil
	}
	return func() tea.Msg {
		return <-term.Events()
	}
}

// shellActive reports whether an embedded shell is focused and should receive
// all keyboard input.
func (m *AppModel) shellActive() bool {
	if m.ActiveScreen != ScreenSessionHub || m.ActiveTabType != TabTypeSSHShell {
		return false
	}
	sess, ok := m.Sessions[m.ActiveHost]
	return ok && sess != nil && sess.Shell != nil && !sess.Shell.Exited()
}

// openEmbeddedShell starts (or re-focuses) an in-TUI interactive shell for the
// session and switches the UI to the shell tab.
func (m *AppModel) openEmbeddedShell(sess *ServerSession) tea.Cmd {
	if sess == nil {
		return nil
	}

	if sess.Shell != nil && !sess.Shell.Exited() {
		// Resume the session if it was suspended via F12 detach.
		sess.Shell.Reattach()
		m.setShellActive(sess)
		return m.listenShellCmd(sess.Shell)
	}

	bundlePath := ""
	if m.Bundle != nil {
		bundlePath = m.Bundle.Root()
	}
	term := shell.ResolveTerm(sess.Host.TerminalType())
	s, err := shellrunner.BuildEmbeddedShellFromSession(sess.MasterSession, bundlePath, term, m.Width, m.contentHeight())
	if err != nil {
		log.Printf("[app] Failed to launch embedded shell for %q: %v", sess.Host.Alias, err)
		// Stay on the shell tab (it remains navigable); the hub view is shown
		// since no live shell is attached.
		m.ActiveHost = sess.Host.Alias
		m.ActiveScreen = ScreenSessionHub
		m.ActiveTabType = TabTypeSSHShell
		sess.LastScreen = ScreenSessionHub
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSessionHub)
		return m.setToast(fmt.Sprintf("Failed to launch shell: %v", err), true, 4*time.Second)
	}
	sess.Shell = s
	log.Printf("[app] Embedded shell launched for %q", sess.Host.Alias)
	m.setShellActive(sess)
	return tea.Batch(
		m.setToast(fmt.Sprintf("✓ Shell attached to %s (F12 to detach)", sess.Host.Alias), false, 3*time.Second),
		m.listenShellCmd(s),
	)
}

// setShellActive focuses the shell tab for the given session.
func (m *AppModel) setShellActive(sess *ServerSession) {
	m.ActiveHost = sess.Host.Alias
	m.ActiveScreen = ScreenSessionHub
	m.ActiveTabType = TabTypeSSHShell
	sess.LastScreen = ScreenSessionHub
	m.syncActivePointers()
	m.Footer.SetState(helpfooter.ScreenShell)
}

func (m *AppModel) syncActivePointers() {
	if m.ActiveHost != "" {
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			m.SelectedHost = &sess.Host
			m.ActiveSession = sess.MasterSession
			m.SessionHub = sess.SessionHub
			m.SFTPClient = sess.SFTPClient
			m.SFTPView = sess.SFTPView
			return
		}
	}
	if len(m.Sessions) == 0 {
		m.SelectedHost = nil
		m.ActiveSession = nil
		m.SFTPClient = nil
	}
}

// Tabs returns the full list of navigable screen and server tabs.
func (m *AppModel) Tabs() []ScreenTab {
	tabs := []ScreenTab{
		{
			Index:    1,
			Type:     TabTypeHosts,
			Host:     "",
			Screen:   ScreenHostList,
			Title:    "Hosts",
			IsActive: m.ActiveScreen == ScreenHostList && m.HostList.ActiveTab() == hostlist.TabHosts,
		},
		{
			Index:    2,
			Type:     TabTypeKeys,
			Host:     "",
			Screen:   ScreenHostList,
			Title:    "Keys",
			IsActive: m.ActiveScreen == ScreenHostList && m.HostList.ActiveTab() == hostlist.TabKeys,
		},
	}

	idx := 3
	for _, alias := range m.SessionOrder {
		sess, ok := m.Sessions[alias]
		if !ok || sess == nil {
			continue
		}

		// SSH Session Tab
		tabs = append(tabs, ScreenTab{
			Index:    idx,
			Type:     TabTypeSSHSession,
			Host:     alias,
			Screen:   ScreenSessionHub,
			Title:    fmt.Sprintf("%s (SSH)", alias),
			IsActive: m.ActiveScreen == ScreenSessionHub && m.ActiveHost == alias && (m.ActiveTabType == TabTypeSSHSession || m.ActiveTabType == 0),
		})
		idx++

		// SSH Shell Tab
		tabs = append(tabs, ScreenTab{
			Index:    idx,
			Type:     TabTypeSSHShell,
			Host:     alias,
			Screen:   ScreenSessionHub,
			Title:    fmt.Sprintf("%s (Shell)", alias),
			IsActive: m.ActiveScreen == ScreenSessionHub && m.ActiveHost == alias && m.ActiveTabType == TabTypeSSHShell,
		})
		idx++

		// SFTP Screen Tab
		tabs = append(tabs, ScreenTab{
			Index:    idx,
			Type:     TabTypeSFTP,
			Host:     alias,
			Screen:   ScreenSFTP,
			Title:    fmt.Sprintf("%s (SFTP)", alias),
			IsActive: m.ActiveScreen == ScreenSFTP && m.ActiveHost == alias,
		})
		idx++
	}

	return tabs
}

// SwitchToTab switches the active view directly to the target tab.
func (m *AppModel) SwitchToTab(tab ScreenTab) tea.Cmd {
	m.ActiveTabType = tab.Type
	switch tab.Type {
	case TabTypeHosts:
		m.ActiveScreen = ScreenHostList
		m.HostList.SetActiveTab(hostlist.TabHosts)
		m.Footer.SetState(helpfooter.ScreenHostList)
		return nil

	case TabTypeKeys:
		m.ActiveScreen = ScreenHostList
		m.HostList.SetActiveTab(hostlist.TabKeys)
		m.Footer.SetState(helpfooter.ScreenKeyList)
		return nil

	case TabTypeSSHSession:
		sess, ok := m.Sessions[tab.Host]
		if !ok || sess == nil {
			return nil
		}
		m.ActiveHost = tab.Host
		m.ActiveScreen = ScreenSessionHub
		sess.LastScreen = ScreenSessionHub
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSessionHub)
		return nil

	case TabTypeSSHShell:
		sess, ok := m.Sessions[tab.Host]
		if !ok || sess == nil {
			return nil
		}
		return m.openEmbeddedShell(sess)

	case TabTypeSFTP:
		sess, ok := m.Sessions[tab.Host]
		if !ok || sess == nil {
			return nil
		}
		m.ActiveHost = tab.Host
		sess.LastScreen = ScreenSFTP
		if sess.SFTPClient != nil {
			m.ActiveScreen = ScreenSFTP
			m.syncActivePointers()
			m.Footer.SetState(helpfooter.ScreenSFTP)
			return nil
		}
		// SFTP not initialized yet for this host, launch it
		m.syncActivePointers()
		sockPath := ""
		if sess.MasterSession != nil {
			sockPath = sess.MasterSession.SocketPath
		}
		return m.launchSFTPCmd(tab.Host, sockPath, sess.MasterSession)
	}

	return nil
}

// NextTab cycles to the next screen tab across all servers.
func (m *AppModel) NextTab() tea.Cmd {
	tabs := m.Tabs()
	if len(tabs) <= 1 {
		return nil
	}
	activeIdx := 0
	for i, t := range tabs {
		if t.IsActive {
			activeIdx = i
			break
		}
	}
	nextIdx := (activeIdx + 1) % len(tabs)
	return m.SwitchToTab(tabs[nextIdx])
}

// PrevTab cycles to the previous screen tab across all servers.
func (m *AppModel) PrevTab() tea.Cmd {
	tabs := m.Tabs()
	if len(tabs) <= 1 {
		return nil
	}
	activeIdx := 0
	for i, t := range tabs {
		if t.IsActive {
			activeIdx = i
			break
		}
	}
	prevIdx := (activeIdx - 1 + len(tabs)) % len(tabs)
	return m.SwitchToTab(tabs[prevIdx])
}

func (m *AppModel) removeSession(hostAlias string) {
	if sess, ok := m.Sessions[hostAlias]; ok && sess.Shell != nil {
		log.Printf("[app] Closing embedded shell for host %q during session removal", hostAlias)
		sess.Shell.Close()
		sess.Shell = nil
	}
	delete(m.Sessions, hostAlias)
	var newOrder []string
	for _, a := range m.SessionOrder {
		if a != hostAlias {
			newOrder = append(newOrder, a)
		}
	}
	m.SessionOrder = newOrder

	if m.ActiveHost == hostAlias && m.ActiveScreen != ScreenConnecting {
		// Never navigate away from the connecting screen here: the connecting
		// flow owns navigation while an attempt is in flight, and a StateLost
		// for a different host must not strand the user mid-connect.
		if len(m.SessionOrder) > 0 {
			m.ActiveHost = m.SessionOrder[len(m.SessionOrder)-1]
			sess := m.Sessions[m.ActiveHost]
			targetScreen := sess.LastScreen
			if targetScreen != ScreenSFTP || sess.SFTPClient == nil {
				targetScreen = ScreenSessionHub
			}
			m.ActiveScreen = targetScreen
			m.syncActivePointers()
			if targetScreen == ScreenSFTP {
				m.Footer.SetState(helpfooter.ScreenSFTP)
			} else {
				m.Footer.SetState(helpfooter.ScreenSessionHub)
			}
		} else {
			m.ActiveHost = ""
			m.ActiveScreen = ScreenHostList
			m.syncActivePointers()
			m.Footer.SetState(helpfooter.ScreenHostList)
		}
	}
}

// disconnectAllSessions tears down every live session (SFTP client, embedded
// shell, master connection) so that stui keeps at most one host connection
// active at a time. The master process shutdown runs off the UI loop because
// MasterManager.Stop can block for seconds on a hung ssh. Returns nil when no
// session is active.
func (m *AppModel) disconnectAllSessions() tea.Cmd {
	if len(m.Sessions) == 0 {
		return nil
	}

	aliases := make([]string, 0, len(m.Sessions))
	for alias, sess := range m.Sessions {
		if sess == nil {
			continue
		}
		if sess.SFTPClient != nil {
			_ = sess.SFTPClient.Close()
			sess.SFTPClient = nil
		}
		aliases = append(aliases, alias)
	}
	if len(aliases) == 0 {
		return nil
	}

	for _, alias := range aliases {
		m.HostList.SetHostState(alias, sshconfig.StateDisconnected)
		m.removeSession(alias)
	}
	log.Printf("[app] Single-connection policy: disconnecting existing session(s) %v", aliases)

	mgr := m.MasterManager
	return func() tea.Msg {
		for _, alias := range aliases {
			_ = mgr.Stop(alias)
		}
		return nil
	}
}

func (m *AppModel) syncFooterState() {
	switch m.ActiveScreen {
	case ScreenHostList:
		if m.HostList.ActiveTab() == hostlist.TabKeys {
			m.Footer.SetState(helpfooter.ScreenKeyList)
		} else {
			m.Footer.SetState(helpfooter.ScreenHostList)
		}
	case ScreenConnecting:
		m.Footer.SetState(helpfooter.ScreenConnecting)
	case ScreenSessionHub:
		if m.shellActive() {
			m.Footer.SetState(helpfooter.ScreenShell)
			return
		}
		m.Footer.SetState(helpfooter.ScreenSessionHub)
	case ScreenSFTP:
		m.Footer.SetState(helpfooter.ScreenSFTP)
	}
}

func (m *AppModel) contentHeight() int {
	m.syncFooterState()
	footerH := m.Footer.Height()
	if footerH < 1 {
		footerH = 1
	}
	h := m.Height - 1 - footerH // 1 line for header (tab bar), footerH lines for footer
	if h < 5 {
		return 5
	}
	return h
}

func (m *AppModel) updateLayoutSizes() {
	contentH := m.contentHeight()
	m.HostList.SetSize(m.Width, contentH)
	m.Connecting.SetSize(m.Width, contentH)
	m.SessionHub.SetSize(m.Width, contentH)
	m.SFTPView, _ = m.SFTPView.Update(tea.WindowSizeMsg{Width: m.Width, Height: contentH})
	for _, sess := range m.Sessions {
		sess.SessionHub.SetSize(m.Width, contentH)
		sess.SFTPView, _ = sess.SFTPView.Update(tea.WindowSizeMsg{Width: m.Width, Height: contentH})
		if sess.Shell != nil && !sess.Shell.Exited() {
			sess.Shell.Resize(m.Width, contentH)
		}
	}
}

func (m *AppModel) setToast(msg string, isErr bool, timeout time.Duration) tea.Cmd {
	m.ToastMessage = msg
	m.ToastIsError = isErr
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	m.ToastExpiry = time.Now().Add(timeout)
	return tea.Tick(timeout, func(t time.Time) tea.Msg {
		return ClearToastMsg{}
	})
}

// connectTerminalSize computes the terminal viewport for the connecting screen,
// mirroring connecting.terminalArea (border + padding aware). It must use the
// content height (like the connecting view does), not the full window height,
// or the PTY size and the rendered terminal disagree and output wraps badly.
func (m *AppModel) connectTerminalSize() (cols, rows int) {
	cols = m.Width - 4
	if cols < 20 {
		cols = 20
	}
	rows = m.contentHeight() - 8
	if rows < 3 {
		rows = 3
	}
	return cols, rows
}

// startConnectCmd spawns the OpenSSH master process attached to a PTY so all
// interactive prompts (passwords, security key touches, host key fingerprints)
// surface in the connecting screen's terminal view. It returns a
// TerminalReadyMsg carrying the terminal, or ConnectionFailedMsg on startup
// errors. Readiness and completion are then tracked through the session's
// StateChan via MasterStateMsg.
func (m *AppModel) startConnectCmd(host sshconfig.HostEntry) tea.Cmd {
	cols, rows := m.connectTerminalSize()
	return func() tea.Msg {
		log.Printf("[app] Initiating master connection to %q (HostName=%s, User=%s, Port=%d)", host.Alias, host.HostName, host.User, host.Port)
		m.mu.Lock()
		// Only cancel a previous attempt for the SAME host. Cancelling a
		// shared context here would kill any other host's live master
		// session, since ssh runs under exec.CommandContext bound to it.
		if prevCancel, ok := m.connectCancels[host.Alias]; ok {
			prevCancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.connectCancels[host.Alias] = cancel
		m.mu.Unlock()

		// Attach the master ssh process to a fresh PTY. With a controlling
		// terminal OpenSSH prompts natively on its stdio, so yubikey touches,
		// password entry and host key fingerprint questions all work without
		// any special dialog plumbing.
		// pty.Open returns the master first and the slave second: the ssh
		// child owns the slave (proper line discipline), the terminal view
		// keeps the master.
		ptmx, pts, err := pty.Open()
		if err != nil {
			log.Printf("[app] Failed to open PTY for master connection to %q: %v", host.Alias, err)
			return connecting.ConnectionFailedMsg{
				Host: host.Alias,
				Err:  fmt.Errorf("failed to open PTY: %w", err),
			}
		}
		_ = pty.Setsize(pts, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})

		var opts []master.Option
		if m.Config.ConfigPath != "" {
			opts = append(opts, master.WithConfigFile(m.Config.ConfigPath))
		}
		if m.Bundle != nil {
			opts = append(opts, master.WithBundle(m.Bundle))
		}
		opts = append(opts, master.WithCmdHook(func(cmd *exec.Cmd) {
			cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
			// Make ssh a session leader with the PTY slave as controlling
			// terminal so prompts, echo and Ctrl+C→SIGINT behave natively.
			// The slave is passed via ExtraFiles; SysProcAttr.Ctty is an
			// index into that list.
			if cmd.SysProcAttr == nil {
				cmd.SysProcAttr = &syscall.SysProcAttr{}
			}
			cmd.SysProcAttr.Setsid = true
			cmd.SysProcAttr.Setctty = true
			cmd.SysProcAttr.Ctty = 0
			cmd.ExtraFiles = append(cmd.ExtraFiles, pts)
		}))

		session, err := m.MasterManager.GetOrCreateSession(host.Alias, opts...)
		if err != nil {
			log.Printf("[app] Error creating master session for %q: %v", host.Alias, err)
			_ = pts.Close()
			_ = ptmx.Close()
			return connecting.ConnectionFailedMsg{
				Host: host.Alias,
				Err:  err,
			}
		}

		m.mu.Lock()
		m.ActiveSession = session
		m.mu.Unlock()

		// Start session in background
		if err := session.Start(ctx, nil); err != nil {
			log.Printf("[app] Error starting master session for %q: %v", host.Alias, err)
			_ = pts.Close()
			_ = ptmx.Close()
			return connecting.ConnectionFailedMsg{
				Host: host.Alias,
				Err:  err,
			}
		}
		// The child holds its own descriptor; drop the parent's copy so the
		// PTY only tears down through the master fd.
		_ = pts.Close()

		term := shellrunner.NewAttachedTerminal(ptmx, host.Alias, cols, rows)
		scanner := newTokenScanner("STUI_READY")
		term.SetOutputObserver(func(chunk []byte) {
			if scanner.Feed(chunk) {
				// The built-in output watcher is disabled in PTY mode; relay
				// readiness directly when LocalCommand's echo shows up.
				session.MarkReady()
			}
		})

		return connecting.TerminalReadyMsg{Host: host.Alias, Term: term}
	}
}

// leaveConnectingScreen navigates away from the connecting screen once a
// connection attempt has ended (cancelled, failed, or hung up). It prefers
// the session hub when other sessions are alive, otherwise the host list.
func (m *AppModel) leaveConnectingScreen() {
	if len(m.SessionOrder) > 0 {
		m.ActiveHost = m.SessionOrder[len(m.SessionOrder)-1]
		m.ActiveScreen = ScreenSessionHub
		m.Footer.SetState(helpfooter.ScreenSessionHub)
	} else {
		m.ActiveHost = ""
		m.ActiveScreen = ScreenHostList
		m.Footer.SetState(helpfooter.ScreenHostList)
	}
	m.syncActivePointers()
}

func (m *AppModel) isModalActive() bool {
	if m.ActiveScreen == ScreenHostList && m.HostList.IsDialogOpen() {
		return true
	}
	if m.ActiveScreen == ScreenSFTP {
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			return sess.SFTPView.IsModalOpen()
		}
		return m.SFTPView.IsModalOpen()
	}
	return false
}

// syncHostStates reconciles the host list badges with the live session table
// so they can never drift from reality: a host is Connected exactly when it
// has an entry in m.Sessions, regardless of which code path last touched the
// badge (config reloads, error banners, stale state updates, ...). Hosts in
// the transient StateLost state keep their badge until they reconnect.
func (m *AppModel) syncHostStates() {
	for _, h := range m.HostList.Hosts() {
		if h.ConnectionState == sshconfig.StateLost {
			continue
		}
		desired := sshconfig.StateDisconnected
		if _, ok := m.Sessions[h.Alias]; ok {
			desired = sshconfig.StateConnected
		}
		if h.ConnectionState != desired {
			log.Printf("[app] syncHostStates: reconciling badge for %q: %v -> %v", h.Alias, h.ConnectionState, desired)
			m.HostList.SetHostState(h.Alias, desired)
		}
	}
}

// Update handles top-level routing of messages across screens.
func (m *AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	app := model.(*AppModel)
	app.syncHostStates()
	return app, cmd
}

func (m *AppModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width = msg.Width
		m.Height = msg.Height
		m.Footer.SetWidth(msg.Width)
		m.updateLayoutSizes()
		m.HostList.SetHosts(m.HostList.Hosts())
		m.syncActivePointers()

	case SetToastMsg:
		cmds = append(cmds, m.setToast(msg.Message, msg.IsError, msg.Timeout))

	case ClearToastMsg:
		if time.Now().After(m.ToastExpiry) {
			m.ToastMessage = ""
		}

	case MasterStateMsg:
		hostAlias := msg.Update.Host
		log.Printf("[app] MasterStateMsg: host=%q state=%v err=%v", hostAlias, msg.Update.State, msg.Update.Err)
		if msg.Update.State == master.StateConnected {
			// Single-connection policy (defense in depth): if a session for a
			// different host somehow came up while another is live, drop the
			// older one so exactly one connection remains.
			if _, isCurrent := m.Sessions[hostAlias]; !isCurrent && len(m.Sessions) > 0 {
				if cmd := m.disconnectAllSessions(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			m.HostList.SetHostState(hostAlias, sshconfig.StateConnected)

			// Find host entry
			var hostEntry sshconfig.HostEntry
			found := false
			for _, h := range m.HostList.Hosts() {
				if h.Alias == hostAlias {
					hostEntry = h
					found = true
					break
				}
			}
			if !found && m.SelectedHost != nil && m.SelectedHost.Alias == hostAlias {
				hostEntry = *m.SelectedHost
				found = true
			}
			if !found {
				hostEntry = sshconfig.HostEntry{Alias: hostAlias}
			}

			session, _ := m.MasterManager.GetSession(hostAlias)
			contentH := m.contentHeight()
			hub := sessionhub.New(hostEntry, session, m.Width, contentH)
			sess := &ServerSession{
				Host:          hostEntry,
				MasterSession: session,
				SessionHub:    hub,
				LastScreen:    ScreenSessionHub,
			}
			m.Sessions[hostAlias] = sess
			hasAlias := false
			for _, a := range m.SessionOrder {
				if a == hostAlias {
					hasAlias = true
					break
				}
			}
			if !hasAlias {
				m.SessionOrder = append(m.SessionOrder, hostAlias)
			}

			m.ActiveHost = hostAlias
			m.ActiveScreen = ScreenSessionHub
			m.ActiveTabType = TabTypeSSHSession
			m.syncActivePointers()
			m.Footer.SetState(helpfooter.ScreenSessionHub)
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Connected to %s", hostAlias), false, 3*time.Second))
			if session != nil {
				cmds = append(cmds, m.listenSessionStateCmd(session))
			}
		} else if msg.Update.State == master.StateLost || msg.Update.State == master.StateDisconnected {
			m.HostList.SetHostState(hostAlias, sshconfig.StateDisconnected)
			if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
				if sess.SFTPClient != nil {
					_ = sess.SFTPClient.Close()
					sess.SFTPClient = nil
				}
			}
			// If the session was already removed (e.g. a deliberate disconnect
			// as part of the single-connection policy), the late state event is
			// just teardown noise — no user-facing error.
			_, wasTracked := m.Sessions[hostAlias]
			m.removeSession(hostAlias)
			if m.ActiveScreen == ScreenConnecting && m.connectingHost == hostAlias {
				errMsg := "Connection dropped"
				if msg.Update.Err != nil {
					errMsg = msg.Update.Err.Error()
				}
				// The attempt is over: leave the connecting screen instead of
				// stranding the user on a dead spinner with no way out.
				m.leaveConnectingScreen()
				cmds = append(cmds, m.setToast(fmt.Sprintf("Connection failed: %s", errMsg), true, 5*time.Second))
			} else if wasTracked {
				cmds = append(cmds, m.setToast(fmt.Sprintf("Connection lost to %s", hostAlias), true, 5*time.Second))
			}
		} else {
			// Intermediate states (e.g. Connecting): keep the state listener
			// chain alive, otherwise the following StateConnected would never
			// be consumed and the app would hang on the connecting screen.
			if session, ok := m.MasterManager.GetSession(hostAlias); ok {
				cmds = append(cmds, m.listenSessionStateCmd(session))
			}
		}

	case connecting.ConnectionFailedMsg:
		// connectToHostCmd failed before the master process even started
		// (bad ssh binary, session creation error, ...). Without this the
		// message was silently dropped and the connecting screen spun forever.
		log.Printf("[app] Connection to %q failed to start: %v", msg.Host, msg.Err)
		m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
		errMsg := "connection failed"
		if msg.Err != nil {
			errMsg = msg.Err.Error()
		}
		if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host {
			m.leaveConnectingScreen()
		}
		cmds = append(cmds, m.setToast(fmt.Sprintf("Connection failed: %s", errMsg), true, 5*time.Second))

	case connecting.TerminalReadyMsg:
		log.Printf("[app] Terminal attached for in-flight connection to %q", msg.Host)
		if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host {
			m.Connecting.SetTerminal(msg.Term)
			cmds = append(cmds, m.listenTerminalEvents(msg.Term))
			if session, ok := m.MasterManager.GetSession(msg.Host); ok {
				cmds = append(cmds, m.listenSessionStateCmd(session))
			}
		}

	case hostlist.ConnectMsg:
		log.Printf("[app] User selected host to connect: %s", msg.Host.Alias)
		// An attempt for this host is already in flight: stay on the
		// connecting screen instead of restarting it. Restarting would
		// cancel the in-progress ssh and fail with ErrAlreadyRunning.
		if m.ActiveScreen == ScreenConnecting && m.connectingHost == msg.Host.Alias {
			return m, nil
		}
		// If host is already connected, switch to its active screen directly
		if sess, ok := m.Sessions[msg.Host.Alias]; ok && sess != nil {
			m.ActiveHost = msg.Host.Alias
			targetScreen := sess.LastScreen
			if targetScreen != ScreenSFTP || sess.SFTPClient == nil {
				targetScreen = ScreenSessionHub
			}
			m.ActiveScreen = targetScreen
			m.syncActivePointers()
			if targetScreen == ScreenSFTP {
				m.Footer.SetState(helpfooter.ScreenSFTP)
			} else {
				m.Footer.SetState(helpfooter.ScreenSessionHub)
			}
			cmds = append(cmds, m.setToast(fmt.Sprintf("Switched to active session for %s", msg.Host.Alias), false, 2*time.Second))
			return m, tea.Batch(cmds...)
		}

		// Single-connection policy: stui keeps at most one live session. If
		// the user picks a different host from the list, tear the existing
		// connection down before starting the new attempt.
		if cmd := m.disconnectAllSessions(); cmd != nil {
			cmds = append(cmds, cmd)
		}

		m.SelectedHost = &msg.Host
		m.connectingHost = msg.Host.Alias
		m.ActiveScreen = ScreenConnecting
		m.Connecting = connecting.New(msg.Host, m.Width, m.contentHeight())
		m.Footer.SetState(helpfooter.ScreenConnecting)
		cmds = append(cmds, m.Connecting.Init(), m.startConnectCmd(msg.Host))

	case hostlist.SaveHostMsg:
		log.Printf("[app] Saving host entry %q (original=%q)", msg.Host.Alias, msg.OriginalAlias)
		saved, err := sshconfig.SaveHostEntry(m.Config.ConfigPath, msg.Host, msg.OriginalAlias)
		if err != nil {
			log.Printf("[app] Error saving host %q: %v", msg.Host.Alias, err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to save host: %v", err), true, 4*time.Second))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Host %q saved", saved.Alias), false, 3*time.Second))
			cmds = append(cmds, m.HostList.ReloadCmd())
		}

	case hostlist.AssignIdentityMsg:
		log.Printf("[app] Assigning identity %q to host %q", msg.IdentityPath, msg.Alias)
		var err error
		if msg.IdentityPath == "" {
			cfg, loadErr := sshconfig.LoadConfig(m.Config.ConfigPath)
			if loadErr != nil {
				err = loadErr
			} else if h, _ := sshconfig.FindHost(cfg, msg.Alias); h != nil {
				h.IdentityFiles = nil
				_, err = sshconfig.SaveHostEntry(m.Config.ConfigPath, *h, msg.Alias)
			}
		} else {
			err = sshconfig.AssignIdentityToHost(m.Config.ConfigPath, msg.Alias, msg.IdentityPath)
		}
		if err != nil {
			log.Printf("[app] Error assigning identity to host %q: %v", msg.Alias, err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to assign identity: %v", err), true, 4*time.Second))
		} else {
			if msg.IdentityPath == "" {
				cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Cleared identity file for %s", msg.Alias), false, 3*time.Second))
			} else {
				cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Assigned %s to %s", msg.IdentityPath, msg.Alias), false, 3*time.Second))
			}
			cmds = append(cmds, m.HostList.ReloadCmd())
		}

	case hostlist.DeleteHostMsg:
		log.Printf("[app] Deleting host entry %q", msg.Alias)
		err := sshconfig.DeleteHostEntry(m.Config.ConfigPath, msg.Alias)
		if err != nil {
			log.Printf("[app] Error deleting host %q: %v", msg.Alias, err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to delete host: %v", err), true, 4*time.Second))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Host %q deleted", msg.Alias), false, 3*time.Second))
			cmds = append(cmds, m.HostList.ReloadCmd())
		}

	case hostlist.GenerateKeyMsg:
		log.Printf("[app] Generating SSH key (type=%s, file=%s)", msg.Options.Type, msg.Options.Filename)
		bundleRoot := ""
		if m.Bundle != nil {
			bundleRoot = m.Bundle.Root()
		}

		// Security key (-sk) generation requires an interactive terminal: the
		// security key needs a physical touch and possibly PIN entry. Hand the
		// TTY over to ssh-keygen and return to the TUI when it exits.
		if sshkey.IsFIDOKeyType(msg.Options.Type) {
			cmd, buildErr := sshkey.BuildKeyGenShellCmd(msg.Options, bundleRoot)
			if buildErr != nil {
				log.Printf("[app] Error building interactive keygen command: %v", buildErr)
				cmds = append(cmds, m.setToast(fmt.Sprintf("Key generation failed: %v", buildErr), true, 5*time.Second))
			} else {
				return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
					return KeyGenFinishedMsg{Err: err, Options: msg.Options}
				})
			}
			break
		}

		key, err := sshkey.GenerateKey(msg.Options, bundleRoot)
		if err != nil {
			log.Printf("[app] Error generating key: %v", err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Key generation failed: %v", err), true, 5*time.Second))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Generated %s key: %s", key.ShortType, key.Path), false, 4*time.Second))
			cmds = append(cmds, m.HostList.ReloadKeysCmd())
		}

	case hostlist.ImportYubiKeyMsg:
		log.Printf("[app] Importing SSH keys from YubiKey in shell (mode=%s, targetDir=%s)", msg.Options.Mode, msg.Options.TargetDir)
		bundleRoot := ""
		if m.Bundle != nil {
			bundleRoot = m.Bundle.Root()
		}
		cmd, err := sshkey.BuildImportYubiKeyShellCmd(msg.Options, bundleRoot)
		if err != nil {
			log.Printf("[app] Error building YubiKey import shell command: %v", err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to launch import shell: %v", err), true, 5*time.Second))
		} else {
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
				return ImportYubiKeyFinishedMsg{Err: err}
			})
		}

	case ImportYubiKeyFinishedMsg:
		log.Printf("[app] YubiKey import shell finished (err=%v)", msg.Err)
		cmds = append(cmds, m.HostList.ReloadKeysCmd())
		if msg.Err != nil {
			cmds = append(cmds, m.setToast(fmt.Sprintf("YubiKey import finished: %v", msg.Err), true, 4*time.Second))
		} else {
			cmds = append(cmds, m.setToast("✓ YubiKey import finished", false, 4*time.Second))
		}

	case KeyGenFinishedMsg:
		log.Printf("[app] Interactive security key generation finished (err=%v)", msg.Err)
		cmds = append(cmds, m.HostList.ReloadKeysCmd())
		if msg.Err != nil {
			cmds = append(cmds, m.setToast(fmt.Sprintf("Security key generation failed: %v", msg.Err), true, 5*time.Second))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Generated %s key: %s", sshkey.FormatShortType(msg.Options.Type), msg.Options.Filename), false, 4*time.Second))
		}

	case hostlist.DeleteKeyMsg:
		log.Printf("[app] Deleting SSH key %q", msg.Path)
		err := sshkey.DeleteKey(msg.Path)
		if err != nil {
			log.Printf("[app] Error deleting key %q: %v", msg.Path, err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to delete key: %v", err), true, 4*time.Second))
		} else {
			cmds = append(cmds, m.setToast("✓ Key deleted", false, 3*time.Second))
			cmds = append(cmds, m.HostList.ReloadKeysCmd())
		}

	case hostlist.CopyPublicKeyMsg:
		log.Printf("[app] Copying public key to clipboard for %q", msg.Key.Path)
		pubKeyStr := sshkey.GetPublicKeyForInsertion(msg.Key)
		if pubKeyStr == "" {
			cmds = append(cmds, m.setToast("No public key found for key", true, 3*time.Second))
		} else {
			err := sshkey.CopyToClipboard(pubKeyStr)
			if err != nil {
				log.Printf("[app] Error copying public key to clipboard: %v", err)
				cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to copy public key: %v", err), true, 4*time.Second))
			} else {
				cmds = append(cmds, m.setToast(fmt.Sprintf("✓ Copied %s public key to clipboard", msg.Key.ShortType), false, 3*time.Second))
			}
		}

	case hostlist.LoadKeyToAgentMsg:
		log.Printf("[app] Loading SSH key %q to agent", msg.Path)
		bundleRoot := ""
		if m.Bundle != nil {
			bundleRoot = m.Bundle.Root()
		}
		err := sshkey.AddKeyToAgent(msg.Path, bundleRoot)
		if err != nil {
			log.Printf("[app] Error loading key to agent: %v", err)
			cmds = append(cmds, m.setToast(fmt.Sprintf("ssh-add error: %v", err), true, 4*time.Second))
		} else {
			cmds = append(cmds, m.setToast("✓ Key loaded into ssh-agent", false, 3*time.Second))
			cmds = append(cmds, m.HostList.ReloadKeysCmd())
		}

	case connecting.CancelConnectMsg:
		log.Printf("[app] User canceled connecting to host: %s", msg.Host)
		m.mu.Lock()
		if cancel, ok := m.connectCancels[msg.Host]; ok {
			// Cancelling the context kills the ssh process via
			// exec.CommandContext; this never blocks.
			cancel()
			delete(m.connectCancels, msg.Host)
		}
		m.mu.Unlock()

		// MasterManager.Stop waits for process termination and can block for
		// seconds on a hung ssh; run it off the UI loop so esc/q feels instant.
		if msg.Host != "" {
			mgr := m.MasterManager
			host := msg.Host
			cmds = append(cmds, func() tea.Msg {
				_ = mgr.Stop(host)
				return nil
			})
		}

		m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
		m.leaveConnectingScreen()
		cmds = append(cmds, m.setToast("Connection cancelled", false, 2*time.Second))

	case sessionhub.OpenShellMsg:
		log.Printf("[app] Opening embedded shell for host %q (socket=%s)", msg.Host, msg.SocketPath)
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
			return m, m.openEmbeddedShell(sess)
		}
		return m, nil

	case shellrunner.TerminalOutputMsg:
		// Terminal content changed; the next View render picks it up.
		cmds = append(cmds, m.listenTerminalEvents(msg.Term))

	case shellrunner.TerminalExitedMsg:
		log.Printf("[app] Embedded shell finished for host %q (detached=%v, err=%v)", msg.Host, msg.Detached, msg.Err)
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil && sess.Shell == msg.Shell {
			sess.Shell = nil
		}
		if m.ActiveHost == msg.Host && m.ActiveTabType == TabTypeSSHShell {
			m.ActiveTabType = TabTypeSSHSession
			m.Footer.SetState(helpfooter.ScreenSessionHub)
		}
		if msg.Detached {
			cmds = append(cmds, m.setToast(fmt.Sprintf("Detached from shell on %s", msg.Host), false, 2*time.Second))
		} else {
			bundlePath := ""
			if m.ActiveSession != nil && m.ActiveSession.Bundle() != nil {
				bundlePath = m.ActiveSession.Bundle().Root()
			} else if m.Bundle != nil {
				bundlePath = m.Bundle.Root()
			}
			checkCmd := shellrunner.HandleShellFinished(
				shellrunner.ShellFinishedMsg{Host: msg.Host, Err: msg.Err},
				m.ActiveSession, bundlePath,
			)
			if checkCmd != nil {
				cmds = append(cmds, checkCmd)
			}
		}

	case shellrunner.ShellFinishedMsg:
		log.Printf("[app] Interactive shell finished for host %q (err=%v)", msg.Host, msg.Err)
		m.ActiveTabType = TabTypeSSHSession
		bundlePath := ""
		if m.ActiveSession != nil && m.ActiveSession.Bundle() != nil {
			bundlePath = m.ActiveSession.Bundle().Root()
		} else if m.Bundle != nil {
			bundlePath = m.Bundle.Root()
		}
		if checkCmd := shellrunner.HandleShellFinished(msg, m.ActiveSession, bundlePath); checkCmd != nil {
			cmds = append(cmds, checkCmd)
		}

	case shellrunner.ShellDropDetectedMsg:
		log.Printf("[app] Drop detected after shell exit for host %q: %v", msg.Host, msg.Err)
		m.HostList.SetHostState(msg.Host, sshconfig.StateLost)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Master connection to %s dropped", msg.Host), true, 5*time.Second))

	case sessionhub.LaunchSFTPMsg:
		log.Printf("[app] Launching/Switching SFTP session for host %q (socket=%s)", msg.Host, msg.SocketPath)
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
			m.ActiveHost = msg.Host
			sess.LastScreen = ScreenSFTP
			if sess.SFTPClient != nil {
				m.ActiveScreen = ScreenSFTP
				m.syncActivePointers()
				m.Footer.SetState(helpfooter.ScreenSFTP)
				return m, nil
			}
		}
		cmds = append(cmds, m.launchSFTPCmd(msg.Host, msg.SocketPath, msg.Session))

	case sftpview.SwitchToSSHPaneMsg:
		hostAlias := msg.Host
		if hostAlias == "" {
			hostAlias = m.ActiveHost
		}
		log.Printf("[app] Switching to SSH session pane from SFTP for host %q", hostAlias)
		m.ActiveHost = hostAlias
		m.ActiveScreen = ScreenSessionHub
		m.ActiveTabType = TabTypeSSHSession
		if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
			sess.LastScreen = ScreenSessionHub
		}
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSessionHub)

	case sftpview.OpenShellFromSFTPMsg:
		hostAlias := msg.Host
		if hostAlias == "" {
			hostAlias = m.ActiveHost
		}
		log.Printf("[app] Opening embedded shell directly from SFTP pane for host %q", hostAlias)
		if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
			return m, m.openEmbeddedShell(sess)
		}
		return m, nil

	case SFTPClientReadyMsg:
		log.Printf("[app] SFTP client ready for host %q", msg.Host)
		sess, ok := m.Sessions[msg.Host]
		if !ok || sess == nil {
			sess = &ServerSession{
				Host:       sshconfig.HostEntry{Alias: msg.Host},
				LastScreen: ScreenSFTP,
			}
			m.Sessions[msg.Host] = sess
			hasHost := false
			for _, a := range m.SessionOrder {
				if a == msg.Host {
					hasHost = true
					break
				}
			}
			if !hasHost {
				m.SessionOrder = append(m.SessionOrder, msg.Host)
			}
		}
		sess.SFTPClient = msg.Client
		sess.SFTPView = sftpview.New(msg.Client.Client, msg.Host, "", "", m.Width, m.contentHeight())
		sess.HasSFTP = true
		sess.LastScreen = ScreenSFTP

		m.ActiveHost = msg.Host
		m.ActiveScreen = ScreenSFTP
		m.ActiveTabType = TabTypeSFTP
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSFTP)
		cmds = append(cmds, sess.SFTPView.Init())

	case SFTPClientErrorMsg:
		log.Printf("[app] SFTP client error for host %q: %v", msg.Host, msg.Err)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Failed to launch SFTP: %v", msg.Err), true, 5*time.Second))

	case sftpview.CloseSFTPMsg:
		hostAlias := msg.Host
		if hostAlias == "" {
			hostAlias = m.ActiveHost
		}
		log.Printf("[app] Closing SFTP view for host %q", hostAlias)
		if sess, ok := m.Sessions[hostAlias]; ok && sess != nil {
			if sess.SFTPClient != nil {
				_ = sess.SFTPClient.Close()
				sess.SFTPClient = nil
			}
			sess.HasSFTP = false
			sess.LastScreen = ScreenSessionHub
		}
		m.ActiveScreen = ScreenSessionHub
		m.ActiveTabType = TabTypeSSHSession
		m.syncActivePointers()
		m.Footer.SetState(helpfooter.ScreenSessionHub)

	case sessionhub.DisconnectMsg:
		log.Printf("[app] Disconnecting from host %q", msg.Host)
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
			if sess.SFTPClient != nil {
				_ = sess.SFTPClient.Close()
				sess.SFTPClient = nil
			}
		}
		_ = m.MasterManager.Stop(msg.Host)
		m.HostList.SetHostState(msg.Host, sshconfig.StateDisconnected)
		m.removeSession(msg.Host)
		cmds = append(cmds, m.setToast(fmt.Sprintf("Disconnected from %s", msg.Host), false, 3*time.Second))

	case sessionhub.BackToHostListMsg:
		log.Printf("[app] Returning to host list view")
		m.ActiveScreen = ScreenHostList
		m.Footer.SetState(helpfooter.ScreenHostList)

	case NextScreenMsg, sessionhub.NextScreenMsg, sftpview.NextScreenMsg:
		return m, m.NextTab()

	case PrevScreenMsg, sessionhub.PrevScreenMsg, sftpview.PrevScreenMsg:
		return m, m.PrevTab()

	case SwitchToTabMsg:
		tabs := m.Tabs()
		for _, t := range tabs {
			if t.Index == msg.Index {
				return m, m.SwitchToTab(t)
			}
		}
		if msg.Index >= 0 && msg.Index < len(tabs) {
			return m, m.SwitchToTab(tabs[msg.Index])
		}

	case SwitchToHostScreenMsg:
		if msg.Screen == ScreenHostList {
			m.ActiveScreen = ScreenHostList
			m.Footer.SetState(helpfooter.ScreenHostList)
			return m, nil
		}
		if sess, ok := m.Sessions[msg.Host]; ok && sess != nil {
			m.ActiveHost = msg.Host
			m.ActiveScreen = msg.Screen
			sess.LastScreen = msg.Screen
			m.syncActivePointers()
			if msg.Screen == ScreenSFTP {
				m.Footer.SetState(helpfooter.ScreenSFTP)
			} else {
				m.Footer.SetState(helpfooter.ScreenSessionHub)
			}
		}

	case tea.KeyMsg:
		// When an embedded shell is focused, route all keys to the PTY.
		// F12 detaches the shell (leaving the SSH master connection alive).
		if m.shellActive() {
			sess := m.Sessions[m.ActiveHost]
			if msg.String() == "f12" {
				log.Printf("[app] F12 pressed: suspending embedded shell for host %q", m.ActiveHost)
				sess.Shell.Detach()
				// Jump straight to this host's SSH session tab (the one shown
				// as tab 3 in the header). The shell keeps running in the
				// background; re-entering the shell tab resumes it.
				for _, t := range m.Tabs() {
					if t.Type == TabTypeSSHSession && t.Host == m.ActiveHost {
						cmd := m.setToast(fmt.Sprintf("Detached from shell on %s — session kept alive", sess.Host.Alias), false, 3*time.Second)
						return m, tea.Batch(cmd, m.SwitchToTab(t))
					}
				}
				return m, m.setToast(fmt.Sprintf("Detached from shell on %s — session kept alive", sess.Host.Alias), false, 3*time.Second)
			}
			if b := shellrunner.KeyToBytes(msg); len(b) > 0 {
				sess.Shell.WriteInput(b)
			}
			return m, m.listenShellCmd(sess.Shell)
		}

		switch msg.String() {
		case "ctrl+c":
			_ = m.Shutdown()
			return m, tea.Quit

		case "q":
			if m.ActiveScreen == ScreenHostList && !m.HostList.IsDialogOpen() {
				_ = m.Shutdown()
				return m, tea.Quit
			}

		case "?", "h", "H":
			if (m.ActiveScreen == ScreenHostList && !m.HostList.IsDialogOpen() && !m.HostList.IsFiltering()) || m.ActiveScreen == ScreenSessionHub {
				m.Footer.ToggleShowAll()
				m.updateLayoutSizes()
				return m, nil
			}

		case "1", "2", "3", "4", "5", "6", "7", "8", "9":
			// Direct tab navigation by number (e.g. '1' -> Hosts, '5' -> SFTP).
			if !m.isModalActive() && (m.ActiveScreen != ScreenHostList || !m.HostList.IsFiltering()) {
				tabNum := int(msg.Runes[0] - '0')
				tabs := m.Tabs()
				for _, t := range tabs {
					if t.Index == tabNum {
						return m, m.SwitchToTab(t)
					}
				}
			}
		}
	}

	// Screen-specific message delegation
	switch m.ActiveScreen {
	case ScreenHostList:
		var cmd tea.Cmd
		if _, ok := msg.(tea.WindowSizeMsg); ok {
			m.HostList, cmd = m.HostList.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
		} else {
			m.HostList, cmd = m.HostList.Update(msg)
		}
		if cmd != nil {
			cmds = append(cmds, cmd)
		}

	case ScreenConnecting:
		var cmd tea.Cmd
		if _, ok := msg.(tea.WindowSizeMsg); ok {
			m.Connecting, cmd = m.Connecting.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
		} else {
			m.Connecting, cmd = m.Connecting.Update(msg)
		}
		if cmd != nil {
			cmds = append(cmds, cmd)
		}

	case ScreenSessionHub:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			var cmd tea.Cmd
			if _, ok := msg.(tea.WindowSizeMsg); ok {
				sess.SessionHub, cmd = sess.SessionHub.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
			} else {
				sess.SessionHub, cmd = sess.SessionHub.Update(msg)
			}
			m.SessionHub = sess.SessionHub
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else {
			var cmd tea.Cmd
			if _, ok := msg.(tea.WindowSizeMsg); ok {
				m.SessionHub, cmd = m.SessionHub.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
			} else {
				m.SessionHub, cmd = m.SessionHub.Update(msg)
			}
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

	case ScreenSFTP:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			var cmd tea.Cmd
			if _, ok := msg.(tea.WindowSizeMsg); ok {
				sess.SFTPView, cmd = sess.SFTPView.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
			} else {
				sess.SFTPView, cmd = sess.SFTPView.Update(msg)
			}
			m.SFTPView = sess.SFTPView
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else {
			var cmd tea.Cmd
			if _, ok := msg.(tea.WindowSizeMsg); ok {
				m.SFTPView, cmd = m.SFTPView.Update(tea.WindowSizeMsg{Width: m.Width, Height: m.contentHeight()})
			} else {
				m.SFTPView, cmd = m.SFTPView.Update(msg)
			}
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	return m, tea.Batch(cmds...)
}

func (m *AppModel) launchSFTPCmd(host, socketPath string, session *master.MasterSession) tea.Cmd {
	return func() tea.Msg {
		bundlePath := ""
		var sshBin, skHelper, configFile string
		if session != nil {
			if session.Bundle() != nil {
				bundlePath = session.Bundle().Root()
			}
			sshBin = session.SSHBinary()
			skHelper = session.SKHelper()
			configFile = session.ConfigFile()
		}
		if bundlePath == "" && m.Bundle != nil {
			bundlePath = m.Bundle.Root()
		}
		if configFile == "" && m.Config.ConfigPath != "" {
			configFile = m.Config.ConfigPath
		}
		cfg := sftpclient.Config{
			BundlePath: bundlePath,
			SSHBinary:  sshBin,
			SKHelper:   skHelper,
			ConfigFile: configFile,
			SocketPath: socketPath,
			Host:       host,
		}
		cl, err := sftpclient.NewClient(cfg)
		if err != nil {
			return SFTPClientErrorMsg{Host: host, Err: err}
		}
		return SFTPClientReadyMsg{Client: cl, Host: host}
	}
}

// View renders the overall application screen including header and footer.
func (m *AppModel) View() string {
	var b strings.Builder

	// Header Bar
	header := m.renderHeader()
	b.WriteString(header)
	b.WriteString("\n")

	// Main Content Area
	switch m.ActiveScreen {
	case ScreenHostList:
		b.WriteString(m.HostList.View())
	case ScreenConnecting:
		b.WriteString(m.Connecting.View())
	case ScreenSessionHub:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			if m.ActiveTabType == TabTypeSSHShell && sess.Shell != nil && !sess.Shell.Exited() {
				b.WriteString(sess.Shell.View())
			} else {
				b.WriteString(sess.SessionHub.View())
			}
		} else {
			b.WriteString(m.SessionHub.View())
		}
	case ScreenSFTP:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			b.WriteString(sess.SFTPView.View())
		} else {
			b.WriteString(m.SFTPView.View())
		}
	}
	b.WriteString("\n")

	// Footer Bar
	footer := m.renderFooter()
	b.WriteString(footer)

	return b.String()
}

func (m *AppModel) renderHeader() string {
	// Render Tab Navigation Bar
	tabs := m.Tabs()
	var renderedTabs []string
	for _, tab := range tabs {
		label := fmt.Sprintf(" %d: %s ", tab.Index, tab.Title)
		if tab.IsActive {
			renderedTabs = append(renderedTabs, theme.ActiveActionButtonStyle.Render(label))
		} else {
			renderedTabs = append(renderedTabs, theme.ActionButtonStyle.Render(label))
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Center, renderedTabs...)
}

func (m *AppModel) renderFooter() string {
	if m.ToastMessage != "" {
		if m.ToastIsError {
			return theme.ToastErrorStyle.Width(m.Width).Render("⚠️  " + m.ToastMessage)
		}
		return theme.ToastSuccessStyle.Width(m.Width).Render(m.ToastMessage)
	}

	m.syncFooterState()
	return m.Footer.View()
}

// Shutdown gracefully terminates all active connections and cleans up resources.
func (m *AppModel) Shutdown() error {
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil
	}
	m.shutdown = true
	log.Printf("[app] Shutting down application and active master sessions...")

	for host, cancel := range m.connectCancels {
		cancel()
		delete(m.connectCancels, host)
	}
	m.mu.Unlock()

	var errs []error

	// 0. Close all embedded shells
	for _, sess := range m.Sessions {
		if sess.Shell != nil {
			log.Printf("[app] Closing embedded shell for %q during shutdown", sess.Host.Alias)
			sess.Shell.Close()
			sess.Shell = nil
		}
	}

	// 1. Close all active SFTP clients across all sessions
	for host, sess := range m.Sessions {
		if sess.SFTPClient != nil {
			log.Printf("[app] Closing active SFTP client for %q during shutdown", host)
			if err := sess.SFTPClient.Close(); err != nil {
				errs = append(errs, fmt.Errorf("sftp client close error (%s): %w", host, err))
			}
			sess.SFTPClient = nil
		}
	}
	if m.SFTPClient != nil {
		_ = m.SFTPClient.Close()
		m.SFTPClient = nil
	}

	// 2. Stop all MasterSessions
	if m.MasterManager != nil {
		log.Printf("[app] Stopping all active master sessions during shutdown")
		if err := m.MasterManager.StopAll(); err != nil {
			errs = append(errs, fmt.Errorf("master manager stop error: %w", err))
		}
	}

	// 3. Clean up socket directory
	if sockDir, err := socket.EnsureDir(); err == nil {
		_, _ = socket.CleanupDir(sockDir)
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	log.Printf("[app] Application shutdown complete")
	return nil
}

// matchHost searches a list of HostEntries for a match against the target string.
func matchHost(hosts []sshconfig.HostEntry, target string) *sshconfig.HostEntry {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil
	}

	for _, host := range hosts {
		if strings.EqualFold(host.Alias, trimmed) || strings.EqualFold(host.HostName, trimmed) {
			h := host
			return &h
		}
	}

	alias, hostName, _, _ := sshconfig.ParseTargetHost(trimmed)
	if alias != "" {
		for _, host := range hosts {
			if strings.EqualFold(host.Alias, alias) || (hostName != "" && strings.EqualFold(host.HostName, hostName)) {
				h := host
				return &h
			}
		}
	}

	return nil
}
