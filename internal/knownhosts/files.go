package knownhosts

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// UserKnownHostsPath resolves the user known_hosts file: the configured
// KnownHostsFile/UserKnownHostsFile value when set (with ~ expansion),
// otherwise ~/.ssh/known_hosts.
func UserKnownHostsPath(khFile string) string {
	if p := expandHome(strings.TrimSpace(khFile)); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "known_hosts")
}

// DefaultFiles returns the known_hosts files to consult for a host, in
// OpenSSH precedence order: user file first, then the global files
// (/etc/ssh/ssh_known_hosts, plus ssh_known_hosts2 on Linux). Missing files
// are included and skipped at query time so callers can pass the list blindly.
func DefaultFiles(khFile, globalFile string) []string {
	var files []string
	if u := UserKnownHostsPath(khFile); u != "" {
		files = append(files, u)
	}
	if g := expandHome(strings.TrimSpace(globalFile)); g != "" {
		files = append(files, g)
	} else {
		files = append(files, DefaultGlobalFiles()...)
	}
	return files
}

// DefaultGlobalFiles returns the platform default global known_hosts files.
func DefaultGlobalFiles() []string {
	if runtime.GOOS == "darwin" {
		return []string{"/etc/ssh/ssh_known_hosts"}
	}
	return []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}
}

// expandHome expands a leading ~ or ~/ and cleans the path.
func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = os.Getenv("HOME")
		}
		if home == "" {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return filepath.Clean(p)
}
