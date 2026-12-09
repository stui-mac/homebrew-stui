package sshconfig

import (
	"testing"
)

func TestLintUseKeychainWithoutIgnoreUnknown(t *testing.T) {
	config := `
Host mac-server
    HostName 10.0.0.1
    UseKeychain yes
    AddKeysToAgent yes
    IdentityFile ~/.ssh/id_ed25519
`

	warnings := LintContent(config, "~/.ssh/config")
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for unguarded UseKeychain, got %d", len(warnings))
	}

	w := warnings[0]
	if w.Directive != "UseKeychain" {
		t.Errorf("expected directive 'UseKeychain', got %q", w.Directive)
	}
	if w.Line != 4 {
		t.Errorf("expected warning on line 4, got %d", w.Line)
	}
}

func TestLintUseKeychainWithPrecedingIgnoreUnknown(t *testing.T) {
	config := `
# Proper upstream OpenSSH guard
IgnoreUnknown UseKeychain

Host mac-server
    HostName 10.0.0.1
    UseKeychain yes
    IdentityFile ~/.ssh/id_ed25519
`

	warnings := LintContent(config, "~/.ssh/config")
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings when IgnoreUnknown precedes UseKeychain, got %d: %v", len(warnings), warnings)
	}
}

func TestLintUseKeychainWithCommaIgnoreUnknown(t *testing.T) {
	config := `
IgnoreUnknown AddKeysToAgent,UseKeychain,SomeOtherKey

Host mac-server
    HostName 10.0.0.1
    UseKeychain yes
`

	warnings := LintContent(config, "~/.ssh/config")
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %d: %v", len(warnings), warnings)
	}
}

func TestLintUseKeychainWithWildcardIgnoreUnknown(t *testing.T) {
	config := `
IgnoreUnknown *

Host mac-server
    UseKeychain yes
`

	warnings := LintContent(config, "~/.ssh/config")
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings with IgnoreUnknown *, got %d: %v", len(warnings), warnings)
	}
}

func TestLintIncludeSystemConfig(t *testing.T) {
	config := `
Include /etc/ssh/ssh_config

Host test-server
    HostName test.example.com
`

	warnings := LintContent(config, "~/.ssh/config")
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for /etc/ssh/ssh_config include, got %d", len(warnings))
	}
	if warnings[0].Directive != "Include" {
		t.Errorf("expected directive 'Include', got %q", warnings[0].Directive)
	}
}
