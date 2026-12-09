package socket

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnsureDir(t *testing.T) {
	dir, err := EnsureDir()
	if err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}

	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat failed on socket dir: %v", err)
	}

	if !fi.IsDir() {
		t.Fatalf("Expected directory, got non-dir")
	}

	// Verify permissions are 0700
	perm := fi.Mode().Perm()
	if perm != 0700 {
		t.Errorf("Expected 0700 permissions, got %o", perm)
	}

	// Verify path structure
	uid := os.Getuid()
	expectedPrefix := fmt.Sprintf("/tmp/stui-%d", uid)
	if dir != expectedPrefix {
		t.Errorf("Expected dir %s, got %s", expectedPrefix, dir)
	}
}

func TestPathForHost(t *testing.T) {
	tests := []struct {
		host string
	}{
		{"prod-bastion"},
		{"db-primary.internal.company.com"},
		{"user@192.168.1.100:2222"},
		{"a"},
		{"very-long-hostname-with-many-subdomains-and-labels.subdomain.domain.co.uk"},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			path, err := PathForHost(tt.host)
			if err != nil {
				t.Fatalf("PathForHost failed: %v", err)
			}

			// Path should be under 50 chars
			if len(path) > TargetMaxSocketPathLen {
				t.Errorf("Path length %d exceeds TargetMaxSocketPathLen %d: %s", len(path), TargetMaxSocketPathLen, path)
			}

			if len(path) >= MaxSocketPathLen {
				t.Errorf("Path length %d exceeds MaxSocketPathLen %d: %s", len(path), MaxSocketPathLen, path)
			}

			if !strings.HasSuffix(path, ".sock") {
				t.Errorf("Path missing .sock suffix: %s", path)
			}

			// Deterministic check
			path2, err := PathForHost(tt.host)
			if err != nil {
				t.Fatalf("PathForHost second run failed: %v", err)
			}
			if path != path2 {
				t.Errorf("Path is not deterministic: %s != %s", path, path2)
			}
		})
	}
}

func TestSocketLivenessAndCleanup(t *testing.T) {
	tempDir, err := os.MkdirTemp("/tmp", "stui-s-test-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	sockPath, err := PathForHostInDir(tempDir, "test-host")
	if err != nil {
		t.Fatalf("PathForHostInDir failed: %v", err)
	}

	// 1. Non-existent socket
	if Exists(sockPath) {
		t.Fatalf("Expected non-existent socket")
	}
	if IsAlive(sockPath) {
		t.Fatalf("Expected non-alive socket")
	}

	// 2. Active Unix domain socket listener
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("Failed to listen on unix socket: %v", err)
	}
	defer listener.Close()

	if !Exists(sockPath) {
		t.Fatalf("Expected socket file to exist")
	}
	if !IsAlive(sockPath) {
		t.Fatalf("Expected active socket to be alive")
	}

	// Attempting to cleanup active socket should fail
	if err := CleanupStale(sockPath); err == nil {
		t.Fatalf("Expected CleanupStale on active socket to return error, got nil")
	}

	// 3. Stale socket (listener closed, file remains)
	_ = listener.Close()
	// In Unix, closing listener may not remove file automatically, or we simulate crash:
	if !Exists(sockPath) {
		// create a regular file or dummy socket file to simulate crash
		if err := os.WriteFile(sockPath, []byte("stale"), 0600); err != nil {
			t.Fatalf("Failed to create dummy file: %v", err)
		}
	}

	// Give OS time to close socket fd
	time.Sleep(20 * time.Millisecond)

	if !Exists(sockPath) {
		t.Fatalf("Expected stale socket file to exist")
	}
	if IsAlive(sockPath) {
		t.Fatalf("Expected stale socket to be detected as not alive")
	}

	// CleanupStale should successfully remove stale socket
	if err := CleanupStale(sockPath); err != nil {
		t.Fatalf("CleanupStale failed on stale socket: %v", err)
	}

	if Exists(sockPath) {
		t.Fatalf("Expected socket file to be deleted")
	}
}

func TestCleanupDir(t *testing.T) {
	tempDir, err := os.MkdirTemp("/tmp", "stui-s-dir-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create 3 stale socket files and 1 active socket
	stale1 := filepath.Join(tempDir, "1111111111111111.sock")
	stale2 := filepath.Join(tempDir, "2222222222222222.sock")
	activeSock := filepath.Join(tempDir, "3333333333333333.sock")
	nonSock := filepath.Join(tempDir, "other.txt")

	_ = os.WriteFile(stale1, []byte("1"), 0600)
	_ = os.WriteFile(stale2, []byte("2"), 0600)
	_ = os.WriteFile(nonSock, []byte("txt"), 0600)

	listener, err := net.Listen("unix", activeSock)
	if err != nil {
		t.Fatalf("Failed to listen on unix socket: %v", err)
	}
	defer listener.Close()

	cleaned, err := CleanupDir(tempDir)
	if err != nil {
		t.Fatalf("CleanupDir failed: %v", err)
	}

	if cleaned != 2 {
		t.Errorf("Expected 2 cleaned sockets, got %d", cleaned)
	}

	if Exists(stale1) || Exists(stale2) {
		t.Errorf("Stale sockets still exist after CleanupDir")
	}
	if !Exists(activeSock) {
		t.Errorf("Active socket was deleted by CleanupDir")
	}
	if !Exists(nonSock) {
		t.Errorf("Non-socket file was deleted by CleanupDir")
	}
}
