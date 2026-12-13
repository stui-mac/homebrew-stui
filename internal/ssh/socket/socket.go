package socket

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var (
	// ErrPathTooLong is returned when a generated socket path exceeds macOS limits.
	ErrPathTooLong = errors.New("socket path exceeds maximum allowed length")
	// ErrSocketInUse is returned when attempting to clean up or overwrite an active socket.
	ErrSocketInUse = errors.New("socket is currently in use by an active process")
)

const (
	// MaxSocketPathLen defines the safety ceiling for macOS domain sockets (~104 byte sockaddr_un limit).
	MaxSocketPathLen = 104
	// TargetMaxSocketPathLen is the strict threshold for stui socket paths.
	TargetMaxSocketPathLen = 50
	// DefaultDialTimeout is the probe timeout for testing socket liveness.
	DefaultDialTimeout = 100 * time.Millisecond
)

// Dir returns the user-specific socket directory (/tmp/stui-<uid>/).
func Dir() string {
	uid := os.Getuid()
	return filepath.Join("/tmp", fmt.Sprintf("stui-%d", uid))
}

// EnsureDir initializes the socket directory with 0700 permissions.
func EnsureDir() (string, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create socket directory %s: %w", dir, err)
	}
	// Explicitly ensure 0700 permissions regardless of umask
	if err := os.Chmod(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to set 0700 permissions on %s: %w", dir, err)
	}
	return dir, nil
}

// PathForHost generates a short socket path for the given host alias, unique
// per running stui process. The name keeps a deterministic <hash> prefix but
// is suffixed with the process ID so multiple concurrent instances never
// collide on the same control socket.
// Example: /tmp/stui-501/3a4f5c6d7e8b9012.4711.sock
func PathForHost(host string) (string, error) {
	dir, err := EnsureDir()
	if err != nil {
		return "", err
	}
	return PathForHostInDir(dir, host)
}

// PathForHostInDir generates a short socket path in the specified directory.
// The path shares a deterministic hash prefix for the host but includes the
// PID suffix so separate stui instances can run against the same host.
func PathForHostInDir(dir, host string) (string, error) {
	h := sha256.Sum256([]byte(host))
	shortHash := hex.EncodeToString(h[:])[:16]
	sockName := fmt.Sprintf("%s.%d.sock", shortHash, os.Getpid())
	sockPath := filepath.Join(dir, sockName)

	if len(sockPath) >= MaxSocketPathLen {
		return "", fmt.Errorf("%w: %s (length %d >= %d)", ErrPathTooLong, sockPath, len(sockPath), MaxSocketPathLen)
	}

	return sockPath, nil
}

// Exists checks if the socket file exists on the filesystem.
func Exists(sockPath string) bool {
	fi, err := os.Stat(sockPath)
	if err != nil {
		return false
	}
	// Check if it's a socket or file
	return !fi.IsDir()
}

// IsAlive checks if a process is actively listening on the Unix domain socket.
func IsAlive(sockPath string) bool {
	return IsAliveTimeout(sockPath, DefaultDialTimeout)
}

// IsAliveTimeout checks if a process is actively listening on the Unix domain socket within timeout.
func IsAliveTimeout(sockPath string, timeout time.Duration) bool {
	if !Exists(sockPath) {
		return false
	}

	conn, err := net.DialTimeout("unix", sockPath, timeout)
	if err == nil {
		_ = conn.Close()
		return true
	}

	// If connection refused, socket file is orphaned/stale
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		var sysErr *os.SyscallError
		if errors.As(opErr.Err, &sysErr) {
			if errors.Is(sysErr.Err, syscall.ECONNREFUSED) || errors.Is(sysErr.Err, syscall.ENOENT) {
				return false
			}
		}
	}

	return false
}

// Remove deletes the socket file if it exists.
func Remove(sockPath string) error {
	if err := os.Remove(sockPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// CleanupStale checks if the socket is stale (file exists but no listener) and removes it.
// If the socket is currently active and alive, ErrSocketInUse is returned.
func CleanupStale(sockPath string) error {
	if !Exists(sockPath) {
		return nil
	}

	if IsAlive(sockPath) {
		return fmt.Errorf("%w at %s", ErrSocketInUse, sockPath)
	}

	return Remove(sockPath)
}

// CleanupDir scans the directory and removes all stale .sock files.
func CleanupDir(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	cleaned := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".sock" {
			continue
		}
		sockPath := filepath.Join(dir, entry.Name())
		if !IsAlive(sockPath) {
			if err := Remove(sockPath); err == nil {
				cleaned++
			}
		}
	}

	return cleaned, nil
}
