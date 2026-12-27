package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	sftpclient "stui/internal/sftp/client"
	"stui/internal/ssh/master"
	"stui/internal/sshconfig"
	"stui/internal/sshkey"
	"stui/internal/ui/connecting"
	"stui/internal/ui/hostlist"
	"stui/internal/ui/sessionhub"
	"stui/internal/ui/sftpview"
	"stui/internal/ui/shellrunner"
)

func createTestSSHConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	content := `
Host prod-server
    HostName 192.168.1.100
    User admin
    Port 2222

Host staging-server
    HostName 10.0.0.50
    User ubuntu
`
	if err := os.WriteFile(cfgPath, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test ssh config: %v", err)
	}
	return cfgPath
}

func TestAppModel_CreationAndInit(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	if app.ActiveScreen != ScreenHostList {
		t.Errorf("expected initial screen ScreenHostList, got %d", app.ActiveScreen)
	}

	cmd := app.Init()
	if cmd == nil {
		t.Fatal("expected Init to return non-nil batch cmd")
	}

	// Verify header rendering (top bar with STUI/version/ready removed, tabs retained)
	view := app.View()
	if strings.Contains(view, "STUI") || strings.Contains(view, "v1.0.0-test") {
		t.Errorf("expected header top bar with STUI and version to be removed, got %q", view)
	}
	if !strings.Contains(view, "1: Hosts") || !strings.Contains(view, "2: Keys") {
		t.Errorf("expected view to contain tab bar, got %q", view)
	}
	if !strings.Contains(view, "prod-server") {
		t.Errorf("expected view to contain host list item prod-server, got %q", view)
	}
}

func TestAppModel_TargetHostStartup(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0",
		TargetHost: "prod-server",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected active screen ScreenConnecting with TargetHost, got %d", app.ActiveScreen)
	}
	if app.SelectedHost == nil || app.SelectedHost.Alias != "prod-server" {
		t.Fatalf("expected selected host prod-server, got %#v", app.SelectedHost)
	}
}

func TestAppModel_TargetHostNotFound_AddsToExistingConfig(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0",
		TargetHost: "missing-server",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// The missing host should have been added and queued for connecting
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected active screen ScreenConnecting with added TargetHost, got %d", app.ActiveScreen)
	}
	if app.SelectedHost == nil || app.SelectedHost.Alias != "missing-server" {
		t.Fatalf("expected selected host 'missing-server', got %#v", app.SelectedHost)
	}

	// Verify the host list contains the new host
	found := false
	for _, h := range app.HostList.Hosts() {
		if h.Alias == "missing-server" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected HostList to contain 'missing-server'")
	}

	// Verify file content on disk has the new entry
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read updated config file: %v", err)
	}
	if !strings.Contains(string(data), "Host missing-server") {
		t.Errorf("expected config file to contain 'Host missing-server', got:\n%s", string(data))
	}
}

func TestAppModel_TargetHostNotFound_CreatesNewConfigFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ssh", "nonexistent_config")

	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0",
		TargetHost: "deployer@10.50.0.1:8022",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected active screen ScreenConnecting with new TargetHost, got %d", app.ActiveScreen)
	}
	if app.SelectedHost == nil {
		t.Fatal("expected non-nil SelectedHost")
	}
	if app.SelectedHost.Alias != "10.50.0.1" {
		t.Errorf("expected selected host alias '10.50.0.1', got %q", app.SelectedHost.Alias)
	}
	if app.SelectedHost.User != "deployer" {
		t.Errorf("expected selected host user 'deployer', got %q", app.SelectedHost.User)
	}
	if app.SelectedHost.Port != 8022 {
		t.Errorf("expected selected host port 8022, got %d", app.SelectedHost.Port)
	}

	// Check file created
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read created config file: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "Host 10.50.0.1") || !strings.Contains(content, "User deployer") || !strings.Contains(content, "Port 8022") {
		t.Errorf("unexpected config file content:\n%s", content)
	}
}

func TestAppModel_ScreenTransitions(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Host selection triggers ScreenConnecting
	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})

	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected ScreenConnecting after ConnectMsg, got %d", app.ActiveScreen)
	}
	if app.SelectedHost == nil || app.SelectedHost.Alias != "prod-server" {
		t.Fatalf("expected SelectedHost to be prod-server, got %#v", app.SelectedHost)
	}

	// 2. Master connection success triggers ScreenSessionHub
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "prod-server",
			State: master.StateConnected,
		},
	})

	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after StateConnected, got %d", app.ActiveScreen)
	}
	if !strings.Contains(app.ToastMessage, "Connected to prod-server") {
		t.Errorf("expected toast 'Connected to prod-server', got %q", app.ToastMessage)
	}

	// 3. BackToHostListMsg returns to ScreenHostList on the Hosts tab,
	// even when the Keys tab was the last management tab active.
	app.HostList.SetActiveTab(hostlist.TabKeys)
	_, _ = app.Update(sessionhub.BackToHostListMsg{})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after BackToHostListMsg, got %d", app.ActiveScreen)
	}
	if app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Fatalf("expected Hosts tab after BackToHostListMsg, got %d", app.HostList.ActiveTab())
	}

	// 4. SFTP close returns to ScreenSessionHub
	app.ActiveScreen = ScreenSFTP
	_, _ = app.Update(sftpview.CloseSFTPMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after CloseSFTPMsg, got %d", app.ActiveScreen)
	}

	// 5. DisconnectMsg returns to ScreenHostList
	_, _ = app.Update(sessionhub.DisconnectMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after DisconnectMsg, got %d", app.ActiveScreen)
	}
}

func TestAppModel_WindowResizeAndReflow(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	_, _ = app.Update(tea.WindowSizeMsg{Width: 140, Height: 45})
	if app.Width != 140 || app.Height != 45 {
		t.Errorf("expected dimensions 140x45, got %dx%d", app.Width, app.Height)
	}

	rendered := app.View()
	if len(rendered) == 0 {
		t.Fatal("expected non-empty rendered view")
	}
}

func TestAppModel_Toasts(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// Set info toast
	_, _ = app.Update(SetToastMsg{
		Message: "File transfer completed",
		IsError: false,
		Timeout: 50 * time.Millisecond,
	})

	if app.ToastMessage != "File transfer completed" || app.ToastIsError {
		t.Fatalf("unexpected toast state: %s (isError: %v)", app.ToastMessage, app.ToastIsError)
	}

	view := app.View()
	if !strings.Contains(view, "File transfer completed") {
		t.Errorf("expected footer to show toast message, got %q", view)
	}

	// Clear toast after expiry
	time.Sleep(60 * time.Millisecond)
	_, _ = app.Update(ClearToastMsg{})
	if app.ToastMessage != "" {
		t.Errorf("expected toast to be cleared, got %q", app.ToastMessage)
	}
}

func TestAppModel_ShellDropHandling(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	_, _ = app.Update(shellrunner.ShellDropDetectedMsg{
		Host: "prod-server",
		Err:  master.ErrNotRunning,
	})

	if !app.ToastIsError || !strings.Contains(app.ToastMessage, "dropped") {
		t.Errorf("expected drop error toast, got %q (isError: %v)", app.ToastMessage, app.ToastIsError)
	}
}

func TestAppModel_ShutdownIdempotent(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)

	// Multiple calls to Shutdown should not panic or error
	if err := app.Shutdown(); err != nil {
		t.Errorf("unexpected error on first shutdown: %v", err)
	}
	if err := app.Shutdown(); err != nil {
		t.Errorf("unexpected error on second shutdown: %v", err)
	}
}

func TestAppModel_CopyPublicKeyMsg(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	mockKey := sshkey.SSHKey{
		Path:      "/tmp/id_test",
		ShortType: "ED25519",
		PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI123456789 test@test",
	}

	_, _ = app.Update(hostlist.CopyPublicKeyMsg{Key: mockKey})

	if app.ToastIsError {
		t.Errorf("expected non-error toast, got isError=true (%s)", app.ToastMessage)
	}
	if !strings.Contains(app.ToastMessage, "Copied ED25519 public key to clipboard") {
		t.Errorf("unexpected toast message: %q", app.ToastMessage)
	}
}

func TestAppModel_DisconnectAndQuickReconnect(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Initial connect
	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "root", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected ScreenConnecting, got %d", app.ActiveScreen)
	}

	// 2. Connected
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "prod-server",
			State: master.StateConnected,
		},
	})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub, got %d", app.ActiveScreen)
	}

	// 3. User disconnects
	_, _ = app.Update(sessionhub.DisconnectMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after disconnect, got %d", app.ActiveScreen)
	}
	if len(app.Sessions) != 0 {
		t.Fatalf("expected no sessions after disconnect, got %d", len(app.Sessions))
	}

	// 4. Quick reconnect immediately
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected ScreenConnecting on reconnect, got %d", app.ActiveScreen)
	}

	// 5. Reconnect successfully transitions to SessionHub
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "prod-server",
			State: master.StateConnected,
		},
	})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after reconnect, got %d", app.ActiveScreen)
	}
}

func TestAppModel_SessionPaneSwitching(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Establish connected state
	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "root", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "prod-server",
			State: master.StateConnected,
		},
	})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub, got %d", app.ActiveScreen)
	}

	// 2. SFTP Client Ready -> transitions to ScreenSFTP
	mockSFTPClient := &sftpclient.Client{}
	_, _ = app.Update(SFTPClientReadyMsg{
		Host:   "prod-server",
		Client: mockSFTPClient,
	})
	if app.ActiveScreen != ScreenSFTP {
		t.Fatalf("expected ScreenSFTP after SFTPClientReadyMsg, got %d", app.ActiveScreen)
	}
	if app.Sessions["prod-server"] == nil || app.Sessions["prod-server"].SFTPClient != mockSFTPClient {
		t.Fatalf("expected SFTPClient to be set on the session")
	}

	// 3. Switch back to SSH pane via SwitchToSSHPaneMsg
	_, _ = app.Update(sftpview.SwitchToSSHPaneMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after SwitchToSSHPaneMsg, got %d", app.ActiveScreen)
	}
	// Verify SFTPClient is still retained
	if app.Sessions["prod-server"] == nil || app.Sessions["prod-server"].SFTPClient == nil {
		t.Fatalf("expected SFTPClient to be retained across pane switches")
	}

	// 4. Switch to SFTP pane via LaunchSFTPMsg
	_, _ = app.Update(sessionhub.LaunchSFTPMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSFTP {
		t.Fatalf("expected ScreenSFTP after LaunchSFTPMsg, got %d", app.ActiveScreen)
	}

	// 5. Open shell from SFTP pane -> switches to ScreenSessionHub
	_, _ = app.Update(sftpview.OpenShellFromSFTPMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after OpenShellFromSFTPMsg, got %d", app.ActiveScreen)
	}

	// 6. Close SFTP explicitly -> clears SFTPClient and marks the SSH tab active
	_, _ = app.Update(sftpview.CloseSFTPMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after CloseSFTPMsg, got %d", app.ActiveScreen)
	}
	if app.ActiveTabType != TabTypeSSHSession {
		t.Fatalf("expected TabTypeSSHSession active after CloseSFTPMsg, got %d", app.ActiveTabType)
	}
	sshTabFound := false
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeSSHSession && tab.Host == "prod-server" {
			sshTabFound = true
			if !tab.IsActive {
				t.Fatal("expected prod-server SSH tab to be active after CloseSFTPMsg")
			}
		}
	}
	if !sshTabFound {
		t.Fatal("expected prod-server SSH tab to exist")
	}
	if app.Sessions["prod-server"] != nil && app.Sessions["prod-server"].SFTPClient != nil {
		t.Fatalf("expected SFTPClient to be cleared after CloseSFTPMsg")
	}
}

func TestAppModel_SingleConnectionPolicy(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Connect to Server A (prod-server)
	hostA := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: hostA})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "prod-server",
			State: master.StateConnected,
		},
	})
	if app.ActiveScreen != ScreenSessionHub || app.ActiveHost != "prod-server" {
		t.Fatalf("expected prod-server active on ScreenSessionHub, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 2. Launch SFTP for Server A
	mockSFTPA := &sftpclient.Client{}
	_, _ = app.Update(SFTPClientReadyMsg{Host: "prod-server", Client: mockSFTPA})
	if app.ActiveScreen != ScreenSFTP || app.ActiveHost != "prod-server" {
		t.Fatalf("expected prod-server SFTP screen, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 3. Navigate back to Hosts tab without disconnecting Server A
	_, _ = app.Update(SwitchToTabMsg{Index: 0})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList, got %d", app.ActiveScreen)
	}
	if len(app.Sessions) != 1 || app.Sessions["prod-server"] == nil {
		t.Fatalf("expected prod-server session to remain retained in background")
	}

	// 4. Connect to Server B (staging-server): the single-connection policy
	// tears down the existing prod-server session first.
	hostB := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "staging-server", HostName: "10.0.0.50", User: "ubuntu", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: hostB})
	if _, ok := app.Sessions["prod-server"]; ok {
		t.Fatalf("expected prod-server to be disconnected by the single-connection policy")
	}
	if s := stateOf(app, "prod-server"); s != sshconfig.StateDisconnected {
		t.Fatalf("expected prod-server badge Disconnected, got %v", s)
	}
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{
			Host:  "staging-server",
			State: master.StateConnected,
		},
	})
	if app.ActiveScreen != ScreenSessionHub || app.ActiveHost != "staging-server" {
		t.Fatalf("expected staging-server active on ScreenSessionHub, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 5. Launch SFTP for Server B
	mockSFTPB := &sftpclient.Client{}
	_, _ = app.Update(SFTPClientReadyMsg{Host: "staging-server", Client: mockSFTPB})
	if app.ActiveScreen != ScreenSFTP || app.ActiveHost != "staging-server" {
		t.Fatalf("expected staging-server SFTP screen, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 6. Only one server has tabs now (Hosts, Keys, SSH, Shell, SFTP, and the
	// connection-scoped Port Forwards tab at the end)
	tabs := app.Tabs()
	if len(tabs) != 6 {
		t.Fatalf("expected 6 tabs (Hosts + Keys + 3 for the single server + Port Forwards), got %d: %#v", len(tabs), tabs)
	}
	if tabs[0].Title != "Hosts" || tabs[1].Title != "Keys" ||
		tabs[2].Title != "staging-server (SSH)" || tabs[3].Title != "Shell" || tabs[4].Title != "SFTP" ||
		tabs[5].Title != "Port Forwards" || tabs[5].Type != TabTypeForwards || tabs[5].Host != "staging-server" {
		t.Fatalf("unexpected tab layout: %#v", tabs)
	}

	view := app.View()
	if !strings.Contains(view, "1: Hosts") || !strings.Contains(view, "2: Keys") || !strings.Contains(view, "3: staging-server (SSH)") {
		t.Errorf("expected view to contain single-server tab bar, got %q", view)
	}
	if strings.Contains(view, "prod-server (SSH)") {
		t.Errorf("expected no prod-server tabs after policy disconnect, got %q", view)
	}

	// 7. Reconnecting to the already-disconnected prod-server works again
	_, _ = app.Update(SwitchToTabMsg{Index: 0})
	_, _ = app.Update(hostlist.ConnectMsg{Host: hostA})
	if app.ActiveScreen != ScreenConnecting || app.connectingHost != "prod-server" {
		t.Fatalf("expected connecting screen for prod-server, got screen=%d host=%s", app.ActiveScreen, app.connectingHost)
	}
	if _, ok := app.Sessions["staging-server"]; ok {
		t.Fatalf("expected staging-server to be disconnected when reconnecting to prod-server")
	}
}

func TestAppModel_ForwardsTabOwnsTextKeys(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	// Establish a (mock) connection so the Port Forwards tab exists.
	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})

	// Switch to the Port Forwards tab.
	var fwIndex int
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeForwards {
			fwIndex = tab.Index
		}
	}
	if fwIndex == 0 {
		t.Fatal("expected a Port Forwards tab while connected")
	}
	_, _ = app.Update(SwitchToTabMsg{Index: fwIndex})
	if app.HostList.ActiveTab() != hostlist.TabForwards {
		t.Fatalf("expected TabForwards active, got %v", app.HostList.ActiveTab())
	}

	// Open the add-rule form, move to the Listen field and type "localhost":
	// the 'h' must reach the text field instead of toggling help.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	for _, r := range "localhost" {
		_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if view := app.View(); !strings.Contains(view, "localhost") {
		t.Errorf("expected typed text in the Listen field, got:\n%s", view)
	}

	// Digits typed into a field (e.g. port "9000") must not switch tabs.
	for _, r := range "9000" {
		_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if app.HostList.ActiveTab() != hostlist.TabForwards {
		t.Errorf("digit keys must not navigate tabs on the Port Forwards tab, got %v", app.HostList.ActiveTab())
	}
	if view := app.View(); !strings.Contains(view, "localhost9000") {
		t.Errorf("expected digits appended to the field, got:\n%s", view)
	}
}

func TestAppModel_ForwardsTabListModeDigitNavigation(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})

	var fwIndex int
	for _, tab := range app.Tabs() {
		if tab.Type == TabTypeForwards {
			fwIndex = tab.Index
		}
	}
	_, _ = app.Update(SwitchToTabMsg{Index: fwIndex})

	// In the rule LIST view (no form open) digits navigate tabs like on any
	// other screen: '1' goes back to Hosts.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Fatalf("digit navigation should work in the forwards list view, tab=%v", app.HostList.ActiveTab())
	}

	// And back to the forwards tab, opening the form: digits must NOT
	// navigate there since they are typeable text.
	_, _ = app.Update(SwitchToTabMsg{Index: fwIndex})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if app.HostList.ActiveTab() != hostlist.TabForwards {
		t.Fatalf("digit while the rule form is open must not navigate, tab=%v", app.HostList.ActiveTab())
	}
}

func TestAppModel_TabsWhenNotConnected(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Check initial tabs when not connected: the Port Forwards tab is
	// connection-scoped and therefore absent.
	tabs := app.Tabs()
	if len(tabs) != 2 {
		t.Fatalf("expected 2 tabs when not connected (Hosts, Keys), got %d: %#v", len(tabs), tabs)
	}
	if tabs[0].Title != "Hosts" || tabs[1].Title != "Keys" {
		t.Fatalf("expected tabs 'Hosts' and 'Keys', got %#v", tabs)
	}
	if !tabs[0].IsActive || tabs[1].IsActive {
		t.Fatalf("expected Hosts tab to be active initially, got %#v", tabs)
	}

	// 2. Check header view contains both tabs
	view := app.View()
	if !strings.Contains(view, "1: Hosts") || !strings.Contains(view, "2: Keys") {
		t.Fatalf("expected view to render '1: Hosts' and '2: Keys' tabs, got:\n%s", view)
	}
	if strings.Contains(view, "Port Forwards") {
		t.Fatalf("expected no Port Forwards tab without a connection, got:\n%s", view)
	}

	// 3. Switch to Keys tab via Tab key
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	tabs = app.Tabs()
	if tabs[0].IsActive || !tabs[1].IsActive {
		t.Fatalf("expected Keys tab to be active after pressing Tab, got %#v", tabs)
	}

	// 4. Switch back via NextTab (cycles to Hosts)
	_, _ = app.Update(NextScreenMsg{})
	tabs = app.Tabs()
	if !tabs[0].IsActive || tabs[1].IsActive {
		t.Fatalf("expected Hosts tab to be active after NextScreenMsg, got %#v", tabs)
	}
}

func TestAppModel_TmuxTabAvailability(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})

	// Before the probe result arrives: no tmux tab (Hosts, Keys, SSH, Shell,
	// SFTP, plus the connection-scoped Port Forwards tab at the end).
	if tabs := app.Tabs(); len(tabs) != 6 {
		t.Fatalf("expected 6 tabs before tmux probe result, got %d: %#v", len(tabs), tabs)
	}
	if last := app.Tabs(); last[len(last)-1].Title != "Port Forwards" {
		t.Fatalf("expected Port Forwards tab last, got %#v", last)
	}

	// Probe reports tmux available: a "Tmux" tab appears after
	// the Port Forwards tab, keeping Tmux last.
	_, _ = app.Update(shellrunner.TmuxAvailableMsg{Host: "prod-server", Available: true})
	tabs := app.Tabs()
	if len(tabs) != 7 {
		t.Fatalf("expected 7 tabs after positive tmux probe, got %d: %#v", len(tabs), tabs)
	}
	if tabs[5].Title != "Port Forwards" {
		t.Fatalf("expected Port Forwards tab at 6 before tmux, got %#v", tabs[5])
	}
	tmuxTab := tabs[6]
	if tmuxTab.Type != TabTypeTmux || tmuxTab.Title != "Tmux" || tmuxTab.Host != "prod-server" {
		t.Fatalf("unexpected tmux tab: %#v", tmuxTab)
	}
	if !strings.Contains(app.View(), "7: Tmux") {
		t.Errorf("expected header to render the tmux tab, got %q", app.View())
	}

	// The hub panel exposes the [T] Tmux action for the probed host.
	if !strings.Contains(app.View(), "[T] Tmux") {
		t.Errorf("expected session hub to render the [T] Tmux action, got %q", app.View())
	}

	// A negative probe for a (hypothetical) other host leaves the tab set alone.
	_, _ = app.Update(shellrunner.TmuxAvailableMsg{Host: "staging-server", Available: false})
	if tabs := app.Tabs(); len(tabs) != 7 {
		t.Fatalf("expected tab set unchanged by unrelated probe, got %d", len(tabs))
	}
}

func TestAppModel_TmuxSessionSwitcher(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})
	_, _ = app.Update(shellrunner.TmuxAvailableMsg{Host: "prod-server", Available: true})

	sess := app.Sessions["prod-server"]
	if sess == nil {
		t.Fatal("expected session for prod-server")
	}

	// Session list arrival populates the switcher and heals the current name.
	sess.TmuxCurrent = "gone"
	_, _ = app.Update(shellrunner.TmuxSessionsMsg{Host: "prod-server", Sessions: []string{"stui", "work"}})
	if len(sess.TmuxSessions) != 2 || sess.TmuxSessions[1] != "work" {
		t.Fatalf("unexpected session list: %v", sess.TmuxSessions)
	}
	if sess.TmuxCurrent != "stui" {
		t.Fatalf("expected current to heal to first session, got %q", sess.TmuxCurrent)
	}

	// F7/F9 navigation wraps around the list. The remote command fails (no
	// live master in tests) but reports the target via Current.
	sess.TmuxCurrent = "stui"
	if cmd := app.tmuxSwitchBy(sess, -1); cmd == nil {
		t.Fatal("expected switch cmd for prev")
	} else if res, ok := cmd().(shellrunner.TmuxActionResultMsg); !ok || res.Current != "work" {
		t.Fatalf("expected prev to wrap to 'work', got %#v", cmd())
	}
	if cmd := app.tmuxSwitchBy(sess, 1); cmd == nil {
		t.Fatal("expected switch cmd for next")
	} else if res := cmd().(shellrunner.TmuxActionResultMsg); res.Current != "work" {
		t.Fatalf("expected next to reach 'work', got %q", res.Current)
	}

	// A single-session list offers no navigation.
	sess.TmuxSessions = []string{"stui"}
	if cmd := app.tmuxSwitchBy(sess, 1); cmd != nil {
		t.Fatalf("expected nil cmd with only one session, got %#v", cmd())
	}

	// Action results update the tracked current session.
	sess.TmuxSessions = []string{"stui", "work"}
	_, _ = app.Update(shellrunner.TmuxActionResultMsg{Host: "prod-server", Current: "work"})
	if sess.TmuxCurrent != "work" {
		t.Fatalf("expected current 'work' after action result, got %q", sess.TmuxCurrent)
	}
}

func TestAppModel_TmuxNameDialog(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})
	sess := app.Sessions["prod-server"]

	_ = app.openTmuxNameDialog("")
	if !app.tmuxDialog {
		t.Fatal("expected tmux name dialog to open")
	}

	// Invalid names keep the dialog open.
	app.tmuxInput.SetValue("bad.name")
	if _, ok := app.submitTmuxNameDialog(sess); ok {
		t.Fatal("expected invalid name to be rejected")
	}
	if !app.tmuxDialog {
		t.Fatal("expected dialog to stay open on invalid name")
	}

	// Valid name closes the dialog and kicks off creation.
	app.tmuxInput.SetValue("work")
	cmd, ok := app.submitTmuxNameDialog(sess)
	if !ok {
		t.Fatal("expected valid name to be accepted")
	}
	if app.tmuxDialog {
		t.Fatal("expected dialog to close after submit")
	}
	if cmd == nil {
		t.Fatal("expected creation cmd after submit")
	}
	if res := cmd().(shellrunner.TmuxActionResultMsg); res.Current != "work" {
		t.Fatalf("expected creation cmd to target 'work', got %q", res.Current)
	}

	// Esc closes without action.
	_ = app.openTmuxNameDialog("")
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.tmuxDialog {
		t.Fatal("expected esc to close the dialog")
	}
}

func TestAppModel_TmuxRenameDialog(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})
	sess := app.Sessions["prod-server"]

	// Rename mode pre-fills the input with the current session name.
	_ = app.openTmuxNameDialog("stui")
	if !app.tmuxDialog || app.tmuxRenameTarget != "stui" {
		t.Fatalf("expected rename dialog for 'stui', got open=%v target=%q", app.tmuxDialog, app.tmuxRenameTarget)
	}
	if app.tmuxInput.Value() != "stui" {
		t.Fatalf("expected input pre-filled with 'stui', got %q", app.tmuxInput.Value())
	}

	// Submitting the unchanged name is a no-op (no remote command).
	app.tmuxInput.SetValue("stui")
	if cmd, ok := app.submitTmuxNameDialog(sess); !ok || cmd != nil {
		t.Fatalf("expected no-op for unchanged name, got cmd=%v ok=%v", cmd, ok)
	}

	// A new name triggers a rename whose result carries the new current name.
	_ = app.openTmuxNameDialog("stui")
	app.tmuxInput.SetValue("renamed")
	cmd, ok := app.submitTmuxNameDialog(sess)
	if !ok {
		t.Fatal("expected rename to be accepted")
	}
	if app.tmuxDialog || app.tmuxRenameTarget != "" {
		t.Fatalf("expected dialog state cleared after submit, got open=%v target=%q", app.tmuxDialog, app.tmuxRenameTarget)
	}
	if cmd == nil {
		t.Fatal("expected rename cmd after submit")
	}
	if res := cmd().(shellrunner.TmuxActionResultMsg); res.Current != "renamed" {
		t.Fatalf("expected rename cmd to report 'renamed', got %q", res.Current)
	}
}

func TestAppModel_TmuxSessionListTicker(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})
	sess := app.Sessions["prod-server"]

	// Without a live tmux client the tick refreshes nothing and stops the
	// ticker.
	app.tmuxTickerOn = true
	_, cmd := app.Update(tmuxTickMsg{})
	if app.tmuxTickerOn {
		t.Fatal("expected ticker to stop when no tmux client is attached")
	}
	if cmd != nil {
		t.Fatalf("expected no cmd without a live tmux client, got %v", cmd)
	}

	// With a live tmux client the tick refreshes the list and re-arms.
	// A zero-value terminal reads as "not exited", which is all the tick
	// handler and shutdown path check.
	sess.Tmux = &shellrunner.EmbeddedShell{EmbeddedTerminal: &shellrunner.EmbeddedTerminal{}}
	app.tmuxTickerOn = true
	_, cmd = app.Update(tmuxTickMsg{})
	if !app.tmuxTickerOn {
		t.Fatal("expected ticker to stay armed while a tmux client is attached")
	}
	if cmd == nil {
		t.Fatal("expected refresh + re-arm cmds with a live tmux client")
	}
	sess.Tmux = nil
}

func TestAppModel_TmuxSessionMenu(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	_, _ = app.Update(hostlist.ConnectMsg{Host: host})
	_, _ = app.Update(MasterStateMsg{
		Update: master.StateUpdate{Host: "prod-server", State: master.StateConnected},
	})
	sess := app.Sessions["prod-server"]
	sess.TmuxSessions = []string{"stui", "work", "logs"}
	sess.TmuxCurrent = "stui"
	// Fabricate a focused tmux tab: a zero-value terminal reads as "not
	// exited", which is all the key routing checks.
	sess.Tmux = &shellrunner.EmbeddedShell{EmbeddedTerminal: &shellrunner.EmbeddedTerminal{}}
	app.ActiveHost = "prod-server"
	app.ActiveScreen = ScreenSessionHub
	app.ActiveTabType = TabTypeTmux

	// F5 opens the menu with the attached session highlighted.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyF5})
	if !app.tmuxMenu {
		t.Fatal("expected F5 to open the tmux session menu")
	}
	if app.tmuxMenuIdx != 0 {
		t.Fatalf("expected highlight on attached session (idx 0), got %d", app.tmuxMenuIdx)
	}

	// w/s and arrow keys move the highlight; it wraps at the edges.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if app.tmuxMenuIdx != 1 {
		t.Fatalf("expected 's' to move down to idx 1, got %d", app.tmuxMenuIdx)
	}
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyDown})
	if app.tmuxMenuIdx != 2 {
		t.Fatalf("expected down arrow to move to idx 2, got %d", app.tmuxMenuIdx)
	}
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if app.tmuxMenuIdx != 0 {
		t.Fatalf("expected 'd' to wrap to idx 0, got %d", app.tmuxMenuIdx)
	}
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	if app.tmuxMenuIdx != 2 {
		t.Fatalf("expected 'w' to wrap up to idx 2, got %d", app.tmuxMenuIdx)
	}

	// Enter attaches the highlighted session and closes the menu.
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if app.tmuxMenu {
		t.Fatal("expected menu to close on enter")
	}
	if cmd == nil {
		t.Fatal("expected switch cmd on enter")
	}

	// F5 toggles the menu closed without switching.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyF5})
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyF5})
	if app.tmuxMenu {
		t.Fatal("expected F5 to close the menu")
	}

	// A list refresh shrinking below the highlight clamps the cursor.
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyF5})
	app.tmuxMenuIdx = 2
	_, _ = app.Update(shellrunner.TmuxSessionsMsg{Host: "prod-server", Sessions: []string{"stui"}})
	if app.tmuxMenuIdx != 0 {
		t.Fatalf("expected highlight clamped to idx 0 after shrink, got %d", app.tmuxMenuIdx)
	}
	sess.Tmux = nil
}

func TestAppModel_WindowResize(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	sizes := []struct {
		w, h int
	}{
		{120, 40},
		{100, 30},
		{80, 24},
		{60, 20},
		{40, 15},
	}

	for _, sz := range sizes {
		_, _ = app.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		view := app.View()
		if view == "" {
			t.Errorf("expected non-empty view for %dx%d", sz.w, sz.h)
		}
		if app.Width != sz.w || app.Height != sz.h {
			t.Errorf("expected dimensions %dx%d, got %dx%d", sz.w, sz.h, app.Width, app.Height)
		}
	}
}

func TestAppModel_HelpToggleAndKeyListFooter(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Initial Hosts view footer
	view := app.View()
	if !strings.Contains(view, "connect") || !strings.Contains(view, "add host") {
		t.Errorf("expected hostlist shortcuts in footer, got:\n%s", view)
	}

	// 2. Toggle help with 'h'
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	view = app.View()
	if !strings.Contains(view, "delete") {
		t.Errorf("expected expanded help view after 'h', got:\n%s", view)
	}

	// Toggle back with 'h'
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})

	// 3. Switch to Keys tab (Tab) and check footer shows key commands (gen key, import yubikey, etc.)
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	view = app.View()
	if !strings.Contains(view, "gen key") || !strings.Contains(view, "import yubikey") {
		t.Errorf("expected keylist shortcuts (gen key, import yubikey) in footer, got:\n%s", view)
	}

	// 4. Press 'i' to open import yubikey dialog
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !app.HostList.IsDialogOpen() {
		t.Fatalf("expected dialog to open after pressing 'i'")
	}
	view = app.View()
	if !strings.Contains(view, "Import SSH Keys from YubiKey") {
		t.Errorf("expected Import SSH Keys from YubiKey dialog in view, got:\n%s", view)
	}
}

func TestAppModel_ImportYubiKeyMsg(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app := New(cfg)
	defer func() {
		_ = app.Shutdown()
	}()

	tmpDir := t.TempDir()

	// 1. Dispatch ImportYubiKeyMsg
	_, cmd := app.Update(hostlist.ImportYubiKeyMsg{
		Options: sshkey.ImportYubiKeyOptions{
			Mode:      "fido2",
			KeyType:   "ed25519-sk",
			TargetDir: tmpDir,
		},
	})

	if cmd == nil {
		t.Fatalf("expected tea.ExecProcess command from ImportYubiKeyMsg")
	}

	// 2. Dispatch ImportYubiKeyFinishedMsg (success)
	_, cmdFinished := app.Update(ImportYubiKeyFinishedMsg{Err: nil})
	if cmdFinished == nil {
		t.Fatalf("expected reload command after ImportYubiKeyFinishedMsg")
	}
	if !strings.Contains(app.ToastMessage, "completed") && !strings.Contains(app.ToastMessage, "finished") {
		t.Errorf("expected success toast message, got %q", app.ToastMessage)
	}

	// 3. Dispatch ImportYubiKeyFinishedMsg (error)
	_, _ = app.Update(ImportYubiKeyFinishedMsg{Err: errors.New("failed with code 1")})
	if !app.ToastIsError {
		t.Errorf("expected error toast for failed import")
	}
}

// TestAppModel_ConnectAbortAndHangup covers the connecting-screen escape
// hatches: hanging up mid-connect, a failed ssh launch, and q/esc both
// cancelling the attempt instead of stranding the user on the spinner.
func TestAppModel_ConnectAbortAndHangup(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	app := New(AppConfig{ConfigPath: cfgPath})
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{StrictHostKeyChecking: "no", Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
	connect := func() {
		t.Helper()
		_, _ = app.Update(hostlist.ConnectMsg{Host: host})
		if app.ActiveScreen != ScreenConnecting {
			t.Fatalf("expected ScreenConnecting, got %d", app.ActiveScreen)
		}
	}

	// 1. Process hangs up mid-connect: leave the connecting screen.
	connect()
	_, _ = app.Update(MasterStateMsg{Update: master.StateUpdate{
		Host:  "prod-server",
		State: master.StateDisconnected,
	}})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after hangup during connect, got %d", app.ActiveScreen)
	}
	if !strings.Contains(app.ToastMessage, "Connection failed") {
		t.Errorf("expected failure toast after hangup, got %q", app.ToastMessage)
	}

	// 2. ssh launch failure (ConnectionFailedMsg) must not strand the screen.
	connect()
	_, _ = app.Update(connecting.ConnectionFailedMsg{Host: "prod-server", Err: errors.New("boom")})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after ConnectionFailedMsg, got %d", app.ActiveScreen)
	}
	if !strings.Contains(app.ToastMessage, "boom") {
		t.Errorf("expected toast to mention the error, got %q", app.ToastMessage)
	}

	// 3. q is not a global binding: on the connecting screen it must be
	// ignored (the attempt stays alive, no cmd returned).
	connect()
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd != nil {
		t.Fatalf("expected q to be ignored on connecting screen, got cmd %#v", cmd)
	}
	if app.ActiveScreen != ScreenConnecting {
		t.Fatalf("expected to stay on ScreenConnecting after q, got %d", app.ActiveScreen)
	}

	// 4. esc cancels the attempt.
	connect()
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected cancel cmd for esc on connecting screen")
	}
	cancelMsg, ok := cmd().(connecting.CancelConnectMsg)
	if !ok || cancelMsg.Host != "prod-server" {
		t.Fatalf("expected CancelConnectMsg for prod-server from esc, got %#v", cmd())
	}
	_, cmd = app.Update(cancelMsg)
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after esc cancel, got %d", app.ActiveScreen)
	}
	if cmd != nil {
		_ = cmd()
	}
}
