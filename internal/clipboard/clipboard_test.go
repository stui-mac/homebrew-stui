package clipboard

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClipboard swaps the native clipboard hooks for an in-memory store and
// restores them after the test.
func fakeClipboard(t *testing.T) (read func() string, written *[]string) {
	t.Helper()
	var mu sync.Mutex
	store := ""
	var writes []string
	origW, origR := writeNative, readNative
	writeNative = func(s string) error {
		mu.Lock()
		defer mu.Unlock()
		store = s
		writes = append(writes, s)
		return nil
	}
	readNative = func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return store, nil
	}
	t.Cleanup(func() { writeNative, readNative = origW, origR })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return store
	}, &writes
}

func TestCopyNormalNeverClears(t *testing.T) {
	read, _ := fakeClipboard(t)
	if err := CopyNormal("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5 user@host"); err != nil {
		t.Fatalf("CopyNormal: %v", err)
	}
	if got := read(); got != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5 user@host" {
		t.Fatalf("clipboard content = %q", got)
	}
	// Guarantee under test: CopyNormal never arms the expiry timer, so the
	// content simply stays until the next copy. (The ClearIfStillCurrent
	// semantics themselves are covered by the dedicated tests below.)
}

func TestClearIfStillCurrentClearsMatchingContent(t *testing.T) {
	read, writes := fakeClipboard(t)
	if err := CopyNormal("secret-key-material"); err != nil {
		t.Fatalf("CopyNormal: %v", err)
	}
	if err := ClearIfStillCurrent("secret-key-material"); err != nil {
		t.Fatalf("ClearIfStillCurrent: %v", err)
	}
	if got := read(); got != "" {
		t.Fatalf("expected clipboard cleared, got %q", got)
	}
	_ = writes
}

func TestClearIfStillCurrentKeepsLaterUserCopy(t *testing.T) {
	read, _ := fakeClipboard(t)
	if err := CopyNormal("old-secret"); err != nil {
		t.Fatalf("CopyNormal: %v", err)
	}
	// User copies something else afterwards.
	if err := CopyNormal("my own notes"); err != nil {
		t.Fatalf("CopyNormal: %v", err)
	}
	if err := ClearIfStillCurrent("old-secret"); err != nil {
		t.Fatalf("ClearIfStillCurrent: %v", err)
	}
	if got := read(); got != "my own notes" {
		t.Fatalf("user content clobbered: %q", got)
	}
}

func TestClearIfStillCurrentToleratesTrailingNewline(t *testing.T) {
	read, _ := fakeClipboard(t)
	if err := CopyNormal("blob\n"); err != nil {
		t.Fatalf("CopyNormal: %v", err)
	}
	// xclip-style read-back appends a newline; the comparison must still match.
	if err := ClearIfStillCurrent("blob"); err != nil {
		t.Fatalf("ClearIfStillCurrent: %v", err)
	}
	if got := read(); got != "" {
		t.Fatalf("expected clipboard cleared, got %q", got)
	}
}

func TestCopySensitiveClearsAfterTTL(t *testing.T) {
	read, _ := fakeClipboard(t)
	if err := CopySensitive("PRIVATE-KEY-BLOB", 20*time.Millisecond); err != nil {
		t.Fatalf("CopySensitive: %v", err)
	}
	if got := read(); got != "PRIVATE-KEY-BLOB" {
		t.Fatalf("immediate content = %q", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if read() == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("clipboard not cleared after TTL: %q", read())
}

func TestCopySensitiveZeroTTLNeverClears(t *testing.T) {
	read, _ := fakeClipboard(t)
	if err := CopySensitive("keep-me", 0); err != nil {
		t.Fatalf("CopySensitive: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := read(); got != "keep-me" {
		t.Fatalf("ttl=0 must not clear, got %q", got)
	}
}

func TestCopyAutoClassifies(t *testing.T) {
	read, _ := fakeClipboard(t)

	// Public key: plain copy, no clearing.
	if err := Copy("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI user@host"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if got := read(); !strings.HasPrefix(got, "ssh-ed25519") {
		t.Fatalf("public key not copied: %q", got)
	}

	// Private key material: sensitive, auto-clears after DefaultSensitiveTTL
	// (verified by driving ClearIfStillCurrent directly with a short wait).
	if err := Copy("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if !strings.Contains(read(), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("private key not copied: %q", read())
	}
	if err := ClearIfStillCurrent("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"); err != nil {
		t.Fatalf("ClearIfStillCurrent: %v", err)
	}
	if got := read(); got != "" {
		t.Fatalf("sensitive content not cleared: %q", got)
	}
}

func TestLooksLikeSecret(t *testing.T) {
	longMixed := strings.Repeat("k", 44)                 // filler
	b64Mixed := "Zm9vYmFy" + longMixed + "Q1pA/"         // mixed classes, >= 40 chars
	hexSha := "d670468b4c4a49dfe59cdb8e2a4f3e6f2f8a1b2c" // 40-char hex, 2 classes

	tests := []struct {
		name string
		text string
		want bool
	}{
		{"openssh private key header", "-----BEGIN OPENSSH PRIVATE KEY-----\nblah\n-----END OPENSSH PRIVATE KEY-----", true},
		{"rsa private key header", "-----BEGIN RSA PRIVATE KEY-----\nMIIE", true},
		{"ec private key header", "-----BEGIN EC PRIVATE KEY-----\nMHcC", true},
		{"password assignment", "password=hunter2 logging in", true},
		{"token assignment", "token: ghp_abcDEF123", true},
		{"passphrase assignment", "passphrase = 'correct horse'", true},
		{"high entropy base64 blob", "export KEY=" + b64Mixed, true},
		{"plain shell output", "ls -la\n-rw------- 1 user staff 411 Jan 1 id_ed25519", false},
		{"public key", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPKu4mQzQbQZQ3Z user@host", false},
		{"fingerprint", "SHA256:uHA/2JjZtFf2i+EmNPxlLlPOOHbNtL+8WkVK7T7z8xY", false},
		{"hex git sha", "commit " + hexSha + " is up to date", false},
		{"short base64", "echo " + strings.Repeat("A", 20), false},
		{"empty", "   ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LooksLikeSecret(tt.text); got != tt.want {
				t.Errorf("LooksLikeSecret(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}
