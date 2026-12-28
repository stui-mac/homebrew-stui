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

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/creack/pty"

	"stui/internal/auth/memzero"
	"stui/internal/bundle"
	"stui/internal/clipboard"
	"stui/internal/prefs"
	sftpclient "stui/internal/sftp/client"
	"stui/internal/ssh/forward"
	"stui/internal/ssh/master"
	"stui/internal/ssh/shell"
	"stui/internal/ssh/socket"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"

	"stui/internal/ui/connecting"
	"stui/internal/ui/helpfooter"
	"stui/internal/ui/hostlist"
	"stui/internal/ui/sessionhub"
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

	// SelectedHost is the host stui is connecting to: set from the CLI target
	// or a host-list selection. It records the connect intent only and is
	// never synced from the session map.
	SelectedHost *sshconfig.HostEntry

	// SessionHub is the hub view of the active host; syncActivePointers keeps
	// it aligned with the active session. Every other piece of per-session
	// state (master session, SFTP client/view, shell, tmux) lives in
	// Sessions and is read through m.Sessions[m.ActiveHost] — there are no
	// mirrored copies on AppModel.
	SessionHub sessionhub.Model

	// Sub-models
	HostList   hostlist.Model
	Connecting connecting.Model
	Footer     helpfooter.Model

	// ForwardMgr establishes and cancels runtime port forwards on live
	// master connections via the ssh control interface (-O forward/cancel);
	// the rules themselves are managed in the Port Forwards tab.
	ForwardMgr *forward.Manager

	// Background Services
	MasterManager *master.Manager
	Bundle        *bundle.Bundle

	// Prefs holds the persisted user settings (editor choice, ...), loaded
	// once at startup and shared with views that need them.
	Prefs *prefs.Prefs

	// Notifications
	ToastMessage string
	ToastIsError bool
	ToastExpiry  time.Time

	// startupToast is set by New when the SSH config could not be loaded;
	// Init turns it into a visible toast once the program is running.
	startupToast string

	// Connection context. Tracked per host so that starting a connection to
	// one host never cancels another host's live master session (ssh runs
	// under exec.CommandContext tied to this context).
	connectCancels map[string]context.CancelFunc

	connectingHost string

	// hostKeyBanner records hosts whose connect PTY printed OpenSSH's host key
	// verification failure (changed key banner). The connecting-failure path
	// consumes it to route the user into the changed-key dialog.
	hostKeyBanner map[string]bool

	// hostKeyFilesOverride pins the known_hosts files consulted by the
	// known-hosts gate (tests); nil means the platform defaults.
	hostKeyFilesOverride []string

	// tmuxDialog is true while the tmux session name prompt is open; tmuxInput
	// collects the name. tmuxRenameTarget is empty when the dialog creates a
	// new session (F8) and names the session being renamed otherwise (F6).
	// While open, all keys go to the input instead of the embedded terminal.
	tmuxDialog       bool
	tmuxInput        textinput.Model
	tmuxRenameTarget string

	// tmuxMenu is true while the centered tmux session menu (F5) is open;
	// tmuxMenuIdx is the highlighted entry. While open, navigation keys move
	// the highlight instead of reaching the embedded terminal.
	tmuxMenu    bool
	tmuxMenuIdx int

	// tmuxTickerOn is true while the periodic tmux session list refresh
	// (one tick per minute) is scheduled.
	tmuxTickerOn bool

	// pasteWarnText holds clipboard content that LooksLikeSecret and is
	// awaiting the user's confirmation before being pasted into the embedded
	// shell (TASK-secrets-hygiene.md Part 4). While non-empty it owns the
	// keyboard: y/Enter pastes, n/Esc cancels. pasteWarnShell is the terminal
	// the confirmed paste goes to. No paste history is kept; the text is
	// dropped (not retained) once resolved.
	pasteWarnText  string
	pasteWarnShell *shellrunner.EmbeddedShell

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

// New creates and initializes the root AppModel. It cannot fail: an
// unreadable or malformed SSH config degrades to an empty host list plus a
// startup warning toast (surfaced by Init), and a missing OpenSSH bundle
// falls back to the system ssh on PATH.
func New(cfg AppConfig) *AppModel {
	if cfg.Version == "" {
		cfg.Version = "v0.1.0"
	}

	// Prefs are loaded once here: the -config/-c flag overrides the persisted
	// SSH config path (and is written back to disk right away), while the
	// persisted value (if any) wins over the built-in default.
	userPrefs := prefs.Load()
	if cfg.SSHConfigPath != "" {
		if expanded, err := sshkey.ExpandPath(cfg.SSHConfigPath); err == nil {
			cfg.SSHConfigPath = expanded
		} else {
			log.Printf("[app] -config %q could not be expanded: %v", cfg.SSHConfigPath, err)
		}
		userPrefs.SSHConfigPath = cfg.SSHConfigPath
		if err := userPrefs.Save(); err != nil {
			log.Printf("[app] failed to persist -config override: %v", err)
		} else {
			log.Printf("[app] SSH config path set to %q via -config flag", cfg.SSHConfigPath)
		}
		cfg.ConfigPath = cfg.SSHConfigPath
	} else if cfg.ConfigPath == "" && userPrefs.SSHConfigPath != "" {
		cfg.ConfigPath = userPrefs.SSHConfigPath
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = sshconfig.DefaultConfigPath()
	}

	log.Printf("[app] Initializing stui (configPath=%q, bundlePath=%q, targetHost=%q)", cfg.ConfigPath, cfg.BundlePath, cfg.TargetHost)

	b := resolveBundle(cfg.BundlePath)
	hosts, warnings, loadErr := loadSSHState(cfg.ConfigPath)

	// Initial geometry, used until the first WindowSizeMsg arrives.
	w, h := 80, 24
	footerModel := helpfooter.New(w)
	contentH := contentHeightFor(h, footerModel.Height())

	// The -editor/-e flag overrides the persisted editor preference: the
	// value replaces whatever is saved and is written back to disk right
	// away. An unknown id is still stored — the SFTP editor picker falls
	// back gracefully if it never matches an installed editor.
	editorWarn := ""
	if cfg.Editor != "" {
		userPrefs.Editor = cfg.Editor
		if _, ok := prefs.FindEditor(cfg.Editor, prefs.Detect()); !ok {
			log.Printf("[app] -editor %q does not match any known editor on PATH", cfg.Editor)
			editorWarn = fmt.Sprintf("Editor %q not found on PATH", cfg.Editor)
		}
		if err := userPrefs.Save(); err != nil {
			log.Printf("[app] failed to persist -editor override: %v", err)
			editorWarn = fmt.Sprintf("Could not save editor preference: %v", err)
		} else {
			log.Printf("[app] editor preference set to %q via -editor flag", cfg.Editor)
		}
	}

	dummyHost := sshconfig.HostEntry{Alias: "stui"}
	app := &AppModel{
		Config:         cfg,
		ActiveScreen:   ScreenHostList,
		Width:          w,
		Height:         h,
		Sessions:       make(map[string]*ServerSession),
		SessionOrder:   nil,
		connectCancels: make(map[string]context.CancelFunc),
		HostList:       hostlist.New(hosts, cfg.ConfigPath, w, contentH),
		Connecting:     connecting.New(dummyHost, w, contentH),
		SessionHub:     sessionhub.New(dummyHost, nil, w, contentH),
		Footer:         footerModel,
		MasterManager:  master.NewManager(b),
		ForwardMgr:     forward.NewManager(),
		Bundle:         b,
		Prefs:          userPrefs,
	}
	app.HostList.SetWarnings(warnings)

	if editorWarn != "" {
		app.startupToast = editorWarn
	}

	if loadErr != nil {
		// LoadConfig creates a missing config file, so any error here means
		// the config is unreadable or malformed — tell the user instead of
		// silently showing an empty host list.
		log.Printf("[app] Failed to load SSH config from %q: %v", cfg.ConfigPath, loadErr)
		app.startupToast = fmt.Sprintf("Could not load SSH config: %v", loadErr)
	} else {
		log.Printf("[app] Loaded %d host entries from %s (%d lint warnings)", len(hosts), cfg.ConfigPath, len(warnings))
	}

	app.applyTargetHost(hosts, contentH)
	return app
}

// resolveBundle locates the OpenSSH bundle: an explicitly configured path is
// validated first, then any discovered bundle is used as fallback. A nil
// result means stui falls back to the system ssh on PATH.
func resolveBundle(configuredPath string) *bundle.Bundle {
	if configuredPath != "" {
		b := bundle.New(configuredPath)
		if valErr := b.Validate(); valErr == nil {
			log.Printf("[app] Using custom OpenSSH bundle at %s", b.Root())
			return b
		} else {
			log.Printf("[app] Configured bundlePath %q invalid (%v), trying bundle.Find()", configuredPath, valErr)
		}
	}
	b, err := bundle.Find()
	if err != nil {
		log.Printf("[app] No OpenSSH bundle found (%v), using system PATH fallback", err)
		return nil
	}
	log.Printf("[app] OpenSSH bundle resolved at: %s", b.Root())
	return b
}

// loadSSHState loads hosts and lint warnings from the SSH config. Lint
// problems are advisory (rendered in the host list) and never block startup;
// only genuine load/list failures are returned as errors.
func loadSSHState(path string) (hosts []sshconfig.HostEntry, warnings []sshconfig.ValidationWarning, err error) {
	sshCfg, err := sshconfig.LoadConfig(path)
	if err != nil {
		return nil, nil, err
	}
	hosts, err = sshconfig.ListHosts(sshCfg)
	if err != nil {
		return hosts, nil, err
	}
	warnings, _ = sshconfig.LintFile(path)
	return hosts, warnings, nil
}

// applyTargetHost acts on a CLI-provided target host: connect when the host
// is already known, otherwise append it to the SSH config, reload the host
// list, and connect to it. Stays on the host list when neither succeeds.
func (m *AppModel) applyTargetHost(hosts []sshconfig.HostEntry, contentH int) {
	if m.Config.TargetHost == "" {
		return
	}
	if matched := matchHost(hosts, m.Config.TargetHost); matched != nil {
		m.SelectedHost = matched
		m.ActiveScreen = ScreenConnecting
		m.Connecting = connecting.New(*matched, m.Width, contentH)
		m.Footer.SetState(helpfooter.ScreenConnecting)
		log.Printf("[app] Target host %q matched in SSH config: %s", m.Config.TargetHost, matched.Alias)
		return
	}

	log.Printf("[app] Target host %q was NOT found in SSH config %s (discovered %d hosts). Adding host to config...", m.Config.TargetHost, m.Config.ConfigPath, len(hosts))
	newEntry, addErr := sshconfig.AppendHostToConfig(m.Config.ConfigPath, m.Config.TargetHost)
	if addErr != nil {
		log.Printf("[app] Failed to append host %q to SSH config: %v", m.Config.TargetHost, addErr)
		return
	}
	if newEntry == nil {
		return
	}
	// Reload configuration so the host list reflects the appended entry.
	if reloaded, warnings, reloadErr := loadSSHState(m.Config.ConfigPath); reloadErr == nil {
		hosts = reloaded
		m.HostList.SetHosts(hosts)
		m.HostList.SetWarnings(warnings)
	}
	// Prefer the fully resolved entry from the reloaded config when present.
	if fresh := matchHost(hosts, newEntry.Alias); fresh != nil {
		newEntry = fresh
	}
	m.SelectedHost = newEntry
	m.ActiveScreen = ScreenConnecting
	m.Connecting = connecting.New(*newEntry, m.Width, contentH)
	m.Footer.SetState(helpfooter.ScreenConnecting)
	log.Printf("[app] Added target host %q (%s) to config and queued connection", m.Config.TargetHost, newEntry.Alias)
}

// Init initializes the sub-models and starts background event listeners.
func (m *AppModel) Init() tea.Cmd {
	log.Printf("[app] Program starting, active screen: %v", m.ActiveScreen)
	cmds := []tea.Cmd{
		m.HostList.Init(),
	}

	if m.startupToast != "" {
		cmds = append(cmds, m.setToast(m.startupToast, true, 8*time.Second))
		m.startupToast = ""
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
	_, _, ok := m.activeEmbeddedShell()
	return ok
}

// activeEmbeddedShell returns the session and embedded terminal currently
// focused for raw keyboard forwarding: the plain shell on the shell tab, the
// tmux client on the tmux tab. ok is false when no live terminal is focused.
func (m *AppModel) activeEmbeddedShell() (sess *ServerSession, sh *shellrunner.EmbeddedShell, ok bool) {
	if m.ActiveScreen != ScreenSessionHub {
		return nil, nil, false
	}
	sess, found := m.Sessions[m.ActiveHost]
	if !found || sess == nil {
		return nil, nil, false
	}
	switch m.ActiveTabType {
	case TabTypeSSHShell:
		sh = sess.Shell
	case TabTypeTmux:
		sh = sess.Tmux
	default:
		return nil, nil, false
	}
	if sh == nil || sh.Exited() {
		return nil, nil, false
	}
	return sess, sh, true
}

// handleTerminalMouse implements mouse support for the focused embedded
// terminal:
//
//   - wheel/trackpad scrolling: on the shell tab the app scrolls its own
//     scrollback viewport (EmbeddedTerminal.ScrollUp/ScrollDown) or, when a
//     full-screen app owns the alternate screen (vim, nano, htop, ...),
//     forwards cursor key sequences (xterm alternate-scroll mode); on the tmux
//     tab the wheel event is forwarded to the PTY as an SGR mouse sequence,
//     which tmux handles natively (scrolling pane history through copy-mode,
//     entering and leaving it automatically at the edges),
//   - shell tab, left-drag: the app marks terminal text locally — including
//     lines scrolled into the scrollback, auto-scrolling when the drag
//     passes the pane edges; releasing copies the marked text to the
//     clipboard (system clipboard + OSC 52) and drops the mark immediately,
//   - tmux tab, left press/drag/release: forwarded to the PTY as SGR mouse
//     sequences so tmux drives its own selection across its scrollback
//     (auto-scrolling at the pane edges) and copies on release via OSC 52,
//     which the client's Osc52Watcher turns into a ClipboardCopyMsg and the
//     local clipboard,
//   - right-click pastes the local clipboard into the PTY (both tabs).
//
// Input outside the terminal pane is ignored (drags are clamped to the pane
// when forwarded to tmux).
func (m *AppModel) handleTerminalMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// The tmux menu/dialog own the screen while open.
	if m.tmuxMenu || m.tmuxDialog {
		return m, nil
	}
	sess, sh, ok := m.activeEmbeddedShell()
	if !ok || sh.Detached() {
		return m, nil
	}

	// Map screen coordinates to terminal cells. The terminal pane starts
	// below the header (1 row); the tmux tab reserves one more row for the
	// session switcher bar.
	originY := 1
	if m.ActiveTabType == TabTypeTmux {
		originY = tmuxBarRow + 1
	}
	x, y := msg.X, msg.Y-originY

	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		up := msg.Button == tea.MouseButtonWheelUp
		if m.ActiveTabType == TabTypeTmux {
			// tmux owns its history: forward the wheel as an SGR mouse
			// sequence (the client was started with the tmux "mouse" option
			// on) and let tmux scroll/copy-mode natively.
			sh.WriteInput(shellrunner.SGRWheelSeq(up, x, y))
			return m, m.listenShellCmd(sh)
		}
		if sh.AltScreenActive() {
			// A full-screen app (vim, nano, htop, less, ...) owns the
			// alternate screen: forward the wheel as cursor keys (xterm
			// alternate-scroll mode) so the application scrolls its content
			// rather than dropping the event.
			sh.WriteInput(shellrunner.AltScreenWheelSeq(up, shellrunner.WheelScrollLines))
			return m, m.listenShellCmd(sh)
		}
		// Plain shell on main screen: scroll the embedded terminal's
		// scrollback viewport.
		if up {
			sh.ScrollUp(shellrunner.WheelScrollLines)
		} else {
			sh.ScrollDown(shellrunner.WheelScrollLines)
		}
		return m, m.listenShellCmd(sh)

	case tea.MouseButtonWheelLeft, tea.MouseButtonWheelRight:
		return m, nil
	}

	switch msg.Action {
	case tea.MouseActionPress:
		// Selections only start inside the terminal pane.
		if y < 0 {
			return m, nil
		}
		if msg.Button == tea.MouseButtonRight {
			return m.pasteClipboard(sh)
		}
		if m.ActiveTabType == TabTypeTmux {
			// tmux owns selection on its tab: forward the press so tmux
			// starts its own selection, spanning its scrollback and
			// auto-scrolling as the drag reaches the pane edges.
			if msg.Button == tea.MouseButtonLeft {
				sh.WriteInput(shellrunner.SGRMousePress(x, clampPaneRow(y, m.tmuxContentHeight())))
			}
			return m, m.listenShellCmd(sh)
		}
		sh.ClearSelection()
		sh.MousePress(x, y)

	case tea.MouseActionMotion:
		if msg.Button == tea.MouseButtonLeft {
			if m.ActiveTabType == TabTypeTmux {
				// Forward the drag clamped to the pane: motion at the pane
				// edges makes tmux auto-scroll while the selection grows.
				sh.WriteInput(shellrunner.SGRMouseDrag(x, clampPaneRow(y, m.tmuxContentHeight())))
				return m, m.listenShellCmd(sh)
			}
			// Plain shell: dragging past the pane edges auto-scrolls the
			// local scrollback viewport and extends the selection.
			sh.MouseDrag(x, y)
		}

	case tea.MouseActionRelease:
		if msg.Button == tea.MouseButtonLeft {
			if m.ActiveTabType == TabTypeTmux {
				// tmux copies the selection on release by emitting OSC 52;
				// the client's Osc52Watcher turns it into a ClipboardCopyMsg
				// that lands on the local clipboard.
				sh.WriteInput(shellrunner.SGRMouseRelease(x, clampPaneRow(y, m.tmuxContentHeight())))
				return m, m.listenShellCmd(sh)
			}
			if text := sh.MouseRelease(); strings.TrimSpace(text) != "" {
				if err := shellrunner.CopyTextToClipboard(text); err != nil {
					return m, m.setToast(err.Error(), true, 2*time.Second)
				}
				log.Printf("[app] mouse-copied %d chars from embedded terminal on host %q", len([]rune(text)), sess.Host.Alias)
				cmd := m.setToast(fmt.Sprintf("Copied %d characters to clipboard", len([]rune(text))), false, 2*time.Second)
				return m, tea.Batch(cmd, m.listenShellCmd(sh))
			}
		}
	}
	return m, m.listenShellCmd(sh)
}

// clampPaneRow clamps a terminal-pane row to the pane's height, used when
// forwarding mouse events to tmux (which expects coordinates inside the pane)
// while the pointer may hover the session bar or footer.
func clampPaneRow(y, paneH int) int {
	if paneH < 1 {
		return 0
	}
	return min(max(y, 0), paneH-1)
}

// pasteClipboard writes the system clipboard contents into the embedded
// terminal's PTY, the same way a terminal emulator's paste command does.
//
// This is one of stui's mediated paste paths (the others being stui's own
// dialogs): stui sees the bytes here, so secret-looking content triggers a
// confirmation prompt before reaching the shell. Secrets typed directly on
// the wire during a tea.ExecProcess handoff are invisible to stui and remain
// OpenSSH/terminal territory (documented limitation).
//
// The staged byte slice is zeroed after the write: no paste history is kept.
func (m *AppModel) pasteClipboard(sh *shellrunner.EmbeddedShell) (tea.Model, tea.Cmd) {
	text := shellrunner.ReadClipboardText()
	if strings.TrimSpace(text) == "" {
		return m, m.setToast("Clipboard is empty", false, 2*time.Second)
	}
	if clipboard.LooksLikeSecret(text) {
		// Secret-shaped content: confirm before pasting into an interactive
		// shell. The keyboard is owned by the prompt until resolved.
		m.pasteWarnText = text
		m.pasteWarnShell = sh
		return m, m.setToast("Clipboard content looks like a secret — resolve the prompt below to paste", true, 8*time.Second)
	}
	m.writePasteToShell(sh, text)
	return m, m.setToast("Pasted from clipboard", false, 2*time.Second)
}

// writePasteToShell stages text into a wipeable buffer, writes it to the
// shell's PTY and zeroes the buffer — paste bytes are never retained.
func (m *AppModel) writePasteToShell(sh *shellrunner.EmbeddedShell, text string) {
	buf := []byte(text)
	sh.WriteInput(buf)
	memzero.Bytes(buf)
	log.Printf("[app] pasted %d chars from clipboard into embedded terminal on host %q", len([]rune(text)), m.ActiveHost)
}

// pasteWarnKey handles the keyboard while the secret-paste confirmation is
// pending: y/Enter pastes, n/Esc cancels; every other key is swallowed so a
// stray keystroke can neither paste nor reach the shell.
func (m *AppModel) pasteWarnKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.pasteWarnText == "" {
		return nil, false
	}
	switch msg.String() {
	case "y", "Y", "enter":
		text := m.pasteWarnText
		sh := m.pasteWarnShell
		m.pasteWarnText = ""
		m.pasteWarnShell = nil
		if sh != nil && !sh.Exited() {
			m.writePasteToShell(sh, text)
			return m.setToast("Pasted from clipboard", false, 2*time.Second), true
		}
		return m.setToast("Paste cancelled: terminal is gone", true, 3*time.Second), true
	case "n", "N", "esc":
		m.pasteWarnText = ""
		m.pasteWarnShell = nil
		return m.setToast("Paste cancelled — secret-looking clipboard content not pasted", false, 3*time.Second), true
	}
	// Swallow everything else while the prompt is up.
	return nil, true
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

// openTmuxShell starts (or re-focuses) an embedded tmux client for the
// session and switches the UI to the tmux tab. The remote command attaches
// to the host's first existing tmux session when one is present and only
// creates the shared default stui session on a host with no sessions, so
// the session survives stui detaches and reconnects.
func (m *AppModel) openTmuxShell(sess *ServerSession) tea.Cmd {
	if sess == nil {
		return nil
	}
	if !sess.TmuxSupported {
		return m.setToast(fmt.Sprintf("tmux is not available on %s", sess.Host.Alias), true, 3*time.Second)
	}

	if sess.Tmux != nil && !sess.Tmux.Exited() {
		sess.Tmux.Reattach()
		m.setTmuxActive(sess)
		return tea.Batch(
			m.listenShellCmd(sess.Tmux),
			shellrunner.ListTmuxSessions(sess.MasterSession, m.bundlePath()),
			m.ensureTmuxTicker(),
		)
	}

	term := shell.ResolveTerm(sess.Host.TerminalType())
	t, attachedName, err := shellrunner.BuildEmbeddedTmuxFromSession(sess.MasterSession, m.bundlePath(), term, m.Width, m.tmuxContentHeight())
	if err != nil {
		log.Printf("[app] Failed to launch embedded tmux for %q: %v", sess.Host.Alias, err)
		m.setTmuxActive(sess)
		m.Footer.SetState(helpfooter.ScreenSessionHub)
		return m.setToast(fmt.Sprintf("Failed to launch tmux: %v", err), true, 4*time.Second)
	}
	sess.Tmux = t
	// The client lands on the host's first existing session, or the shared
	// default stui session when the host has none; later switches are
	// tracked as they happen.
	sess.TmuxCurrent = attachedName
	log.Printf("[app] Embedded tmux client launched for %q", sess.Host.Alias)
	m.setTmuxActive(sess)
	return tea.Batch(
		m.setToast(fmt.Sprintf("✓ tmux attached on %s (F12 to detach)", sess.Host.Alias), false, 3*time.Second),
		m.listenShellCmd(t),
		shellrunner.ListTmuxSessions(sess.MasterSession, m.bundlePath()),
		m.ensureTmuxTicker(),
	)
}

// bundlePath returns the resolved OpenSSH bundle root, or "" when stui falls
// back to the system ssh.
func (m *AppModel) bundlePath() string {
	if m.Bundle != nil {
		return m.Bundle.Root()
	}
	return ""
}

// tmuxContentHeight returns the terminal height for the tmux tab: one row is
// reserved for the tmux session switcher bar above the embedded terminal.
func (m *AppModel) tmuxContentHeight() int {
	h := m.contentHeight() - 1
	if h < 3 {
		h = 3
	}
	return h
}

// setTmuxActive focuses the tmux tab for the given session.
func (m *AppModel) setTmuxActive(sess *ServerSession) {
	m.ActiveHost = sess.Host.Alias
	m.ActiveScreen = ScreenSessionHub
	m.ActiveTabType = TabTypeTmux
	sess.LastScreen = ScreenSessionHub
	m.syncActivePointers()
	m.Footer.SetState(helpfooter.ScreenTmux)
}

// tmuxSwitchBy moves the attached tmux client delta positions through the
// cached session list, wrapping around (F7/F9).
func (m *AppModel) tmuxSwitchBy(sess *ServerSession, delta int) tea.Cmd {
	if sess == nil || len(sess.TmuxSessions) < 2 {
		return nil
	}
	idx := 0
	for i, s := range sess.TmuxSessions {
		if s == sess.TmuxCurrent {
			idx = i
			break
		}
	}
	n := len(sess.TmuxSessions)
	target := sess.TmuxSessions[(idx+delta+n)%n]
	return shellrunner.SwitchTmuxSession(sess.MasterSession, m.bundlePath(), target)
}

// tmuxCloseCurrent closes the currently attached tmux session (F10). The
// client is moved to a fallback session first so the embedded terminal stays
// alive.
func (m *AppModel) tmuxCloseCurrent(sess *ServerSession) tea.Cmd {
	if sess == nil || sess.TmuxCurrent == "" {
		return nil
	}
	return shellrunner.CloseTmuxSession(sess.MasterSession, m.bundlePath(), sess.TmuxCurrent, sess.TmuxSessions)
}

// validTmuxSessionName reports whether name can be used for a new tmux
// session: tmux rejects empty names and names containing '.' or ':'.
func validTmuxSessionName(name string) bool {
	if name == "" {
		return false
	}
	return !strings.ContainsAny(name, ".:")
}

// openTmuxNameDialog shows the tmux session name prompt: with an empty
// renameTarget it creates a new session (F8), otherwise it renames the given
// session (F6) and pre-fills the input with its current name.
func (m *AppModel) openTmuxNameDialog(renameTarget string) tea.Cmd {
	ti := textinput.New()
	ti.Placeholder = "session name"
	ti.CharLimit = 64
	ti.Width = 32
	if renameTarget != "" {
		ti.SetValue(renameTarget)
		ti.CursorEnd()
	}
	m.tmuxInput = ti
	m.tmuxRenameTarget = renameTarget
	m.tmuxDialog = true
	return m.tmuxInput.Focus()
}

// submitTmuxNameDialog validates the entered name and kicks off session
// creation (or renaming, when the dialog was opened with a target). It
// returns false (dialog stays open) on invalid input.
func (m *AppModel) submitTmuxNameDialog(sess *ServerSession) (tea.Cmd, bool) {
	name := strings.TrimSpace(m.tmuxInput.Value())
	if !validTmuxSessionName(name) {
		return m.setToast("Invalid session name (no dots, colons or spaces-only)", true, 3*time.Second), false
	}
	renameTarget := m.tmuxRenameTarget
	m.tmuxDialog = false
	m.tmuxRenameTarget = ""
	m.tmuxInput.Blur()
	if sess == nil {
		return nil, true
	}
	if renameTarget != "" {
		if name == renameTarget {
			return nil, true // unchanged name: nothing to do
		}
		return shellrunner.RenameTmuxSession(sess.MasterSession, m.bundlePath(), renameTarget, name), true
	}
	return shellrunner.CreateTmuxSession(sess.MasterSession, m.bundlePath(), name), true
}

func (m *AppModel) closeTmuxNameDialog() {
	m.tmuxDialog = false
	m.tmuxRenameTarget = ""
	m.tmuxInput.Blur()
}

// tmuxMenuNames returns the session names shown in the F5 menu, falling back
// to the attached session when the list has not loaded yet.
func tmuxMenuNames(sess *ServerSession) []string {
	if sess == nil {
		return nil
	}
	if len(sess.TmuxSessions) == 0 {
		if sess.TmuxCurrent != "" {
			return []string{sess.TmuxCurrent}
		}
		return nil
	}
	return sess.TmuxSessions
}

// openTmuxMenu shows the centered session picker (F5), highlighting the
// attached session and refreshing the list so it is current.
func (m *AppModel) openTmuxMenu(sess *ServerSession) tea.Cmd {
	m.tmuxMenu = true
	m.tmuxMenuIdx = 0
	for i, name := range tmuxMenuNames(sess) {
		if name == sess.TmuxCurrent {
			m.tmuxMenuIdx = i
			break
		}
	}
	if sess == nil {
		return nil
	}
	return shellrunner.ListTmuxSessions(sess.MasterSession, m.bundlePath())
}

// tmuxMenuMove moves the menu highlight by delta, wrapping around the list.
func (m *AppModel) tmuxMenuMove(sess *ServerSession, delta int) {
	n := len(tmuxMenuNames(sess))
	if n == 0 {
		return
	}
	m.tmuxMenuIdx = (m.tmuxMenuIdx + delta + n) % n
}

// tmuxMenuSelection returns the highlighted session name, or "" when the
// menu is empty.
func (m *AppModel) tmuxMenuSelection(sess *ServerSession) string {
	names := tmuxMenuNames(sess)
	if len(names) == 0 || m.tmuxMenuIdx >= len(names) {
		return ""
	}
	return names[m.tmuxMenuIdx]
}

// tmuxRefreshInterval is how often the remote tmux session list is refreshed
// while a tmux client is attached.
const tmuxRefreshInterval = time.Minute

// tmuxTickMsg triggers the periodic tmux session list refresh.
type tmuxTickMsg time.Time

func (m *AppModel) tmuxTickCmd() tea.Cmd {
	return tea.Tick(tmuxRefreshInterval, func(t time.Time) tea.Msg {
		return tmuxTickMsg(t)
	})
}

// ensureTmuxTicker starts the minute-interval session list refresh if it is
// not already scheduled.
func (m *AppModel) ensureTmuxTicker() tea.Cmd {
	if m.tmuxTickerOn {
		return nil
	}
	m.tmuxTickerOn = true
	return m.tmuxTickCmd()
}

// syncActivePointers aligns the SessionHub view with the active host's
// session. Historically this also mirrored SelectedHost, ActiveSession,
// SFTPClient and SFTPView onto AppModel; those mirrors were removed and all
// call sites now read state through the Sessions map.
func (m *AppModel) syncActivePointers() {
	if m.ActiveHost != "" {
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			m.SessionHub = sess.SessionHub
		}
	}
}

// masterSessionFor returns the ControlMaster session tracked for host (or the
// active host when host is empty), or nil when no session exists for it.
func (m *AppModel) masterSessionFor(host string) *master.MasterSession {
	if host == "" {
		host = m.ActiveHost
	}
	if sess, ok := m.Sessions[host]; ok && sess != nil {
		return sess.MasterSession
	}
	return nil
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
			Title:    "Shell",
			IsActive: m.ActiveScreen == ScreenSessionHub && m.ActiveHost == alias && m.ActiveTabType == TabTypeSSHShell,
		})
		idx++

		// SFTP Screen Tab
		tabs = append(tabs, ScreenTab{
			Index:    idx,
			Type:     TabTypeSFTP,
			Host:     alias,
			Screen:   ScreenSFTP,
			Title:    "SFTP",
			IsActive: m.ActiveScreen == ScreenSFTP && m.ActiveHost == alias,
		})
		idx++

		// Port Forwards tab: only available while a connection is live, and
		// it always manages the connected host's rules. Placed before the
		// optional Tmux tab so Tmux remains the last tab.
		if fwAlias, active := m.connectedForwardHost(); active && alias == fwAlias {
			tabs = append(tabs, ScreenTab{
				Index:    idx,
				Type:     TabTypeForwards,
				Host:     alias,
				Screen:   ScreenHostList,
				Title:    "Port Forwards",
				IsActive: m.ActiveScreen == ScreenHostList && m.HostList.ActiveTab() == hostlist.TabForwards,
			})
			idx++
		}

		// Tmux Tab (only when the post-connect probe found tmux on the host)
		if sess.TmuxSupported {
			tabs = append(tabs, ScreenTab{
				Index:    idx,
				Type:     TabTypeTmux,
				Host:     alias,
				Screen:   ScreenSessionHub,
				Title:    "Tmux",
				IsActive: m.ActiveScreen == ScreenSessionHub && m.ActiveHost == alias && m.ActiveTabType == TabTypeTmux,
			})
			idx++
		}
	}

	return tabs
}

// connectedForwardHost returns the alias of the live connection whose rules
// the Port Forwards tab manages, and whether such a connection exists. With
// the single-connection policy this is the one live session. Consistent with
// syncHostStates, membership in the sessions table is the source of truth
// for "connected".
func (m *AppModel) connectedForwardHost() (string, bool) {
	for _, alias := range m.SessionOrder {
		if sess, ok := m.Sessions[alias]; ok && sess != nil {
			return alias, true
		}
	}
	return "", false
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

	case TabTypeForwards:
		m.ActiveScreen = ScreenHostList
		m.HostList.SetActiveTab(hostlist.TabForwards)
		m.Footer.SetState(helpfooter.ScreenForwards)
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

	case TabTypeTmux:
		sess, ok := m.Sessions[tab.Host]
		if !ok || sess == nil {
			return nil
		}
		return m.openTmuxShell(sess)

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
	if sess, ok := m.Sessions[hostAlias]; ok {
		if sess.Shell != nil {
			log.Printf("[app] Closing embedded shell for host %q during session removal", hostAlias)
			sess.Shell.Close()
			sess.Shell = nil
		}
		if sess.Tmux != nil {
			log.Printf("[app] Closing embedded tmux client for host %q during session removal", hostAlias)
			sess.Tmux.Close()
			sess.Tmux = nil
		}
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
		switch m.HostList.ActiveTab() {
		case hostlist.TabKeys:
			m.Footer.SetState(helpfooter.ScreenKeyList)
		case hostlist.TabForwards:
			// The forwards tab's rule list and its add/edit form expose
			// different keybindings, so the footer tracks both.
			if m.HostList.ForwardsFormOpen() {
				m.Footer.SetState(helpfooter.ScreenForwardsForm)
			} else {
				m.Footer.SetState(helpfooter.ScreenForwards)
			}
		default:
			m.Footer.SetState(helpfooter.ScreenHostList)
		}
	case ScreenConnecting:
		m.Footer.SetState(helpfooter.ScreenConnecting)
	case ScreenSessionHub:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			m.Footer.SetTmuxSupported(sess.TmuxSupported)
		} else {
			m.Footer.SetTmuxSupported(false)
		}
		if m.shellActive() {
			if m.ActiveTabType == TabTypeTmux {
				m.Footer.SetState(helpfooter.ScreenTmux)
			} else {
				m.Footer.SetState(helpfooter.ScreenShell)
			}
			return
		}
		m.Footer.SetState(helpfooter.ScreenSessionHub)
	case ScreenSFTP:
		m.Footer.SetState(helpfooter.ScreenSFTP)
	}
}

// contentHeightFor computes the content-area height for a terminal of the
// given height: the tab header occupies one row and the footer footerH rows;
// the result is floored at 5 rows. This is the single source of truth for
// content geometry — both the live layout and the initial New() sizing use
// it, so they can never drift apart.
func contentHeightFor(terminalH, footerH int) int {
	if footerH < 1 {
		footerH = 1
	}
	h := terminalH - 1 - footerH
	if h < 5 {
		return 5
	}
	return h
}

func (m *AppModel) contentHeight() int {
	m.syncFooterState()
	return contentHeightFor(m.Height, m.Footer.Height())
}

func (m *AppModel) updateLayoutSizes() {
	contentH := m.contentHeight()
	m.HostList.SetSize(m.Width, contentH)
	m.Connecting.SetSize(m.Width, contentH)
	m.SessionHub.SetSize(m.Width, contentH)
	for _, sess := range m.Sessions {
		sess.SessionHub.SetSize(m.Width, contentH)
		sess.SFTPView, _ = sess.SFTPView.Update(tea.WindowSizeMsg{Width: m.Width, Height: contentH})
		if sess.Shell != nil && !sess.Shell.Exited() {
			sess.Shell.Resize(m.Width, contentH)
		}
		if sess.Tmux != nil && !sess.Tmux.Exited() {
			// The tmux tab reserves one row for the session switcher bar.
			tmuxH := contentH - 1
			if tmuxH < 3 {
				tmuxH = 3
			}
			sess.Tmux.Resize(m.Width, tmuxH)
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
		// On-login port forwarding rules ride along as -L/-R flags on the
		// master command; the rest can be toggled at runtime via ForwardMgr.
		if fwdArgs := sshconfig.Args(host.Forwards); len(fwdArgs) > 0 {
			log.Printf("[app] Adding on-login forward args for %q: %v", host.Alias, fwdArgs)
			opts = append(opts, master.WithExtraArgs(fwdArgs...))
		}
		// Auto-reconnect is on by default (TASK-auto-reconnect): an
		// unexpected master drop enters the supervisor loop instead of the
		// teardown UX; the on-login forward flags ride the relaunch too.
		opts = append(opts, master.WithReconnectPolicy(master.DefaultReconnectPolicy()))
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
			// Catch OpenSSH's host key failure banners so a failed connect
			// routes into the changed-key dialog instead of a dead-end toast.
			if looksLikeHostKeyFailure(string(chunk)) {
				m.noteHostKeyBanner(host.Alias)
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
		return false
	}
	return false
}

// syncHostStates reconciles the host list badges with the live session table
// so they can never drift from reality: a host is Connected exactly when it
// has an entry in m.Sessions, regardless of which code path last touched the
// badge (config reloads, error banners, stale state updates, ...). Hosts in
// the transient StateLost state keep their badge until they reconnect.
// It also refreshes the Port Forwards tab's live connection context.
func (m *AppModel) syncHostStates() {
	for _, h := range m.HostList.Hosts() {
		// StateLost hosts keep their badge until they reconnect; hosts in
		// StateReconnecting keep the supervisor's progress badge.
		if h.ConnectionState == sshconfig.StateLost || h.ConnectionState == sshconfig.StateReconnecting {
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

	// Feed the connected host's live connection state to the Port Forwards
	// tab so its ● / connection indicators stay current. The tab only exists
	// while a connection is live; when it drops, leave the tab.
	fwAlias, connected := m.connectedForwardHost()
	var fwActive map[string]bool
	if connected {
		if sess, ok := m.Sessions[fwAlias]; ok && sess != nil {
			fwActive = forwardActiveKeys(sess.ActiveForwards)
		}
	}
	m.HostList.SetForwardContext(fwAlias, connected, fwActive)
	if !connected && m.HostList.ActiveTab() == hostlist.TabForwards {
		m.HostList.SetActiveTab(hostlist.TabHosts)
	}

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
			switch {
			case m.ActiveTabType == TabTypeSSHShell && sess.Shell != nil && !sess.Shell.Exited():
				b.WriteString(sess.Shell.View())
			case m.ActiveTabType == TabTypeTmux && sess.Tmux != nil && !sess.Tmux.Exited():
				switch {
				case m.tmuxMenu:
					b.WriteString(m.renderTmuxMenu(sess))
				case m.tmuxDialog:
					b.WriteString(m.renderTmuxNameDialog())
				default:
					b.WriteString(m.renderTmuxBar(sess))
					b.WriteString("\n")
					b.WriteString(sess.Tmux.View())
				}
			default:
				b.WriteString(sess.SessionHub.View())
			}
		} else {
			b.WriteString(m.SessionHub.View())
		}
	case ScreenSFTP:
		if sess, ok := m.Sessions[m.ActiveHost]; ok && sess != nil {
			b.WriteString(sess.SFTPView.View())
		}
	}
	b.WriteString("\n")

	// Secret-paste confirmation banner: shown while clipboard content that
	// looks like a secret awaits confirmation (y/Enter to paste, n/Esc to
	// cancel). Rendered above the footer so the terminal content stays
	// visible underneath.
	if m.pasteWarnText != "" {
		b.WriteString(theme.ToastWarnStyle.Width(m.Width).Render(
			"⚠ Pasted content looks like a secret — y/Enter: paste anyway • n/Esc: cancel"))
		b.WriteString("\n")
	}

	// Footer Bar
	footer := m.renderFooter()
	b.WriteString(footer)

	return b.String()
}

// tmuxBarRow is the screen row of the tmux session switcher bar on the tmux
// tab: the header occupies row 0, the bar row tmuxBarRow, and the embedded
// terminal starts below the bar.
const tmuxBarRow = 1

// renderTmuxBar renders the tmux session switcher row shown above the
// embedded terminal in the tmux tab.
func (m *AppModel) renderTmuxBar(sess *ServerSession) string {
	row := lipgloss.JoinHorizontal(lipgloss.Center, m.tmuxBarSegments(sess)...)
	return lipgloss.NewStyle().MaxWidth(m.Width).Render(row)
}

// tmuxBarNames returns the session names shown in the switcher bar, falling
// back to the attached session when the list has not loaded yet.
func tmuxBarNames(sess *ServerSession) []string {
	if len(sess.TmuxSessions) > 0 {
		return sess.TmuxSessions
	}
	current := sess.TmuxCurrent
	if current == "" {
		current = shell.TmuxSessionName
	}
	return []string{current}
}

// tmuxBarSegments renders one styled button segment per tmux session. The
// segments are shared by renderTmuxBar (drawing the bar) and
// tmuxBarSessionAt (mouse hit testing), so the geometry can never drift out
// of sync with what is on screen.
func (m *AppModel) tmuxBarSegments(sess *ServerSession) []string {
	var parts []string
	for _, name := range tmuxBarNames(sess) {
		label := fmt.Sprintf(" %s ", name)
		if name == sess.TmuxCurrent {
			parts = append(parts, theme.ActiveActionButtonStyle.Render(label))
		} else {
			parts = append(parts, theme.ActionButtonStyle.Render(label))
		}
	}
	return parts
}

// tmuxBarSessionAt maps an x coordinate on the tmux session bar row to the
// session name rendered underneath it. Clicks landing on a button's
// 1-column right margin (or past the last button) miss the hit.
func (m *AppModel) tmuxBarSessionAt(sess *ServerSession, x int) (string, bool) {
	names := tmuxBarNames(sess)
	segments := m.tmuxBarSegments(sess)
	offset := 0
	for i, seg := range segments {
		width := lipgloss.Width(seg)
		if x >= offset && x < offset+width-1 { // -1 skips the trailing right-margin column
			return names[i], true
		}
		offset += width
	}
	return "", false
}

// renderTmuxMenu renders the centered tmux session picker (F5): a vertical
// menu of all sessions with the attached one marked, windowed around the
// highlight when the list is longer than the visible area.
func (m *AppModel) renderTmuxMenu(sess *ServerSession) string {
	names := tmuxMenuNames(sess)

	maxVisible := m.contentHeight() - 8
	if maxVisible < 5 {
		maxVisible = 5
	}
	start := 0
	if len(names) > maxVisible {
		start = m.tmuxMenuIdx - maxVisible/2
		if start < 0 {
			start = 0
		}
		if start > len(names)-maxVisible {
			start = len(names) - maxVisible
		}
	}
	end := start + maxVisible
	if end > len(names) {
		end = len(names)
	}

	var lines []string
	for i := start; i < end; i++ {
		name := names[i]
		suffix := ""
		if name == sess.TmuxCurrent {
			suffix = " (attached)"
		}
		if i == m.tmuxMenuIdx {
			lines = append(lines,
				lipgloss.NewStyle().Bold(true).Foreground(theme.ColorBlue).Render("▶ "+name)+
					lipgloss.NewStyle().Foreground(theme.ColorMuted).Render(suffix))
		} else {
			lines = append(lines,
				lipgloss.NewStyle().Foreground(theme.ColorText).Render("  "+name)+
					lipgloss.NewStyle().Foreground(theme.ColorMuted).Render(suffix))
		}
	}
	if len(lines) == 0 {
		lines = []string{lipgloss.NewStyle().Foreground(theme.ColorMuted).Render("(no sessions)")}
	}

	title := lipgloss.NewStyle().Bold(true).Foreground(theme.ColorPrimary).Render("tmux sessions")
	hint := lipgloss.NewStyle().Foreground(theme.ColorMuted).Render("[W/S or ↑/↓] browse  [Enter] attach  [Esc] close")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.ColorPrimary).
		Padding(1, 2).
		Render(title + "\n\n" + strings.Join(lines, "\n") + "\n\n" + hint)
	return lipgloss.Place(m.Width, m.contentHeight(), lipgloss.Center, lipgloss.Center, box)
}

// renderTmuxNameDialog renders the modal prompt for the tmux session name
// (new session, or rename when a target is set).
func (m *AppModel) renderTmuxNameDialog() string {
	title := "New tmux session"
	if m.tmuxRenameTarget != "" {
		title = fmt.Sprintf("Rename tmux session %q", m.tmuxRenameTarget)
	}
	title = lipgloss.NewStyle().Bold(true).Foreground(theme.ColorPrimary).Render(title)
	hint := lipgloss.NewStyle().Foreground(theme.ColorMuted).Render("[Enter] confirm  [Esc] cancel")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.ColorPrimary).
		Padding(1, 2).
		Render(title + "\n\n" + m.tmuxInput.View() + "\n\n" + hint)
	return lipgloss.Place(m.Width, m.contentHeight(), lipgloss.Center, lipgloss.Center, box)
}

func (m *AppModel) renderHeader() string {
	// Render Tab Navigation Bar
	return lipgloss.JoinHorizontal(lipgloss.Center, m.tabHeaderSegments()...)
}

// tabHeaderSegments renders one styled button segment per tab. The segments
// are shared by renderHeader (drawing the bar) and headerTabAt (mouse hit
// testing), so the geometry can never drift out of sync with what is on
// screen.
func (m *AppModel) tabHeaderSegments() []string {
	var segments []string
	for _, tab := range m.Tabs() {
		label := fmt.Sprintf(" %d: %s ", tab.Index, tab.Title)
		if tab.IsActive {
			segments = append(segments, theme.ActiveActionButtonStyle.Render(label))
		} else {
			segments = append(segments, theme.ActionButtonStyle.Render(label))
		}
	}
	return segments
}

// headerTabAt maps an x coordinate on the header row (y == 0) to the tab
// rendered underneath it. Each tab button carries a 1-column right margin;
// clicks landing on that margin (or past the last tab) miss the hit.
func (m *AppModel) headerTabAt(x int) (ScreenTab, bool) {
	tabs := m.Tabs()
	segments := m.tabHeaderSegments()
	offset := 0
	for i, seg := range segments {
		width := lipgloss.Width(seg)
		if x >= offset && x < offset+width-1 { // -1 skips the trailing right-margin column
			return tabs[i], true
		}
		offset += width
	}
	return ScreenTab{}, false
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
// Shutdown releases every resource stui holds: connect contexts, embedded
// shells, SFTP clients, master sessions, and the control-socket directory.
// It is idempotent. Callers must invoke it from a single goroutine — either
// the Bubble Tea loop (ctrl+c/q) or the caller after p.Run() has returned;
// the model's mutable state is not synchronized against concurrent Update
// calls (only m.mu and the shutdown flag are).
func (m *AppModel) Shutdown() error {
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil
	}
	m.shutdown = true
	log.Printf("[app] Shutting down application and active master sessions...")

	// Cancelling the contexts kills the ssh processes via
	// exec.CommandContext; this never blocks.
	for _, cancel := range m.connectCancels {
		cancel()
	}
	m.connectCancels = make(map[string]context.CancelFunc)
	m.mu.Unlock()

	var errs []error

	// 0. Close all embedded shells
	for _, sess := range m.Sessions {
		if sess.Shell != nil {
			log.Printf("[app] Closing embedded shell for %q during shutdown", sess.Host.Alias)
			sess.Shell.Close()
			sess.Shell = nil
		}
		if sess.Tmux != nil {
			log.Printf("[app] Closing embedded tmux client for %q during shutdown", sess.Host.Alias)
			sess.Tmux.Close()
			sess.Tmux = nil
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

// findHost returns a copy of the first host entry whose alias matches the
// target case-insensitively (SSH aliases are case-insensitive), or nil.
func findHost(hosts []sshconfig.HostEntry, target string) *sshconfig.HostEntry {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil
	}
	for _, host := range hosts {
		if strings.EqualFold(host.Alias, trimmed) {
			h := host
			return &h
		}
	}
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
