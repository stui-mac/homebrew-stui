package sshconfig

import (
	"fmt"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kevinburke/ssh_config"
)

// DefaultConfigPath returns the path to the stui-specific SSH configuration file (~/.config/stui/config).
func DefaultConfigPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "stui", "config")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		return filepath.Join(".config", "stui", "config")
	}
	return filepath.Join(home, ".config", "stui", "config")
}

// EnsureConfigFile ensures that the configuration file and its parent directories exist.
// If the file does not exist, an empty file with mode 0600 is created.
func EnsureConfigFile(path string) (string, error) {
	if path == "" {
		path = DefaultConfigPath()
	} else {
		var err error
		path, err = ExpandPath(path)
		if err != nil {
			return "", err
		}
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create config directory %q: %w", dir, err)
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return "", fmt.Errorf("failed to create config file %q: %w", path, err)
		}
		f.Close()
	}

	return path, nil
}

// ExpandPath expands leading ~ or ~/ to the current user's home directory.
func ExpandPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		if home == "" {
			return path, fmt.Errorf("unable to determine user home directory for path %q", path)
		}
		if path == "~" {
			return filepath.Clean(home), nil
		}
		return filepath.Clean(filepath.Join(home, path[2:])), nil
	}
	return filepath.Clean(path), nil
}

// LoadConfig reads and decodes an SSH configuration file from the specified path.
// If path is empty, it falls back to DefaultConfigPath() (~/.config/stui/config).
// If the file does not exist, it is created.
func LoadConfig(path string) (*ssh_config.Config, error) {
	var err error
	path, err = EnsureConfigFile(path)
	if err != nil {
		return nil, err
	}

	log.Printf("[sshconfig] Loading SSH config file from %q", path)

	f, err := os.Open(path)
	if err != nil {
		log.Printf("[sshconfig] Failed to open SSH config at %q: %v", path, err)
		return nil, fmt.Errorf("failed to open ssh config at %q: %w", path, err)
	}
	defer f.Close()

	cfg, err := ssh_config.Decode(f)
	if err != nil {
		log.Printf("[sshconfig] Failed to decode SSH config at %q: %v", path, err)
		return nil, fmt.Errorf("failed to parse ssh config at %q: %w", path, err)
	}
	return cfg, nil
}

// LoadConfigFromString parses an SSH configuration from an in-memory string.
func LoadConfigFromString(content string) (*ssh_config.Config, error) {
	cfg, err := ssh_config.Decode(strings.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("failed to parse ssh config string: %w", err)
	}
	return cfg, nil
}

// isWildcardPattern determines if a Host pattern is a catch-all, wildcard, or exclusion rule.
func isWildcardPattern(pattern string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" || p == "*" {
		return true
	}
	if strings.HasPrefix(p, "!") {
		return true
	}
	if strings.ContainsAny(p, "*?") {
		return true
	}
	return false
}

// currentUser returns the system username.
func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if envUser := os.Getenv("USER"); envUser != "" {
		return envUser
	}
	return "root"
}

// ListHosts extracts all concrete host entries from the parsed configuration,
// resolving effective values (HostName, User, Port, IdentityFile, ProxyJump, RawConfig).
func ListHosts(cfg *ssh_config.Config) ([]HostEntry, error) {
	if cfg == nil {
		return nil, nil
	}

	aliases := extractAliases(cfg, make(map[string]bool), 0)
	if len(aliases) == 0 {
		log.Printf("[sshconfig] No concrete Host entries found in configuration (only wildcards or empty)")
		return nil, nil
	}

	sysUser := currentUser()
	entries := make([]HostEntry, 0, len(aliases))

	for _, alias := range aliases {
		entry := resolveHostEntry(cfg, alias, sysUser)
		entries = append(entries, entry)
	}

	log.Printf("[sshconfig] Resolved %d concrete Host entries: %v", len(entries), aliases)
	return entries, nil
}

// extractAliases traverses the config tree and any included sub-configs to find all non-wildcard host aliases.
func extractAliases(cfg *ssh_config.Config, visitedFiles map[string]bool, depth int) []string {
	if cfg == nil || depth > 5 {
		return nil
	}

	var aliases []string
	seen := make(map[string]bool)

	for _, host := range cfg.Hosts {
		for _, pat := range host.Patterns {
			pStr := strings.TrimSpace(pat.String())
			if isWildcardPattern(pStr) || seen[pStr] {
				continue
			}
			seen[pStr] = true
			aliases = append(aliases, pStr)
		}

		// Also check for Include directives inside Nodes
		for _, node := range host.Nodes {
			if inc, ok := node.(*ssh_config.Include); ok {
				incAliases := extractIncludeAliases(inc, visitedFiles, depth+1)
				for _, a := range incAliases {
					if !seen[a] {
						seen[a] = true
						aliases = append(aliases, a)
					}
				}
			}
		}
	}

	return aliases
}

// extractIncludeAliases parses include directives and extracts host aliases from the included files.
func extractIncludeAliases(inc *ssh_config.Include, visited map[string]bool, depth int) []string {
	if inc == nil || depth > 5 {
		return nil
	}

	incStr := strings.TrimSpace(inc.String())
	parts := strings.Fields(incStr)
	if len(parts) < 2 || !strings.EqualFold(parts[0], "Include") {
		return nil
	}

	var aliases []string
	for _, target := range parts[1:] {
		target = strings.Trim(target, `"'=`)
		expanded, err := ExpandPath(target)
		if err != nil {
			continue
		}

		matches, err := filepath.Glob(expanded)
		if err != nil || len(matches) == 0 {
			continue
		}

		for _, match := range matches {
			if visited[match] {
				continue
			}
			visited[match] = true

			subCfg, err := LoadConfig(match)
			if err != nil {
				continue
			}
			subAliases := extractAliases(subCfg, visited, depth+1)
			aliases = append(aliases, subAliases...)
		}
	}

	return aliases
}

// resolveHostEntry resolves the effective configuration for a given host alias.
func resolveHostEntry(cfg *ssh_config.Config, alias string, defaultUser string) HostEntry {
	// 1. HostName
	hostName, err := cfg.Get(alias, "HostName")
	if err != nil || hostName == "" {
		hostName = alias
	}

	// 2. User
	usr, err := cfg.Get(alias, "User")
	if err != nil || usr == "" {
		usr = defaultUser
	}

	// 3. Port
	port := 22
	if portStr, err := cfg.Get(alias, "Port"); err == nil && portStr != "" {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p < 65536 {
			port = p
		}
	}

	// 4. IdentityFiles
	var identityFiles []string
	if idFiles, err := cfg.GetAll(alias, "IdentityFile"); err == nil {
		for _, f := range idFiles {
			if f = strings.TrimSpace(f); f != "" {
				if exp, err := ExpandPath(f); err == nil {
					identityFiles = append(identityFiles, exp)
				} else {
					identityFiles = append(identityFiles, f)
				}
			}
		}
	}

	// 5. ProxyJump
	proxyJump, _ := cfg.Get(alias, "ProxyJump")

	// 5b. Host-key related directives (known-hosts awareness)
	hostKeyAlias, _ := cfg.Get(alias, "HostKeyAlias")
	khFile := ""
	if v, err := cfg.Get(alias, "UserKnownHostsFile"); err == nil {
		khFile = strings.TrimSpace(v)
	}
	if khFile == "" {
		if v, err := cfg.Get(alias, "KnownHostsFile"); err == nil {
			khFile = strings.TrimSpace(v)
		}
	}
	globalKH, _ := cfg.Get(alias, "GlobalKnownHostsFile")
	hashKH := false
	if v, err := cfg.Get(alias, "HashKnownHosts"); err == nil {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "yes", "true", "1":
			hashKH = true
		}
	}
	shc, _ := cfg.Get(alias, "StrictHostKeyChecking")
	shc = strings.ToLower(strings.TrimSpace(shc))

	// 6. RawConfig options
	rawConfig := collectRawConfig(cfg, alias)

	// 7. Port forwarding rules (StuiForward plus standard *Forward directives)
	forwards := ParseForwardRules(rawConfig)

	// 8. Optional restore command (StuiRestore), run after automatic reconnect.
	restore := ParseRestoreCommand(rawConfig[RestoreDirective])

	return HostEntry{
		Alias:                 alias,
		HostName:              hostName,
		User:                  usr,
		Port:                  port,
		IdentityFiles:         identityFiles,
		ProxyJump:             strings.TrimSpace(proxyJump),
		HostKeyAlias:          strings.TrimSpace(hostKeyAlias),
		KnownHostsFile:        khFile,
		GlobalKnownHostsFile:  strings.TrimSpace(globalKH),
		HashKnownHosts:        hashKH,
		StrictHostKeyChecking: shc,
		Forwards:              forwards,
		RestoreCommand:        restore,
		RawConfig:             rawConfig,
		ConnectionState:       StateDisconnected,
	}
}

// collectRawConfig aggregates all key-value directives that apply to the given alias.
func collectRawConfig(cfg *ssh_config.Config, alias string) map[string][]string {
	raw := make(map[string][]string)

	for _, host := range cfg.Hosts {
		if !host.Matches(alias) {
			continue
		}
		for _, node := range host.Nodes {
			if kv, ok := node.(*ssh_config.KV); ok {
				k := strings.TrimSpace(kv.Key)
				v := strings.TrimSpace(kv.Value)
				if k != "" {
					raw[k] = append(raw[k], v)
				}
			}
		}
	}

	return raw
}

// FindHost locates and resolves a single HostEntry matching the given alias from the config.
func FindHost(cfg *ssh_config.Config, alias string) (*HostEntry, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is nil")
	}
	entry := resolveHostEntry(cfg, alias, currentUser())
	return &entry, nil
}

// ParseTargetHost parses a target host string such as "myserver", "user@hostname",
// "user@hostname:port", or "hostname:port" into its constituent components.
func ParseTargetHost(target string) (alias, hostName, user string, port int) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", "", 0
	}

	user = ""
	hostPart := target
	if atIdx := strings.Index(target, "@"); atIdx != -1 {
		user = target[:atIdx]
		hostPart = target[atIdx+1:]
	}

	port = 0
	hostName = hostPart

	// Check if hostPart is in host:port or [ipv6]:port format
	if h, pStr, err := net.SplitHostPort(hostPart); err == nil {
		hostName = h
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p < 65536 {
			port = p
		}
	}

	alias = hostName
	if alias == "" {
		alias = target
	}

	return alias, hostName, user, port
}

// AppendHostToConfig appends a new Host entry to the given SSH configuration file from a target string.
func AppendHostToConfig(configPath string, target string) (*HostEntry, error) {
	alias, hostName, user, port := ParseTargetHost(target)
	if alias == "" {
		alias = target
	}
	if hostName == "" {
		hostName = alias
	}

	entry := HostEntry{
		Alias:    alias,
		HostName: hostName,
		User:     user,
		Port:     port,
	}

	return SaveHostEntry(configPath, entry, "")
}

// SaveHostEntry creates or updates a Host entry in the SSH configuration file.
// If originalAlias is provided and matches an existing Host block, that block is updated in-place.
// Otherwise, a new Host block is appended to the configuration.
func SaveHostEntry(configPath string, host HostEntry, originalAlias string) (*HostEntry, error) {
	alias := strings.TrimSpace(host.Alias)
	if alias == "" {
		return nil, fmt.Errorf("host alias cannot be empty")
	}
	// ssh_config splits the Host line on whitespace, so an alias with spaces
	// would be written as multiple Host patterns (i.e. several host entries)
	// instead of a single alias.
	if strings.ContainsAny(alias, " \t\n\r") {
		return nil, fmt.Errorf("host alias cannot contain spaces: %q", alias)
	}

	resolvedPath := configPath
	if resolvedPath == "" {
		resolvedPath = DefaultConfigPath()
	} else {
		var err error
		resolvedPath, err = ExpandPath(resolvedPath)
		if err != nil {
			return nil, err
		}
	}

	dir := filepath.Dir(resolvedPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create ssh directory %q: %w", dir, err)
	}

	// Format host block
	var newBlock strings.Builder
	newBlock.WriteString(fmt.Sprintf("Host %s\n", alias))
	if host.HostName != "" && host.HostName != alias {
		newBlock.WriteString(fmt.Sprintf("    HostName %s\n", host.HostName))
	}
	if host.User != "" {
		newBlock.WriteString(fmt.Sprintf("    User %s\n", host.User))
	}
	if host.Port > 0 && host.Port != 22 {
		newBlock.WriteString(fmt.Sprintf("    Port %d\n", host.Port))
	}
	for _, idFile := range host.IdentityFiles {
		if strings.TrimSpace(idFile) != "" {
			newBlock.WriteString(fmt.Sprintf("    IdentityFile %s\n", strings.TrimSpace(idFile)))
		}
	}
	if host.ProxyJump != "" {
		newBlock.WriteString(fmt.Sprintf("    ProxyJump %s\n", strings.TrimSpace(host.ProxyJump)))
	}
	var forwardLines strings.Builder
	for _, fw := range host.Forwards {
		value, fwErr := fw.DirectiveValue()
		if fwErr != nil {
			return nil, fmt.Errorf("invalid port forwarding rule for host %q: %w", alias, fwErr)
		}
		forwardLines.WriteString(fmt.Sprintf("    %s %s\n", ForwardDirective, value))
	}
	if forwardLines.Len() > 0 || strings.TrimSpace(host.RestoreCommand) != "" {
		// StuiForward/StuiRestore are stui-specific; tell OpenSSH to ignore
		// them so the master connection (launched with -F on this file) does
		// not abort.
		ignored := []string{ForwardDirective}
		if strings.TrimSpace(host.RestoreCommand) != "" {
			ignored = append(ignored, RestoreDirective)
		}
		newBlock.WriteString("    IgnoreUnknown " + strings.Join(ignored, " ") + "\n")
		newBlock.WriteString(forwardLines.String())
		if restore := strings.TrimSpace(host.RestoreCommand); restore != "" {
			newBlock.WriteString(fmt.Sprintf("    %s %s\n", RestoreDirective, restore))
		}
	}

	targetAlias := originalAlias
	if targetAlias == "" {
		targetAlias = alias
	}

	// Read existing file
	data, err := os.ReadFile(resolvedPath)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read ssh config %q: %w", resolvedPath, err)
	}

	lines := strings.Split(string(data), "\n")
	startIdx, endIdx := findHostBlockRange(lines, targetAlias)

	var outputLines []string
	if startIdx != -1 {
		// Replace existing block
		outputLines = append(outputLines, lines[:startIdx]...)
		outputLines = append(outputLines, strings.TrimRight(newBlock.String(), "\n"))
		if endIdx < len(lines) {
			outputLines = append(outputLines, lines[endIdx:]...)
		}
	} else {
		// Append to end of file
		content := strings.TrimRight(string(data), "\n")
		if content != "" {
			outputLines = append(outputLines, content, "")
		}
		outputLines = append(outputLines, strings.TrimRight(newBlock.String(), "\n"))
	}

	finalContent := strings.Join(outputLines, "\n")
	if !strings.HasSuffix(finalContent, "\n") {
		finalContent += "\n"
	}

	if err := os.WriteFile(resolvedPath, []byte(finalContent), 0600); err != nil {
		return nil, fmt.Errorf("failed to write ssh config %q: %w", resolvedPath, err)
	}

	log.Printf("[sshconfig] Successfully saved host %q (original=%q) in %s", alias, originalAlias, resolvedPath)

	cfg, err := LoadConfig(resolvedPath)
	if err != nil {
		return &host, nil
	}
	return FindHost(cfg, alias)
}

// DeleteHostEntry removes the specified Host block matching alias from the SSH config.
func DeleteHostEntry(configPath string, alias string) error {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return fmt.Errorf("host alias cannot be empty")
	}

	resolvedPath := configPath
	if resolvedPath == "" {
		resolvedPath = DefaultConfigPath()
	} else {
		var err error
		resolvedPath, err = ExpandPath(resolvedPath)
		if err != nil {
			return err
		}
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read ssh config %q: %w", resolvedPath, err)
	}

	lines := strings.Split(string(data), "\n")
	startIdx, endIdx := findHostBlockRange(lines, alias)
	if startIdx == -1 {
		return nil // Nothing to delete
	}

	var outputLines []string
	outputLines = append(outputLines, lines[:startIdx]...)
	if endIdx < len(lines) {
		outputLines = append(outputLines, lines[endIdx:]...)
	}

	finalContent := strings.Join(outputLines, "\n")
	// Clean up excess blank lines
	for strings.Contains(finalContent, "\n\n\n") {
		finalContent = strings.ReplaceAll(finalContent, "\n\n\n", "\n\n")
	}
	if !strings.HasSuffix(finalContent, "\n") && len(finalContent) > 0 {
		finalContent += "\n"
	}

	if err := os.WriteFile(resolvedPath, []byte(finalContent), 0600); err != nil {
		return fmt.Errorf("failed to write updated ssh config %q: %w", resolvedPath, err)
	}

	log.Printf("[sshconfig] Successfully deleted host %q from %s", alias, resolvedPath)
	return nil
}

// AssignIdentityToHost adds or updates the IdentityFile for a given host alias.
func AssignIdentityToHost(configPath string, alias string, identityPath string) error {
	alias = strings.TrimSpace(alias)
	identityPath = strings.TrimSpace(identityPath)
	if alias == "" || identityPath == "" {
		return fmt.Errorf("alias and identityPath cannot be empty")
	}

	resolvedPath := configPath
	if resolvedPath == "" {
		resolvedPath = DefaultConfigPath()
	} else {
		var err error
		resolvedPath, err = ExpandPath(resolvedPath)
		if err != nil {
			return err
		}
	}

	cfg, err := LoadConfig(resolvedPath)
	if err != nil {
		return err
	}

	host, err := FindHost(cfg, alias)
	if err != nil || host == nil {
		// Create new host entry with this identity file
		host = &HostEntry{
			Alias:         alias,
			HostName:      alias,
			IdentityFiles: []string{identityPath},
		}
	} else {
		hasKey := false
		for _, k := range host.IdentityFiles {
			if k == identityPath {
				hasKey = true
				break
			}
		}
		if !hasKey {
			host.IdentityFiles = append(host.IdentityFiles, identityPath)
		}
	}

	_, err = SaveHostEntry(resolvedPath, *host, alias)
	return err
}

// findHostBlockRange locates the start line and end line index (exclusive) of a Host block matching alias.
func findHostBlockRange(lines []string, targetAlias string) (int, int) {
	startIdx := -1
	endIdx := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			continue
		}

		fields := strings.Fields(trimmed)
		if len(fields) >= 2 && (strings.EqualFold(fields[0], "Host") || strings.EqualFold(fields[0], "Match")) {
			if startIdx != -1 {
				// We hit the next block header
				endIdx = i
				break
			}

			if strings.EqualFold(fields[0], "Host") {
				for _, pat := range fields[1:] {
					if strings.EqualFold(pat, targetAlias) {
						startIdx = i
						break
					}
				}
			}
		}
	}

	if startIdx != -1 && endIdx == -1 {
		endIdx = len(lines)
	}

	return startIdx, endIdx
}
