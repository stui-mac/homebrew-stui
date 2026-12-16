package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildShellArgs(t *testing.T) {
	tests := []struct {
		name       string
		socketPath string
		host       string
		customArgs []string
		expected   []string
	}{
		{
			name:       "basic invocation",
			socketPath: "/tmp/stui-501/abc123.sock",
			host:       "myhost",
			customArgs: nil,
			expected: []string{
				"-S", "/tmp/stui-501/abc123.sock",
				"-o", "ControlMaster=no",
				"-o", "BatchMode=yes",
				"myhost",
			},
		},
		{
			name:       "with custom command args",
			socketPath: "/tmp/stui-501/abc123.sock",
			host:       "myhost",
			customArgs: []string{"tmux", "attach"},
			expected: []string{
				"-S", "/tmp/stui-501/abc123.sock",
				"-o", "ControlMaster=no",
				"-o", "BatchMode=yes",
				"myhost",
				"tmux", "attach",
			},
		},
		{
			name:       "empty socket path",
			socketPath: "",
			host:       "myhost",
			customArgs: nil,
			expected: []string{
				"-o", "ControlMaster=no",
				"-o", "BatchMode=yes",
				"myhost",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := BuildShellArgs(tt.socketPath, tt.host, tt.customArgs...)
			if len(args) != len(tt.expected) {
				t.Fatalf("expected %d args, got %d: %v", len(tt.expected), len(args), args)
			}
			for i := range args {
				if args[i] != tt.expected[i] {
					t.Errorf("arg[%d] = %q; want %q", i, args[i], tt.expected[i])
				}
			}
		})
	}
}

func TestBuildShellArgs_RequestTTY(t *testing.T) {
	// -t must appear before the host; everything after the host is the
	// remote command.
	args := BuildShellArgsWithConfig(Config{
		SocketPath: "/tmp/stui-501/abc123.sock",
		Host:       "myhost",
		RequestTTY: true,
		CustomArgs: []string{"tmux", "new-session", "-A", "-s", "stui"},
	})
	expected := []string{
		"-S", "/tmp/stui-501/abc123.sock",
		"-o", "ControlMaster=no",
		"-o", "BatchMode=yes",
		"-t",
		"myhost",
		"tmux", "new-session", "-A", "-s", "stui",
	}
	if len(args) != len(expected) {
		t.Fatalf("expected %d args, got %d: %v", len(expected), len(args), args)
	}
	for i := range args {
		if args[i] != expected[i] {
			t.Errorf("arg[%d] = %q; want %q", i, args[i], expected[i])
		}
	}
}

func TestBuildShellEnv(t *testing.T) {
	skHelper := "/opt/stui/libexec/ssh-sk-helper"
	env := BuildShellEnv(skHelper, "CUSTOM_VAR=hello")

	envMap := make(map[string]string)
	for _, e := range env {
		parts := strings.SplitN(e, "=", 2)
		if len(parts) == 2 {
			envMap[parts[0]] = parts[1]
		}
	}

	if val, ok := envMap["SSH_SK_HELPER"]; !ok || val != skHelper {
		t.Errorf("expected SSH_SK_HELPER=%q, got %q", skHelper, val)
	}

	if val, ok := envMap["TERM"]; !ok || val == "" {
		t.Errorf("expected TERM to be set, got %q", val)
	}

	if val, ok := envMap["CUSTOM_VAR"]; !ok || val != "hello" {
		t.Errorf("expected CUSTOM_VAR=hello, got %q", val)
	}
}

func TestBuildShellCmd(t *testing.T) {
	// Create temporary mock bundle structure
	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "bin")
	libexecDir := filepath.Join(tmpDir, "libexec")
	_ = os.MkdirAll(binDir, 0755)
	_ = os.MkdirAll(libexecDir, 0755)

	mockSSH := filepath.Join(binDir, "ssh")
	_ = os.WriteFile(mockSSH, []byte("#!/bin/sh\n"), 0755)
	mockHelper := filepath.Join(libexecDir, "ssh-sk-helper")
	_ = os.WriteFile(mockHelper, []byte("#!/bin/sh\n"), 0755)

	socketPath := "/tmp/stui-501/test.sock"
	host := "prod-server"
	customArgs := []string{"-v", "uptime"}

	cmd := BuildShellCmd(tmpDir, socketPath, host, customArgs)

	if cmd == nil {
		t.Fatal("expected non-nil *exec.Cmd")
	}

	if cmd.Path != mockSSH {
		t.Errorf("cmd.Path = %q; want %q", cmd.Path, mockSSH)
	}

	expectedArgs := []string{
		mockSSH,
		"-S", socketPath,
		"-o", "ControlMaster=no",
		"-o", "BatchMode=yes",
		host,
		"-v", "uptime",
	}

	if len(cmd.Args) != len(expectedArgs) {
		t.Fatalf("expected %d cmd.Args, got %d: %v", len(expectedArgs), len(cmd.Args), cmd.Args)
	}

	for i := range cmd.Args {
		if cmd.Args[i] != expectedArgs[i] {
			t.Errorf("cmd.Args[%d] = %q; want %q", i, cmd.Args[i], expectedArgs[i])
		}
	}

	if cmd.Stdin != os.Stdin || cmd.Stdout != os.Stdout || cmd.Stderr != os.Stderr {
		t.Error("cmd standard I/O not attached to os.Stdin/Stdout/Stderr")
	}

	// Verify env
	var foundHelper bool
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "SSH_SK_HELPER=") {
			foundHelper = true
			if !strings.Contains(e, mockHelper) {
				t.Errorf("SSH_SK_HELPER unexpected: %s", e)
			}
		}
	}
	if !foundHelper {
		t.Error("SSH_SK_HELPER not found in cmd.Env")
	}
}

func TestBuildShellCmdWithConfig_DirectBinary(t *testing.T) {
	tmpDir := t.TempDir()
	mockSSH := filepath.Join(tmpDir, "ssh")
	_ = os.WriteFile(mockSSH, []byte("#!/bin/sh\n"), 0755)

	cfg := Config{
		BundlePath: mockSSH,
		SocketPath: "/tmp/stui.sock",
		Host:       "remote-host",
	}

	cmd, err := BuildShellCmdWithConfig(cfg)
	if err != nil {
		t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
	}

	if cmd.Path != mockSSH {
		t.Errorf("cmd.Path = %q; want %q", cmd.Path, mockSSH)
	}
}

func TestBuildShellCmdWithConfig_BundleAndConfigFile(t *testing.T) {
	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "bin")
	_ = os.MkdirAll(binDir, 0755)
	mockSSH := filepath.Join(binDir, "ssh")
	_ = os.WriteFile(mockSSH, []byte("#!/bin/sh\n"), 0755)

	cfg := Config{
		BundlePath: tmpDir,
		ConfigFile: "/custom/ssh_config",
		SocketPath: "/tmp/test.sock",
		Host:       "custom-host",
	}

	cmd, err := BuildShellCmdWithConfig(cfg)
	if err != nil {
		t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
	}

	if cmd.Path != mockSSH {
		t.Errorf("cmd.Path = %q; want %q", cmd.Path, mockSSH)
	}

	// Verify -F /custom/ssh_config is in args
	argStr := strings.Join(cmd.Args, " ")
	if !strings.Contains(argStr, "-F /custom/ssh_config") {
		t.Errorf("expected -F /custom/ssh_config in args: %s", argStr)
	}

	// Verify PATH contains binDir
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

func TestResolveTerm(t *testing.T) {
	tests := []struct {
		name      string
		requested string
		expected  string
	}{
		{"empty falls back to default", "", DefaultTerm},
		{"unsupported falls back to default", "ghostty", DefaultTerm},
		{"whitespace is trimmed", "  vt100  ", "vt100"},
		{"default is supported", "xterm-256color", "xterm-256color"},
		{"plain xterm", "xterm", "xterm"},
		{"screen-256color", "screen-256color", "screen-256color"},
		{"dumb", "dumb", "dumb"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveTerm(tt.requested); got != tt.expected {
				t.Errorf("ResolveTerm(%q) = %q; want %q", tt.requested, got, tt.expected)
			}
		})
	}
}

func TestBuildShellCmdWithConfig_Term(t *testing.T) {
	tmpDir := t.TempDir()
	mockSSH := filepath.Join(tmpDir, "ssh")
	_ = os.WriteFile(mockSSH, []byte("#!/bin/sh\n"), 0755)

	termFromEnv := func(cmdEnv []string) string {
		for _, e := range cmdEnv {
			if strings.HasPrefix(e, "TERM=") {
				return strings.TrimPrefix(e, "TERM=")
			}
		}
		return ""
	}

	t.Run("supported term overrides ambient TERM", func(t *testing.T) {
		t.Setenv("TERM", "something-ambient")
		cmd, err := BuildShellCmdWithConfig(Config{
			BundlePath: mockSSH,
			Host:       "remote-host",
			Term:       "vt100",
		})
		if err != nil {
			t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
		}
		if got := termFromEnv(cmd.Env); got != "vt100" {
			t.Errorf("TERM = %q; want %q", got, "vt100")
		}
	})

	t.Run("unsupported term falls back to default", func(t *testing.T) {
		t.Setenv("TERM", "something-ambient")
		cmd, err := BuildShellCmdWithConfig(Config{
			BundlePath: mockSSH,
			Host:       "remote-host",
			Term:       "not-a-real-term",
		})
		if err != nil {
			t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
		}
		if got := termFromEnv(cmd.Env); got != DefaultTerm {
			t.Errorf("TERM = %q; want %q", got, DefaultTerm)
		}
	})

	t.Run("empty term keeps ambient TERM", func(t *testing.T) {
		t.Setenv("TERM", "something-ambient")
		cmd, err := BuildShellCmdWithConfig(Config{
			BundlePath: mockSSH,
			Host:       "remote-host",
		})
		if err != nil {
			t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
		}
		if got := termFromEnv(cmd.Env); got != "something-ambient" {
			t.Errorf("TERM = %q; want %q", got, "something-ambient")
		}
	})

	t.Run("extra env still wins over term", func(t *testing.T) {
		t.Setenv("TERM", "something-ambient")
		cmd, err := BuildShellCmdWithConfig(Config{
			BundlePath: mockSSH,
			Host:       "remote-host",
			Term:       "vt100",
			ExtraEnv:   []string{"TERM=xterm"},
		})
		if err != nil {
			t.Fatalf("BuildShellCmdWithConfig failed: %v", err)
		}
		if got := termFromEnv(cmd.Env); got != "xterm" {
			t.Errorf("TERM = %q; want %q", got, "xterm")
		}
	})
}
