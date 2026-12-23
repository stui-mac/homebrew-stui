package hostlist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshconfig"
	"stui/internal/sshkey"
)

func sampleHosts() []sshconfig.HostEntry {
	return []sshconfig.HostEntry{
		{
			Alias:           "prod-web",
			HostName:        "192.168.1.100",
			User:            "prodadmin",
			Port:            22,
			ConnectionState: sshconfig.StateDisconnected,
		},
		{
			Alias:           "staging-db",
			HostName:        "10.0.1.50",
			User:            "postgres",
			Port:            5432,
			ProxyJump:       "bastion",
			ConnectionState: sshconfig.StateConnected,
		},
		{
			Alias:           "dev-jump",
			HostName:        "jump.dev.local",
			User:            "devuser",
			Port:            2222,
			ConnectionState: sshconfig.StateConnecting,
		},
		{
			Alias:           "lost-host",
			HostName:        "offline.local",
			User:            "root",
			Port:            22,
			ConnectionState: sshconfig.StateLost,
		},
	}
}

func TestHostListInitAndRender(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)

	view := m.View()
	if strings.Contains(view, "SSH Host Manager") {
		t.Errorf("expected view not to contain title 'SSH Host Manager'")
	}
	if !strings.Contains(view, "prod-web") {
		t.Errorf("expected view to contain 'prod-web'")
	}
	if !strings.Contains(view, "staging-db") {
		t.Errorf("expected view to contain 'staging-db'")
	}
	if !strings.Contains(view, "[✓] Connected") {
		t.Errorf("expected view to render connected badge")
	}
	if !strings.Contains(view, "[⟳] Connecting") {
		t.Errorf("expected view to render connecting badge")
	}
	if !strings.Contains(view, "[!] Lost") {
		t.Errorf("expected view to render lost badge")
	}

	m.SetActiveTab(TabKeys)
	keysView := m.View()
	if strings.Contains(keysView, "SSH Keys & Identities") {
		t.Errorf("expected keys view not to contain title 'SSH Keys & Identities'")
	}
}

func TestHostSelectionAndConnectMsg(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)

	selected := m.SelectedHost()
	if selected == nil || selected.Alias != "prod-web" {
		t.Fatalf("expected initial selection 'prod-web', got %v", selected)
	}

	// Press Enter
	updatedModel, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected command on Enter key press")
	}

	msg := cmd()
	connectMsg, ok := msg.(ConnectMsg)
	if !ok {
		t.Fatalf("expected ConnectMsg, got %T", msg)
	}
	if connectMsg.Host.Alias != "prod-web" {
		t.Errorf("expected ConnectMsg for 'prod-web', got %q", connectMsg.Host.Alias)
	}

	_ = updatedModel
}

func TestSetHostState(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)

	// Update state of prod-web to Connected
	m.SetHostState("prod-web", sshconfig.StateConnected)

	for _, h := range m.Hosts() {
		if h.Alias == "prod-web" && h.ConnectionState != sshconfig.StateConnected {
			t.Errorf("expected prod-web to be Connected, got %v", h.ConnectionState)
		}
	}

	// Via SetHostStateMsg
	m, _ = m.Update(SetHostStateMsg{
		Alias: "prod-web",
		State: sshconfig.StateConnecting,
	})

	for _, h := range m.Hosts() {
		if h.Alias == "prod-web" && h.ConnectionState != sshconfig.StateConnecting {
			t.Errorf("expected prod-web to be Connecting, got %v", h.ConnectionState)
		}
	}
}

func TestReloadConfigCmd(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config")
	content := `
Host test-reload-1
    HostName 1.1.1.1
    User reloaduser

Host test-reload-2
    HostName 2.2.2.2
`
	if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}

	m := New(nil, configPath, 100, 30)
	cmd := m.ReloadCmd()
	msg := cmd()

	loadedMsg, ok := msg.(HostsLoadedMsg)
	if !ok {
		t.Fatalf("expected HostsLoadedMsg, got %T", msg)
	}

	if len(loadedMsg.Hosts) != 2 {
		t.Fatalf("expected 2 hosts loaded, got %d", len(loadedMsg.Hosts))
	}

	m, _ = m.Update(loadedMsg)
	if len(m.Hosts()) != 2 {
		t.Fatalf("expected model to have 2 hosts, got %d", len(m.Hosts()))
	}
	if m.SelectedHost().Alias != "test-reload-1" {
		t.Errorf("expected selected host 'test-reload-1', got %q", m.SelectedHost().Alias)
	}
}

func TestWarningsBanner(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)
	m.SetWarnings([]sshconfig.ValidationWarning{
		{
			Directive: "UseKeychain",
			Message:   "UseKeychain detected without IgnoreUnknown",
			Advice:    "Add IgnoreUnknown UseKeychain",
		},
	})

	view := m.View()
	if !strings.Contains(view, "Apple SSH compatibility warning") {
		t.Errorf("expected view to display warning banner")
	}
}

func TestTabSwitching(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)

	if m.ActiveTab() != TabHosts {
		t.Fatalf("expected initial tab to be TabHosts")
	}

	// Press Tab to switch to Keys & Identities
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ActiveTab() != TabKeys {
		t.Errorf("expected active tab to be TabKeys, got %v", m.ActiveTab())
	}

	// Press Tab again to cycle back to Hosts. The Port Forwards tab is not
	// part of the tab-key cycle: it is connection-scoped, entered via the
	// header tab, and left with esc/q (its form uses Tab for field
	// navigation).
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ActiveTab() != TabHosts {
		t.Errorf("expected active tab to be TabHosts, got %v", m.ActiveTab())
	}
}

func TestForwardsTabShowsConnectedHost(t *testing.T) {
	hosts := sampleHosts()
	hosts[0].Forwards = []sshconfig.ForwardRule{
		{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true},
	}
	m := New(hosts, "", 100, 30)

	// The tab manages the connected host pushed in via SetForwardContext.
	m.SetForwardContext(hosts[0].Alias, true, map[string]bool{"-L 8080:localhost:80": true})
	m.SetActiveTab(TabForwards)

	view := m.View()
	if !strings.Contains(view, hosts[0].Alias) {
		t.Errorf("expected connected host alias in forwards view, got:\n%s", view)
	}
	if !strings.Contains(view, ":8080") || !strings.Contains(view, "localhost:80") {
		t.Errorf("expected forwarding rule in view, got:\n%s", view)
	}

	// esc leaves the tab back to Hosts.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ActiveTab() != TabHosts {
		t.Errorf("expected esc to return to TabHosts, got %v", m.ActiveTab())
	}
}

func TestSetForwardContextUpdatesForwardsView(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)
	m.SetActiveTab(TabForwards)

	alias := hosts[0].Alias
	m.SetForwardContext(alias, true, map[string]bool{"-L 8080:localhost:80": true})

	view := m.View()
	if !strings.Contains(view, "connected") {
		t.Errorf("expected connected indicator, got:\n%s", view)
	}

	// Losing the connection clears the view (the tab is dismissed by the app).
	m.SetForwardContext("", false, nil)
	if strings.Contains(m.View(), hosts[0].Alias) {
		t.Errorf("expected forwards view dismissed without a connection, got:\n%s", m.View())
	}
}

func TestAddHostFormDialog(t *testing.T) {
	hosts := sampleHosts()
	m := New(hosts, "", 100, 30)

	// Press 'a' to open Add Host dialog
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if !m.IsDialogOpen() {
		t.Fatalf("expected dialog to be open")
	}

	view := m.View()
	if !strings.Contains(view, "Add New SSH Host") {
		t.Errorf("expected view to render Add New SSH Host dialog")
	}

	// Type host alias
	m.hostDialog.AliasInput.SetValue("my-new-server")
	m.hostDialog.HostNameInput.SetValue("10.0.0.12")
	m.hostDialog.UserInput.SetValue("admin")

	// Submit dialog with Enter
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.IsDialogOpen() {
		t.Errorf("expected dialog to close after submit")
	}

	if cmd == nil {
		t.Fatalf("expected SaveHostMsg command on submit")
	}

	msg := cmd()
	saveMsg, ok := msg.(SaveHostMsg)
	if !ok {
		t.Fatalf("expected SaveHostMsg, got %T", msg)
	}

	if saveMsg.Host.Alias != "my-new-server" || saveMsg.Host.HostName != "10.0.0.12" || saveMsg.Host.User != "admin" {
		t.Errorf("unexpected SaveHostMsg content: %#v", saveMsg.Host)
	}
}

func TestEditHostFormDialogPortField(t *testing.T) {
	entry := &sshconfig.HostEntry{
		Alias:    "prod-server",
		HostName: "prod.example.com",
		User:     "deploy",
		Port:     22,
	}

	dlg := NewHostFormDialog(entry)
	if dlg.PortInput.CharLimit != 5 {
		t.Errorf("expected PortInput CharLimit to be 5, got %d", dlg.PortInput.CharLimit)
	}
	if dlg.PortInput.Width != 5 {
		t.Errorf("expected PortInput Width to be 5, got %d", dlg.PortInput.Width)
	}
	if dlg.PortInput.Value() != "22" {
		t.Errorf("expected PortInput Value to be '22', got %q", dlg.PortInput.Value())
	}

	// Test unedited new dialog has 5 digit width and placeholder "22"
	newDlg := NewHostFormDialog(nil)
	if newDlg.PortInput.CharLimit != 5 {
		t.Errorf("expected newDlg PortInput CharLimit to be 5, got %d", newDlg.PortInput.CharLimit)
	}
	if newDlg.PortInput.Width != 5 {
		t.Errorf("expected newDlg PortInput Width to be 5, got %d", newDlg.PortInput.Width)
	}
	if newDlg.PortInput.Placeholder != "22" {
		t.Errorf("expected newDlg PortInput Placeholder to be '22', got %q", newDlg.PortInput.Placeholder)
	}
}

func TestKeyGenAndDialogs(t *testing.T) {
	m := New(nil, "", 100, 30)
	m.SetActiveTab(TabKeys)

	// Press 'a' to open KeyGen dialog
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if !m.IsDialogOpen() {
		t.Fatalf("expected keygen dialog to be open")
	}

	view := m.View()
	if !strings.Contains(view, "Generate New SSH Key") {
		t.Errorf("expected view to contain 'Generate New SSH Key'")
	}

	m.keyGenDialog.PathInput.SetValue("id_ed25519_test")
	m.keyGenDialog.CommentInput.SetValue("test@work")

	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.IsDialogOpen() {
		t.Errorf("expected dialog to be closed after submit")
	}

	if cmd == nil {
		t.Fatalf("expected GenerateKeyMsg command")
	}

	msg := cmd()
	genMsg, ok := msg.(GenerateKeyMsg)
	if !ok {
		t.Fatalf("expected GenerateKeyMsg, got %T", msg)
	}

	if genMsg.Options.Filename != "id_ed25519_test" || genMsg.Options.Comment != "test@work" {
		t.Errorf("unexpected GenerateKeyMsg options: %#v", genMsg.Options)
	}
}

func TestImportYubiKeyDialog(t *testing.T) {
	m := New(nil, "", 100, 30)
	m.SetActiveTab(TabKeys)

	// Press 'i' to open Import YubiKey dialog
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !m.IsDialogOpen() {
		t.Fatalf("expected Import YubiKey dialog to be open")
	}

	view := m.View()
	if !strings.Contains(view, "Import SSH Keys from YubiKey") {
		t.Errorf("expected view to contain 'Import SSH Keys from YubiKey', got %s", view)
	}

	// Toggle mode to PIV Smartcard using Right arrow
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.yubiKeyDialog.ModeIndex != 1 {
		t.Errorf("expected ModeIndex=1 after right arrow, got %d", m.yubiKeyDialog.ModeIndex)
	}

	// Navigate to TargetDir and Provider input
	m.yubiKeyDialog.DirInput.SetValue("~/.ssh/yubikeys")
	m.yubiKeyDialog.ProviderInput.SetValue("/usr/lib/libykcs11.so")

	// Submit dialog with Enter
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.IsDialogOpen() {
		t.Errorf("expected dialog to close after submit")
	}

	if cmd == nil {
		t.Fatalf("expected ImportYubiKeyMsg command on submit")
	}

	msg := cmd()
	importMsg, ok := msg.(ImportYubiKeyMsg)
	if !ok {
		t.Fatalf("expected ImportYubiKeyMsg, got %T", msg)
	}

	if importMsg.Options.Mode != "piv" {
		t.Errorf("expected mode 'piv', got %q", importMsg.Options.Mode)
	}
	if importMsg.Options.TargetDir != "~/.ssh/yubikeys" {
		t.Errorf("expected TargetDir '~/.ssh/yubikeys', got %q", importMsg.Options.TargetDir)
	}
	if importMsg.Options.Provider != "/usr/lib/libykcs11.so" {
		t.Errorf("expected Provider '/usr/lib/libykcs11.so', got %q", importMsg.Options.Provider)
	}
}

func TestKeyGenResidentHardwareToggle(t *testing.T) {
	m := New(nil, "", 100, 30)
	m.SetActiveTab(TabKeys)

	// Press 'a' to open KeyGen dialog
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if !m.IsDialogOpen() {
		t.Fatalf("expected dialog to be open")
	}

	// Navigate type to ED25519-SK (TypeIndex 3)
	m.keyGenDialog.TypeIndex = 3
	m.keyGenDialog.updateDefaultFilename()

	if !m.keyGenDialog.isFIDOType() {
		t.Fatalf("expected isFIDOType to be true for ED25519-SK")
	}

	// Toggle resident on
	m.keyGenDialog.focusedField = 4
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !m.keyGenDialog.Resident {
		t.Errorf("expected Resident to be true after space press")
	}

	view := m.View()
	if !strings.Contains(view, "Resident Key:") || !strings.Contains(view, "[YES - Store on YubiKey]") {
		t.Errorf("expected view to show Hardware Resident toggle enabled: %s", view)
	}

	// Submit dialog
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected GenerateKeyMsg")
	}

	msg := cmd()
	genMsg, ok := msg.(GenerateKeyMsg)
	if !ok {
		t.Fatalf("expected GenerateKeyMsg, got %T", msg)
	}

	if genMsg.Options.Type != "ed25519-sk" || !genMsg.Options.Resident {
		t.Errorf("expected ed25519-sk resident options, got %#v", genMsg.Options)
	}
}

func TestHostFormIdentityPicker(t *testing.T) {
	mockKeys := []sshkey.SSHKey{
		{Path: "/Users/testuser/.ssh/id_ed25519", ShortType: "ED25519", Comment: "work@corp"},
		{Path: "/Users/testuser/.ssh/id_rsa_backup", ShortType: "RSA", Comment: "backup"},
	}

	dlg := NewHostFormDialog(nil, mockKeys)
	if len(dlg.AvailableKeys) != 2 {
		t.Fatalf("expected 2 available keys, got %d", len(dlg.AvailableKeys))
	}

	// Focus field 4 (Identity File)
	dlg.focusedField = 4
	dlg.updateFocus()

	// 1. Test cycling with Right / Left arrow
	dlg.Update(tea.KeyMsg{Type: tea.KeyRight})
	if dlg.IdentityInput.Value() == "" {
		t.Errorf("expected IdentityInput to be set to first key on right arrow")
	}
	expectedFirst := sshkey.TildePath(mockKeys[0].Path)
	if dlg.IdentityInput.Value() != expectedFirst {
		t.Errorf("expected %q, got %q", expectedFirst, dlg.IdentityInput.Value())
	}

	// Cycle again -> second key
	dlg.Update(tea.KeyMsg{Type: tea.KeyRight})
	expectedSecond := sshkey.TildePath(mockKeys[1].Path)
	if dlg.IdentityInput.Value() != expectedSecond {
		t.Errorf("expected %q, got %q", expectedSecond, dlg.IdentityInput.Value())
	}

	// Cycle again -> empty [None]
	dlg.Update(tea.KeyMsg{Type: tea.KeyRight})
	if dlg.IdentityInput.Value() != "" {
		t.Errorf("expected empty string after cycling back to None, got %q", dlg.IdentityInput.Value())
	}

	// 2. Test opening Key Picker list with 'p'
	dlg.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	if !dlg.keyPickerOpen {
		t.Fatalf("expected keyPickerOpen to be true")
	}

	view := dlg.View()
	if !strings.Contains(view, "Pick Identity File / SSH Key") {
		t.Errorf("expected view to contain picker title, got: %s", view)
	}

	// Navigate to key 1 (index 1) and press Enter
	dlg.Update(tea.KeyMsg{Type: tea.KeyDown})
	if dlg.keyPickerCursor != 1 {
		t.Errorf("expected cursor 1, got %d", dlg.keyPickerCursor)
	}

	dlg.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if dlg.keyPickerOpen {
		t.Errorf("expected keyPickerOpen to be false after selection")
	}
	if dlg.IdentityInput.Value() != expectedFirst {
		t.Errorf("expected %q after picker select, got %q", expectedFirst, dlg.IdentityInput.Value())
	}
}

func TestPickIdentityDialogDirect(t *testing.T) {
	mockKeys := []sshkey.SSHKey{
		{Path: "/Users/testuser/.ssh/id_ed25519", ShortType: "ED25519", Comment: "primary"},
		{Path: "/Users/testuser/.ssh/id_ecdsa", ShortType: "ECDSA", Comment: "secondary"},
	}

	dlg := NewPickIdentityDialog("prod-web", mockKeys)
	if !strings.Contains(dlg.Title, "prod-web") {
		t.Errorf("expected title to contain 'prod-web', got %q", dlg.Title)
	}

	view := dlg.View()
	if !strings.Contains(view, "Select an identity file") || !strings.Contains(view, "[None / Clear Identity File]") {
		t.Errorf("unexpected dialog view content: %s", view)
	}

	// Navigate down to first key (cursor 1)
	dlg.Update(tea.KeyMsg{Type: tea.KeyDown})
	if dlg.Cursor != 1 {
		t.Errorf("expected cursor=1, got %d", dlg.Cursor)
	}

	done, path, cancelled := dlg.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || cancelled {
		t.Errorf("expected done=true, cancelled=false")
	}
	if path != sshkey.TildePath(mockKeys[0].Path) {
		t.Errorf("expected %q, got %q", sshkey.TildePath(mockKeys[0].Path), path)
	}

	// Test Esc cancels
	dlg = NewPickIdentityDialog("prod-web", mockKeys)
	done, _, cancelled = dlg.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if !done || !cancelled {
		t.Errorf("expected done=true, cancelled=true on Esc")
	}
}

func TestAssignKeyToHostDialogDirect(t *testing.T) {
	mockHosts := []sshconfig.HostEntry{
		{Alias: "web-server", HostName: "web.example.com", User: "root"},
		{Alias: "db-server", HostName: "db.example.com", User: "postgres"},
	}
	mockKey := sshkey.SSHKey{
		Path:      "/Users/testuser/.ssh/id_ed25519",
		ShortType: "ED25519",
	}

	dlg := NewAssignKeyToHostDialog(mockKey, mockHosts)
	view := dlg.View()
	if !strings.Contains(view, "web-server") || !strings.Contains(view, "db-server") {
		t.Errorf("expected hosts to be rendered in view: %s", view)
	}

	// Navigate to db-server (cursor 1)
	dlg.Update(tea.KeyMsg{Type: tea.KeyDown})
	done, hostAlias, cancelled := dlg.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || cancelled {
		t.Errorf("expected done=true, cancelled=false")
	}
	if hostAlias != "db-server" {
		t.Errorf("expected 'db-server', got %q", hostAlias)
	}
}

func TestModelPickIdentityShortcut(t *testing.T) {
	hosts := []sshconfig.HostEntry{
		{Alias: "my-app", HostName: "app.example.com", User: "appuser"},
	}
	keys := []sshkey.SSHKey{
		{Path: "/Users/testuser/.ssh/id_ed25519", ShortType: "ED25519", Comment: "deploy"},
	}

	m := New(hosts, "", 100, 30)
	m.SetKeys(keys)
	m.SetActiveTab(TabHosts)

	// Press 'i' on selected host to open pick identity dialog
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !m.IsDialogOpen() || m.activeDialog != DialogPickIdentity {
		t.Fatalf("expected DialogPickIdentity to be active")
	}

	// Select key 1 with Down and Enter
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.IsDialogOpen() {
		t.Errorf("expected dialog to be closed after selection")
	}

	if cmd == nil {
		t.Fatalf("expected AssignIdentityMsg command")
	}

	msg := cmd()
	assignMsg, ok := msg.(AssignIdentityMsg)
	if !ok {
		t.Fatalf("expected AssignIdentityMsg, got %T", msg)
	}

	if assignMsg.Alias != "my-app" || assignMsg.IdentityPath != sshkey.TildePath(keys[0].Path) {
		t.Errorf("unexpected AssignIdentityMsg: %#v", assignMsg)
	}
}

func TestModelAssignKeyShortcut(t *testing.T) {
	hosts := []sshconfig.HostEntry{
		{Alias: "k8s-master", HostName: "10.0.0.1"},
	}
	keys := []sshkey.SSHKey{
		{Path: "/Users/testuser/.ssh/id_rsa_cluster", ShortType: "RSA"},
	}

	m := New(hosts, "", 100, 30)
	m.SetKeys(keys)
	m.SetActiveTab(TabKeys)

	// Press 's' on selected key to assign to host
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if !m.IsDialogOpen() || m.activeDialog != DialogAssignKey {
		t.Fatalf("expected DialogAssignKey to be active")
	}

	// Select host with Enter
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.IsDialogOpen() {
		t.Errorf("expected dialog to be closed after selection")
	}

	if cmd == nil {
		t.Fatalf("expected AssignIdentityMsg command")
	}

	msg := cmd()
	assignMsg, ok := msg.(AssignIdentityMsg)
	if !ok {
		t.Fatalf("expected AssignIdentityMsg, got %T", msg)
	}

	if assignMsg.Alias != "k8s-master" || assignMsg.IdentityPath != sshkey.TildePath(keys[0].Path) {
		t.Errorf("unexpected AssignIdentityMsg: %#v", assignMsg)
	}
}

func TestViewKeyDialog_CopyAction(t *testing.T) {
	mockKey := sshkey.SSHKey{
		Path:        "/Users/testuser/.ssh/id_ed25519",
		PubPath:     "/Users/testuser/.ssh/id_ed25519.pub",
		Type:        "ssh-ed25519",
		ShortType:   "ED25519",
		Fingerprint: "SHA256:1234567890abcdef",
		Comment:     "testuser@host",
		PublicKey:   "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIG5... testuser@host",
	}

	dlg := NewViewKeyDialog(mockKey)
	view := dlg.View()
	if !strings.Contains(view, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIG5... testuser@host") {
		t.Errorf("expected view to contain public key, got %s", view)
	}

	// Press 'c' to copy
	closed := dlg.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	if closed {
		t.Errorf("expected dialog to stay open after copy")
	}
	if !dlg.Copied {
		t.Errorf("expected Copied=true after pressing 'c'")
	}
	if dlg.CopyErr != nil {
		t.Errorf("unexpected CopyErr: %v", dlg.CopyErr)
	}

	viewCopied := dlg.View()
	if !strings.Contains(viewCopied, "Public key copied to clipboard") {
		t.Errorf("expected view to contain copy confirmation toast")
	}

	// Test pressing 'q' closes the dialog
	closed = dlg.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if !closed {
		t.Errorf("expected dialog to close on 'q'")
	}
}

func TestModel_CopyPublicKeyFromKeysList(t *testing.T) {
	keys := []sshkey.SSHKey{
		{
			Path:      "/Users/testuser/.ssh/id_ed25519",
			ShortType: "ED25519",
			Comment:   "deploy@server",
			PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI... deploy@server",
		},
	}

	m := New(nil, "", 100, 30)
	m.SetKeys(keys)
	m.SetActiveTab(TabKeys)

	// Press 'c' on the selected key in the list
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	if cmd == nil {
		t.Fatalf("expected CopyPublicKeyMsg command on pressing 'c'")
	}

	msg := cmd()
	copyMsg, ok := msg.(CopyPublicKeyMsg)
	if !ok {
		t.Fatalf("expected CopyPublicKeyMsg, got %T", msg)
	}

	if copyMsg.Key.Path != keys[0].Path || copyMsg.Key.PublicKey != keys[0].PublicKey {
		t.Errorf("unexpected key in CopyPublicKeyMsg: %#v", copyMsg.Key)
	}
}
