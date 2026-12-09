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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Host selection triggers ScreenConnecting
	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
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

	// 3. BackToHostListMsg returns to ScreenHostList
	_, _ = app.Update(sessionhub.BackToHostListMsg{})
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after BackToHostListMsg, got %d", app.ActiveScreen)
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}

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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Initial connect
	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "root", Port: 22}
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
	if app.ActiveSession != nil {
		t.Fatalf("expected ActiveSession to be nil after disconnect")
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Establish connected state
	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "root", Port: 22}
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
	if app.SFTPClient != mockSFTPClient {
		t.Fatalf("expected SFTPClient to be set on AppModel")
	}

	// 3. Switch back to SSH pane via SwitchToSSHPaneMsg
	_, _ = app.Update(sftpview.SwitchToSSHPaneMsg{Host: "prod-server"})
	if app.ActiveScreen != ScreenSessionHub {
		t.Fatalf("expected ScreenSessionHub after SwitchToSSHPaneMsg, got %d", app.ActiveScreen)
	}
	// Verify SFTPClient is still retained
	if app.SFTPClient == nil {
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
	if app.SFTPClient != nil {
		t.Fatalf("expected SFTPClient to be cleared after CloseSFTPMsg")
	}
}

func TestAppModel_MultiServerConcurrentSessions(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{ConfigPath: cfgPath}

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Connect to Server A (prod-server)
	hostA := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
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

	// 4. Connect to Server B (staging-server)
	hostB := sshconfig.HostEntry{Alias: "staging-server", HostName: "10.0.0.50", User: "ubuntu", Port: 22}
	_, _ = app.Update(hostlist.ConnectMsg{Host: hostB})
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

	// 6. Verify tabs across multiple servers and screens (Hosts, Keys, SSH, Shell, SFTP per server)
	tabs := app.Tabs()
	if len(tabs) != 8 {
		t.Fatalf("expected 8 tabs (Hosts + Keys + 3 per server), got %d: %#v", len(tabs), tabs)
	}
	if tabs[0].Title != "Hosts" || tabs[1].Title != "Keys" ||
		tabs[2].Title != "prod-server (SSH)" || tabs[3].Title != "prod-server (Shell)" || tabs[4].Title != "prod-server (SFTP)" ||
		tabs[5].Title != "staging-server (SSH)" || tabs[6].Title != "staging-server (Shell)" || tabs[7].Title != "staging-server (SFTP)" {
		t.Fatalf("unexpected tab layout: %#v", tabs)
	}

	// Verify Header rendering includes tab bar
	view := app.View()
	if !strings.Contains(view, "1: Hosts") || !strings.Contains(view, "2: Keys") || !strings.Contains(view, "3: prod-server (SSH)") || !strings.Contains(view, "8: staging-server (SFTP)") {
		t.Errorf("expected view to contain multi-server unstacked tab bar, got %q", view)
	}

	// 7. Test cycling tabs via NextTab / PrevTab
	// Current is tab 8 (staging-server SFTP, index 7). NextTab should wrap to tab 1 (Hosts, index 0)
	_, _ = app.Update(NextScreenMsg{})
	if app.ActiveScreen != ScreenHostList || app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Fatalf("expected next tab to be ScreenHostList TabHosts, got screen=%d tab=%v", app.ActiveScreen, app.HostList.ActiveTab())
	}

	// NextTab to tab 2 (Keys)
	_, _ = app.Update(NextScreenMsg{})
	if app.ActiveScreen != ScreenHostList || app.HostList.ActiveTab() != hostlist.TabKeys {
		t.Fatalf("expected next tab to be Keys tab, got screen=%d tab=%v", app.ActiveScreen, app.HostList.ActiveTab())
	}

	// NextTab to tab 3 (prod-server SSH)
	_, _ = app.Update(NextScreenMsg{})
	if app.ActiveScreen != ScreenSessionHub || app.ActiveHost != "prod-server" {
		t.Fatalf("expected prod-server SSH, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// NextTab to tab 4 (prod-server Shell)
	_, _ = app.Update(NextScreenMsg{})
	// NextTab to tab 5 (prod-server SFTP)
	_, _ = app.Update(NextScreenMsg{})
	if app.ActiveScreen != ScreenSFTP || app.ActiveHost != "prod-server" {
		t.Fatalf("expected prod-server SFTP, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// Test Number Key Direct Switching: '1' -> Hosts, '2' -> Keys, '5' -> prod-server SFTP
	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if app.ActiveScreen != ScreenHostList || app.HostList.ActiveTab() != hostlist.TabHosts {
		t.Fatalf("expected key '1' to switch to Hosts, got screen=%d", app.ActiveScreen)
	}

	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if app.ActiveScreen != ScreenHostList || app.HostList.ActiveTab() != hostlist.TabKeys {
		t.Fatalf("expected key '2' to switch to Keys, got screen=%d", app.ActiveScreen)
	}

	_, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	if app.ActiveScreen != ScreenSFTP || app.ActiveHost != "prod-server" {
		t.Fatalf("expected key '5' to switch to prod-server SFTP, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 8. Test selecting prod-server from HostList switches directly to existing active session
	_, _ = app.Update(SwitchToTabMsg{Index: 0}) // Switch to Hosts tab
	_, _ = app.Update(hostlist.ConnectMsg{Host: hostA})
	if app.ActiveScreen != ScreenSFTP || app.ActiveHost != "prod-server" {
		t.Fatalf("expected quick switch to prod-server active SFTP screen from hostlist, got screen=%d host=%s", app.ActiveScreen, app.ActiveHost)
	}

	// 9. Disconnect staging-server: prod-server remains connected and intact
	_, _ = app.Update(sessionhub.DisconnectMsg{Host: "staging-server"})
	if len(app.Sessions) != 1 || app.Sessions["prod-server"] == nil {
		t.Fatalf("expected prod-server to remain active after staging-server disconnect")
	}
	if app.ActiveHost != "prod-server" {
		t.Fatalf("expected active host to fallback to prod-server, got %s", app.ActiveHost)
	}
}

func TestAppModel_TabsWhenNotConnected(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() {
		_ = app.Shutdown()
	}()

	// 1. Check initial tabs when not connected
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

func TestAppModel_WindowResize(t *testing.T) {
	cfgPath := createTestSSHConfig(t)
	cfg := AppConfig{
		ConfigPath: cfgPath,
		Version:    "v1.0.0-test",
	}

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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

	app, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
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
	app, err := New(AppConfig{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	defer func() { _ = app.Shutdown() }()

	host := sshconfig.HostEntry{Alias: "prod-server", HostName: "192.168.1.100", User: "admin", Port: 2222}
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

	// 3. q on the connecting screen cancels the attempt.
	connect()
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("expected cancel cmd for q on connecting screen")
	}
	cancelMsg, ok := cmd().(connecting.CancelConnectMsg)
	if !ok || cancelMsg.Host != "prod-server" {
		t.Fatalf("expected CancelConnectMsg for prod-server, got %#v", cmd())
	}
	_, cmd = app.Update(cancelMsg)
	if app.ActiveScreen != ScreenHostList {
		t.Fatalf("expected ScreenHostList after cancel, got %d", app.ActiveScreen)
	}
	if cmd == nil {
		t.Fatal("expected async master-stop cmd from CancelConnectMsg")
	}
	_ = cmd() // run the async stop so it doesn't leak

	// 4. esc still cancels too.
	connect()
	_, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected cancel cmd for esc on connecting screen")
	}
	if cancelMsg, ok := cmd().(connecting.CancelConnectMsg); !ok || cancelMsg.Host != "prod-server" {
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
