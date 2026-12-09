package client

import (
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/pkg/sftp"
)

func TestBuildSFTPArgs(t *testing.T) {
	tests := []struct {
		name       string
		socketPath string
		host       string
		customArgs []string
		expected   []string
	}{
		{
			name:       "standard master connection",
			socketPath: "/tmp/stui-501/abc.sock",
			host:       "my-server",
			customArgs: nil,
			expected: []string{
				"-S", "/tmp/stui-501/abc.sock",
				"-o", "ControlMaster=no",
				"-o", "BatchMode=yes",
				"-s", "my-server", "sftp",
			},
		},
		{
			name:       "with custom args",
			socketPath: "/tmp/stui-501/abc.sock",
			host:       "prod-host",
			customArgs: []string{"-v", "-o", "ConnectTimeout=5"},
			expected: []string{
				"-S", "/tmp/stui-501/abc.sock",
				"-o", "ControlMaster=no",
				"-o", "BatchMode=yes",
				"-v", "-o", "ConnectTimeout=5",
				"-s", "prod-host", "sftp",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := BuildSFTPArgs(tt.socketPath, tt.host, tt.customArgs...)
			if len(args) != len(tt.expected) {
				t.Fatalf("expected args len %d, got %d (%v)", len(tt.expected), len(args), args)
			}
			for i := range args {
				if args[i] != tt.expected[i] {
					t.Errorf("arg[%d] = %q, expected %q", i, args[i], tt.expected[i])
				}
			}
		})
	}
}

func TestBuildSFTPCmdWithConfig(t *testing.T) {
	cfg := Config{
		BundlePath: "",
		SocketPath: "/tmp/test.sock",
		Host:       "remote-box",
		CustomArgs: []string{"-C"},
		ExtraEnv:   []string{"FOO=bar"},
	}

	cmd, err := BuildSFTPCmdWithConfig(cfg)
	if err != nil {
		t.Fatalf("BuildSFTPCmdWithConfig failed: %v", err)
	}

	if cmd == nil {
		t.Fatal("expected non-nil cmd")
	}

	// Verify binary is set
	if cmd.Path == "" {
		t.Error("cmd.Path should not be empty")
	}

	// Check arguments
	argStr := strings.Join(cmd.Args, " ")
	if !strings.Contains(argStr, "-S /tmp/test.sock") {
		t.Errorf("expected socket path in args, got: %s", argStr)
	}
	if !strings.Contains(argStr, "-s remote-box sftp") {
		t.Errorf("expected '-s remote-box sftp' in args, got: %s", argStr)
	}

	// Check environment
	var foundFoo bool
	for _, env := range cmd.Env {
		if strings.HasPrefix(env, "FOO=bar") {
			foundFoo = true
			break
		}
	}
	if !foundFoo {
		t.Error("expected FOO=bar in cmd.Env")
	}
}

func TestBuildSFTPCmdWithConfig_BundleAndConfigFile(t *testing.T) {
	tmpDir := t.TempDir()
	binDir := tmpDir + "/bin"
	_ = os.MkdirAll(binDir, 0755)
	mockSSH := binDir + "/ssh"
	_ = os.WriteFile(mockSSH, []byte("#!/bin/sh\n"), 0755)

	cfg := Config{
		BundlePath: tmpDir,
		ConfigFile: "/custom/ssh_config",
		SocketPath: "/tmp/sftp.sock",
		Host:       "custom-box",
	}

	cmd, err := BuildSFTPCmdWithConfig(cfg)
	if err != nil {
		t.Fatalf("BuildSFTPCmdWithConfig failed: %v", err)
	}

	if cmd.Path != mockSSH {
		t.Errorf("cmd.Path = %q; want %q", cmd.Path, mockSSH)
	}

	argStr := strings.Join(cmd.Args, " ")
	if !strings.Contains(argStr, "-F /custom/ssh_config") {
		t.Errorf("expected -F /custom/ssh_config in args: %s", argStr)
	}

	var pathEnv string
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "PATH=") {
			pathEnv = e
			break
		}
	}
	if !strings.Contains(pathEnv, binDir) {
		t.Errorf("expected PATH to contain %q, got: %s", binDir, pathEnv)
	}
}

func TestTranslateError(t *testing.T) {
	if TranslateError(nil) != nil {
		t.Error("expected nil for nil error")
	}

	if !errors.Is(TranslateError(os.ErrNotExist), ErrFileNotFound) {
		t.Errorf("expected ErrFileNotFound for os.ErrNotExist, got: %v", TranslateError(os.ErrNotExist))
	}

	if !errors.Is(TranslateError(os.ErrPermission), ErrPermissionDenied) {
		t.Errorf("expected ErrPermissionDenied for os.ErrPermission, got: %v", TranslateError(os.ErrPermission))
	}

	if !errors.Is(TranslateError(os.ErrExist), ErrAlreadyExists) {
		t.Errorf("expected ErrAlreadyExists for os.ErrExist, got: %v", TranslateError(os.ErrExist))
	}

	if !errors.Is(TranslateError(io.EOF), ErrConnectionLost) {
		t.Errorf("expected ErrConnectionLost for io.EOF, got: %v", TranslateError(io.EOF))
	}

	if !errors.Is(TranslateError(syscall.EPIPE), ErrConnectionLost) {
		t.Errorf("expected ErrConnectionLost for syscall.EPIPE, got: %v", TranslateError(syscall.EPIPE))
	}

	statusErrNotFound := &sftp.StatusError{
		Code: 2, // SSH_FX_NO_SUCH_FILE
	}
	if !IsNotFound(statusErrNotFound) {
		t.Errorf("expected IsNotFound true for status 2, got: %v", TranslateError(statusErrNotFound))
	}

	statusErrPerm := &sftp.StatusError{
		Code: 3, // SSH_FX_PERMISSION_DENIED
	}
	if !IsPermissionDenied(statusErrPerm) {
		t.Errorf("expected IsPermissionDenied true for status 3, got: %v", TranslateError(statusErrPerm))
	}

	statusErrConn := &sftp.StatusError{
		Code: 7, // SSH_FX_CONNECTION_LOST
	}
	if !IsConnectionLost(statusErrConn) {
		t.Errorf("expected IsConnectionLost true for status 7, got: %v", TranslateError(statusErrConn))
	}
}

func TestMockSFTPServerClient(t *testing.T) {
	// Setup in-memory net.Pipe to simulate OpenSSH SFTP subsystem
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatalf("failed to create sftp server: %v", err)
	}

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- server.Serve()
	}()

	client, err := NewClientFromPipe(clientConn, clientConn)
	if err != nil {
		t.Fatalf("failed to create sftp client from pipe: %v", err)
	}
	defer client.Close()

	// Test Getwd / RealPath
	wd, err := client.Getwd()
	if err != nil {
		t.Fatalf("client.Getwd failed: %v", err)
	}
	if wd == "" {
		t.Errorf("expected non-empty working directory")
	}

	// Create temp directory for testing server file ops
	tmpDir, err := os.MkdirTemp("", "stui-sftp-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	testDir := tmpDir + "/subdir"
	if err := client.Mkdir(testDir); err != nil {
		t.Fatalf("client.Mkdir failed: %v", err)
	}

	testFile := testDir + "/hello.txt"
	f, err := client.Create(testFile)
	if err != nil {
		t.Fatalf("client.Create failed: %v", err)
	}
	if _, err := f.Write([]byte("hello stui")); err != nil {
		t.Fatalf("failed to write to file: %v", err)
	}
	_ = f.Close()

	// Verify stat
	fi, err := client.Stat(testFile)
	if err != nil {
		t.Fatalf("client.Stat failed: %v", err)
	}
	if fi.Size() != 10 {
		t.Errorf("expected size 10, got %d", fi.Size())
	}

	// Verify read
	rf, err := client.Open(testFile)
	if err != nil {
		t.Fatalf("client.Open failed: %v", err)
	}
	content, err := io.ReadAll(rf)
	_ = rf.Close()
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if string(content) != "hello stui" {
		t.Errorf("expected 'hello stui', got %q", string(content))
	}

	// Verify remove
	if err := client.Remove(testFile); err != nil {
		t.Fatalf("client.Remove failed: %v", err)
	}
	if err := client.RemoveDirectory(testDir); err != nil {
		t.Fatalf("client.RemoveDirectory failed: %v", err)
	}
}
