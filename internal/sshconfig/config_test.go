package sshconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseBasicConfig(t *testing.T) {
	configContent := `
# Production host
Host prod-web
    HostName 192.168.1.100
    User prodadmin
    Port 22
    IdentityFile ~/.ssh/id_ed25519_prod

# Staging host with custom port
Host staging
    HostName staging.internal.example.com
    Port 2200

# Minimal host (falls back to alias, global port 2222, global user devuser)
Host db01

# Global defaults
Host *
    User devuser
    Port 2222
    ServerAliveInterval 30
`

	cfg, err := LoadConfigFromString(configContent)
	if err != nil {
		t.Fatalf("LoadConfigFromString failed: %v", err)
	}

	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}

	if len(hosts) != 3 {
		t.Fatalf("expected 3 hosts (excluding '*'), got %d", len(hosts))
	}

	// 1. prod-web
	prod := hosts[0]
	if prod.Alias != "prod-web" {
		t.Errorf("expected alias 'prod-web', got %q", prod.Alias)
	}
	if prod.HostName != "192.168.1.100" {
		t.Errorf("expected hostname '192.168.1.100', got %q", prod.HostName)
	}
	if prod.User != "prodadmin" {
		t.Errorf("expected user 'prodadmin', got %q", prod.User)
	}
	if prod.Port != 22 {
		t.Errorf("expected port 22, got %d", prod.Port)
	}
	if len(prod.IdentityFiles) != 1 {
		t.Fatalf("expected 1 identity file, got %d", len(prod.IdentityFiles))
	}

	// 2. staging
	stg := hosts[1]
	if stg.Alias != "staging" {
		t.Errorf("expected alias 'staging', got %q", stg.Alias)
	}
	if stg.HostName != "staging.internal.example.com" {
		t.Errorf("expected hostname 'staging.internal.example.com', got %q", stg.HostName)
	}
	if stg.User != "devuser" { // inherited from Host *
		t.Errorf("expected user 'devuser', got %q", stg.User)
	}
	if stg.Port != 2200 {
		t.Errorf("expected port 2200, got %d", stg.Port)
	}

	// 3. db01
	db := hosts[2]
	if db.Alias != "db01" {
		t.Errorf("expected alias 'db01', got %q", db.Alias)
	}
	if db.HostName != "db01" {
		t.Errorf("expected hostname 'db01', got %q", db.HostName)
	}
	if db.User != "devuser" {
		t.Errorf("expected user 'devuser', got %q", db.User)
	}
	if db.Port != 2222 {
		t.Errorf("expected port 2222, got %d", db.Port)
	}
}

func TestProxyJumpCascading(t *testing.T) {
	configContent := `
Host bastion
    HostName bastion.example.com
    User jumpuser
    Port 2222

Host internal-service
    HostName 10.0.1.50
    User appuser
    ProxyJump bastion

Host deep-service
    HostName 10.0.2.100
    User root
    ProxyJump internal-service
`

	cfg, err := LoadConfigFromString(configContent)
	if err != nil {
		t.Fatalf("LoadConfigFromString failed: %v", err)
	}

	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}

	if len(hosts) != 3 {
		t.Fatalf("expected 3 hosts, got %d", len(hosts))
	}

	var deep *HostEntry
	for i := range hosts {
		if hosts[i].Alias == "deep-service" {
			deep = &hosts[i]
		}
	}

	if deep == nil {
		t.Fatalf("deep-service not found")
	}
	if deep.ProxyJump != "internal-service" {
		t.Errorf("expected ProxyJump 'internal-service', got %q", deep.ProxyJump)
	}
	if deep.Target() != "root@10.0.2.100" {
		t.Errorf("expected target 'root@10.0.2.100', got %q", deep.Target())
	}
}

func TestWildcardPatternsExcludedFromHostList(t *testing.T) {
	configContent := `
Host *.internal.net
    User clusteruser
    Port 22

Host !bastion *
    ForwardAgent no

Host ??.example.com
    StrictHostKeyChecking no

Host valid-node
    HostName node1.internal.net
`

	cfg, err := LoadConfigFromString(configContent)
	if err != nil {
		t.Fatalf("LoadConfigFromString failed: %v", err)
	}

	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}

	if len(hosts) != 1 {
		t.Fatalf("expected exactly 1 concrete host, got %d", len(hosts))
	}
	if hosts[0].Alias != "valid-node" {
		t.Errorf("expected 'valid-node', got %q", hosts[0].Alias)
	}
	if hosts[0].HostName != "node1.internal.net" {
		t.Errorf("expected 'node1.internal.net', got %q", hosts[0].HostName)
	}
}

func TestIncludeDirective(t *testing.T) {
	tempDir := t.TempDir()
	configD := filepath.Join(tempDir, "config.d")
	if err := os.MkdirAll(configD, 0700); err != nil {
		t.Fatalf("failed to create config.d: %v", err)
	}

	file1 := filepath.Join(configD, "web.conf")
	if err := os.WriteFile(file1, []byte("Host web-server\n  HostName web.example.org\n  Port 443\n"), 0600); err != nil {
		t.Fatalf("failed to write web.conf: %v", err)
	}

	file2 := filepath.Join(configD, "db.conf")
	if err := os.WriteFile(file2, []byte("Host db-server\n  HostName db.example.org\n  User postgres\n"), 0600); err != nil {
		t.Fatalf("failed to write db.conf: %v", err)
	}

	mainConfig := filepath.Join(tempDir, "config")
	mainContent := `
Include ` + configD + `/*

Host main-bastion
  HostName jump.example.org
`
	if err := os.WriteFile(mainConfig, []byte(mainContent), 0600); err != nil {
		t.Fatalf("failed to write main config: %v", err)
	}

	cfg, err := LoadConfig(mainConfig)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}

	if len(hosts) != 3 {
		t.Fatalf("expected 3 hosts from main and included files, got %d", len(hosts))
	}

	hostMap := make(map[string]HostEntry)
	for _, h := range hosts {
		hostMap[h.Alias] = h
	}

	if _, ok := hostMap["main-bastion"]; !ok {
		t.Errorf("expected 'main-bastion' in host list")
	}
	if web, ok := hostMap["web-server"]; !ok {
		t.Errorf("expected 'web-server' in host list")
	} else if web.Port != 443 {
		t.Errorf("expected web-server port 443, got %d", web.Port)
	}
	if db, ok := hostMap["db-server"]; !ok {
		t.Errorf("expected 'db-server' in host list")
	} else if db.User != "postgres" {
		t.Errorf("expected db-server user postgres, got %q", db.User)
	}
}

func TestEdgeCasesFormatting(t *testing.T) {
	configContent := `
# Comment with special characters = : !
    
    # Indented comment
Host     spaced-host   
    HostName=spaced.example.com
    Port = 8022   
    User   =   spaceduser   
    IdentityFile = ~/.ssh/id_rsa_spaced  

Host host-with-tabs
	HostName	tabs.example.com
	Port	9022
`

	cfg, err := LoadConfigFromString(configContent)
	if err != nil {
		t.Fatalf("LoadConfigFromString failed: %v", err)
	}

	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}

	if len(hosts) != 2 {
		t.Fatalf("expected 2 hosts, got %d", len(hosts))
	}

	h1 := hosts[0]
	if h1.Alias != "spaced-host" {
		t.Errorf("expected 'spaced-host', got %q", h1.Alias)
	}
	if h1.HostName != "spaced.example.com" {
		t.Errorf("expected 'spaced.example.com', got %q", h1.HostName)
	}
	if h1.Port != 8022 {
		t.Errorf("expected port 8022, got %d", h1.Port)
	}
	if h1.User != "spaceduser" {
		t.Errorf("expected 'spaceduser', got %q", h1.User)
	}

	h2 := hosts[1]
	if h2.Alias != "host-with-tabs" {
		t.Errorf("expected 'host-with-tabs', got %q", h2.Alias)
	}
	if h2.HostName != "tabs.example.com" {
		t.Errorf("expected 'tabs.example.com', got %q", h2.HostName)
	}
	if h2.Port != 9022 {
		t.Errorf("expected port 9022, got %d", h2.Port)
	}
}

func TestConnectionStateBadges(t *testing.T) {
	tests := []struct {
		state    ConnectionState
		expected string
		icon     string
	}{
		{StateDisconnected, "[ ] Disconnected", " "},
		{StateConnecting, "[⟳] Connecting", "⟳"},
		{StateConnected, "[✓] Connected", "✓"},
		{StateLost, "[!] Lost", "!"},
	}

	for _, tc := range tests {
		if tc.state.Badge() != tc.expected {
			t.Errorf("for state %v, expected badge %q, got %q", tc.state, tc.expected, tc.state.Badge())
		}
		if tc.state.Icon() != tc.icon {
			t.Errorf("for state %v, expected icon %q, got %q", tc.state, tc.icon, tc.state.Icon())
		}
	}
}

func TestParseTargetHost(t *testing.T) {
	tests := []struct {
		input        string
		wantAlias    string
		wantHostName string
		wantUser     string
		wantPort     int
	}{
		{
			input:        "myserver",
			wantAlias:    "myserver",
			wantHostName: "myserver",
			wantUser:     "",
			wantPort:     0,
		},
		{
			input:        "ubuntu@myserver",
			wantAlias:    "myserver",
			wantHostName: "myserver",
			wantUser:     "ubuntu",
			wantPort:     0,
		},
		{
			input:        "root@192.168.1.50:2222",
			wantAlias:    "192.168.1.50",
			wantHostName: "192.168.1.50",
			wantUser:     "root",
			wantPort:     2222,
		},
		{
			input:        "10.0.0.1:8022",
			wantAlias:    "10.0.0.1",
			wantHostName: "10.0.0.1",
			wantUser:     "",
			wantPort:     8022,
		},
		{
			input:        "admin@[fe80::1]:2200",
			wantAlias:    "fe80::1",
			wantHostName: "fe80::1",
			wantUser:     "admin",
			wantPort:     2200,
		},
		{
			input:        "",
			wantAlias:    "",
			wantHostName: "",
			wantUser:     "",
			wantPort:     0,
		},
	}

	for _, tt := range tests {
		alias, hostName, user, port := ParseTargetHost(tt.input)
		if alias != tt.wantAlias {
			t.Errorf("ParseTargetHost(%q) alias = %q, want %q", tt.input, alias, tt.wantAlias)
		}
		if hostName != tt.wantHostName {
			t.Errorf("ParseTargetHost(%q) hostName = %q, want %q", tt.input, hostName, tt.wantHostName)
		}
		if user != tt.wantUser {
			t.Errorf("ParseTargetHost(%q) user = %q, want %q", tt.input, user, tt.wantUser)
		}
		if port != tt.wantPort {
			t.Errorf("ParseTargetHost(%q) port = %d, want %d", tt.input, port, tt.wantPort)
		}
	}
}

func TestAppendHostToConfig_NewFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ssh", "config")

	entry, err := AppendHostToConfig(cfgPath, "deploy@192.168.1.200:2222")
	if err != nil {
		t.Fatalf("AppendHostToConfig failed: %v", err)
	}

	if entry == nil {
		t.Fatal("expected non-nil HostEntry")
	}
	if entry.Alias != "192.168.1.200" {
		t.Errorf("expected alias '192.168.1.200', got %q", entry.Alias)
	}
	if entry.User != "deploy" {
		t.Errorf("expected user 'deploy', got %q", entry.User)
	}
	if entry.Port != 2222 {
		t.Errorf("expected port 2222, got %d", entry.Port)
	}

	// Verify file on disk
	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat failed on created config: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("expected permissions 0600, got %#o", fi.Mode().Perm())
	}

	// Read and verify re-load
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host in new config, got %d", len(hosts))
	}
	if hosts[0].Alias != "192.168.1.200" {
		t.Errorf("expected alias '192.168.1.200', got %q", hosts[0].Alias)
	}
}

func TestAppendHostToConfig_ExistingFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	initialContent := "Host existing-host\n    HostName 10.0.0.1\n    User admin\n"
	if err := os.WriteFile(cfgPath, []byte(initialContent), 0600); err != nil {
		t.Fatalf("failed to write initial config: %v", err)
	}

	entry, err := AppendHostToConfig(cfgPath, "new-server")
	if err != nil {
		t.Fatalf("AppendHostToConfig failed: %v", err)
	}

	if entry == nil || entry.Alias != "new-server" {
		t.Fatalf("expected entry for new-server, got %#v", entry)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	hosts, err := ListHosts(cfg)
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 hosts, got %d", len(hosts))
	}

	aliases := []string{hosts[0].Alias, hosts[1].Alias}
	if aliases[0] != "existing-host" || aliases[1] != "new-server" {
		t.Errorf("expected ['existing-host', 'new-server'], got %v", aliases)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	origXDG := os.Getenv("XDG_CONFIG_HOME")
	defer os.Setenv("XDG_CONFIG_HOME", origXDG)

	os.Setenv("XDG_CONFIG_HOME", "/custom/config/dir")
	got := DefaultConfigPath()
	want := filepath.Join("/custom/config/dir", "stui", "config")
	if got != want {
		t.Errorf("DefaultConfigPath() with XDG = %q, want %q", got, want)
	}

	os.Unsetenv("XDG_CONFIG_HOME")
	gotDefault := DefaultConfigPath()
	if !filepath.IsAbs(gotDefault) || !filepath.IsAbs(gotDefault) {
		t.Errorf("DefaultConfigPath() = %q, expected absolute path", gotDefault)
	}
	if filepath.Base(gotDefault) != "config" || filepath.Base(filepath.Dir(gotDefault)) != "stui" {
		t.Errorf("DefaultConfigPath() = %q, expected path ending in stui/config", gotDefault)
	}
}

func TestEnsureConfigFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nested", "stui", "config")

	resolved, err := EnsureConfigFile(cfgPath)
	if err != nil {
		t.Fatalf("EnsureConfigFile failed: %v", err)
	}
	if resolved != cfgPath {
		t.Errorf("EnsureConfigFile returned %q, want %q", resolved, cfgPath)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("config file was not created: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("expected file mode 0600, got %#o", fi.Mode().Perm())
	}

	// Calling again on existing file should succeed and preserve content
	testContent := "Host demo\n"
	if err := os.WriteFile(cfgPath, []byte(testContent), 0600); err != nil {
		t.Fatalf("failed to write test content: %v", err)
	}

	if _, err := EnsureConfigFile(cfgPath); err != nil {
		t.Fatalf("second EnsureConfigFile call failed: %v", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != testContent {
		t.Errorf("EnsureConfigFile overwrote existing content: %q", string(data))
	}
}

func TestSaveAndEditAndDeleteHostEntry(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")

	// 1. Save new host
	newHost := HostEntry{
		Alias:         "my-server",
		HostName:      "192.168.1.50",
		User:          "ubuntu",
		Port:          2222,
		IdentityFiles: []string{"~/.ssh/id_ed25519_custom"},
		ProxyJump:     "bastion",
	}

	saved, err := SaveHostEntry(cfgPath, newHost, "")
	if err != nil {
		t.Fatalf("SaveHostEntry failed: %v", err)
	}
	if saved == nil || saved.Alias != "my-server" {
		t.Fatalf("expected saved host 'my-server', got %#v", saved)
	}

	// 2. Edit host (change hostname and port)
	editedHost := HostEntry{
		Alias:         "my-server-renamed",
		HostName:      "10.0.0.99",
		User:          "root",
		Port:          22,
		IdentityFiles: []string{"~/.ssh/id_ed25519_custom"},
	}

	updated, err := SaveHostEntry(cfgPath, editedHost, "my-server")
	if err != nil {
		t.Fatalf("SaveHostEntry edit failed: %v", err)
	}
	if updated.Alias != "my-server-renamed" || updated.HostName != "10.0.0.99" {
		t.Errorf("unexpected updated host: %#v", updated)
	}

	// 3. Assign identity
	err = AssignIdentityToHost(cfgPath, "my-server-renamed", "~/.ssh/id_rsa_backup")
	if err != nil {
		t.Fatalf("AssignIdentityToHost failed: %v", err)
	}

	cfg, _ := LoadConfig(cfgPath)
	h, _ := FindHost(cfg, "my-server-renamed")
	if len(h.IdentityFiles) != 2 {
		t.Errorf("expected 2 identity files, got %d (%v)", len(h.IdentityFiles), h.IdentityFiles)
	}

	// 4. Delete host
	err = DeleteHostEntry(cfgPath, "my-server-renamed")
	if err != nil {
		t.Fatalf("DeleteHostEntry failed: %v", err)
	}

	cfgAfterDelete, _ := LoadConfig(cfgPath)
	hostsAfterDelete, _ := ListHosts(cfgAfterDelete)
	if len(hostsAfterDelete) != 0 {
		t.Errorf("expected 0 hosts after deletion, got %d", len(hostsAfterDelete))
	}
}

func TestHostEntryTerminalType(t *testing.T) {
	configContent := `
Host plain
    HostName 192.0.2.1

Host legacy
    HostName 192.0.2.2
    SetEnv TERM=vt100

Host multi
    HostName 192.0.2.3
    SetEnv FOO=bar TERM=xterm
`
	cfg, err := LoadConfigFromString(configContent)
	if err != nil {
		t.Fatalf("LoadConfigFromString failed: %v", err)
	}

	tests := []struct {
		alias    string
		expected string
	}{
		{"plain", ""},
		{"legacy", "vt100"},
		{"multi", "xterm"},
	}

	for _, tt := range tests {
		t.Run(tt.alias, func(t *testing.T) {
			host, err := FindHost(cfg, tt.alias)
			if err != nil {
				t.Fatalf("FindHost(%q) failed: %v", tt.alias, err)
			}
			if got := host.TerminalType(); got != tt.expected {
				t.Errorf("TerminalType() = %q; want %q", got, tt.expected)
			}
		})
	}
}
