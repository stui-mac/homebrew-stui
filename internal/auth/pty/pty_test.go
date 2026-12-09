package pty

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"testing"
	"time"
)

func TestStripANSI(t *testing.T) {
	colored := "\x1b[31;1mEnter PIN for authenticator:\x1b[0m "
	cleaned := StripANSI(colored)
	if cleaned != "Enter PIN for authenticator: " {
		t.Fatalf("unexpected cleaned output: %q", cleaned)
	}

	rawWithCursor := "\x1b[?25hConfirm user presence for key ED25519-SK\x1b[0m"
	if StripANSI(rawWithCursor) != "Confirm user presence for key ED25519-SK" {
		t.Fatalf("unexpected cleaned output: %q", StripANSI(rawWithCursor))
	}
}

func TestPromptScannerPatterns(t *testing.T) {
	tests := []struct {
		name         string
		inputChunks  []string
		expectedType PromptType
		expectPrompt string
	}{
		{
			name: "PIN prompt without trailing newline",
			inputChunks: []string{
				"Enter ",
				"PIN for ",
				"authenticator /path/to/key: ",
			},
			expectedType: PromptTypePIN,
			expectPrompt: "Enter PIN for authenticator /path/to/key",
		},
		{
			name: "Touch user presence prompt",
			inputChunks: []string{
				"Confirm user presence for key ED25519-SK SHA256:abc123xyz\r\n",
			},
			expectedType: PromptTypeTouch,
			expectPrompt: "Confirm user presence for key ED25519-SK SHA256:abc123xyz",
		},
		{
			name: "Host key confirmation prompt",
			inputChunks: []string{
				"The authenticity of host 'example.com (1.2.3.4)' can't be established.\r\n",
				"ED25519 key fingerprint is SHA256:abcdef.\r\n",
				"Are you sure you want to continue connecting (yes/no/[fingerprint])? ",
			},
			expectedType: PromptTypeHostKeyConfirm,
			expectPrompt: "Are you sure you want to continue connecting (yes/no/[fingerprint])?",
		},
		{
			name: "Passphrase prompt",
			inputChunks: []string{
				"Enter passphrase for key '/Users/user/.ssh/id_ed25519': ",
			},
			expectedType: PromptTypePassphrase,
			expectPrompt: "Enter passphrase for key '/Users/user/.ssh/id_ed25519'",
		},
		{
			name: "Standard password prompt",
			inputChunks: []string{
				"user@example.com's password: ",
			},
			expectedType: PromptTypePassphrase,
			expectPrompt: "user@example.com's password:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := make(chan PromptEvent, 10)
			downstream := &bytes.Buffer{}
			scanner := NewPromptScanner(
				WithEventsChannel(events),
				WithDownstreamWriter(downstream),
			)

			// Feed chunks slowly simulating PTY byte streaming
			for _, chunk := range tt.inputChunks {
				_, err := scanner.Write([]byte(chunk))
				if err != nil {
					t.Fatalf("scanner.Write failed: %v", err)
				}
			}

			select {
			case ev := <-events:
				if ev.Type != tt.expectedType {
					t.Fatalf("expected type %v, got %v", tt.expectedType, ev.Type)
				}
				if !bytes.Contains([]byte(ev.Prompt), []byte(tt.expectPrompt[:10])) {
					t.Fatalf("expected prompt containing %q, got %q", tt.expectPrompt, ev.Prompt)
				}
			case <-time.After(1 * time.Second):
				t.Fatalf("timed out waiting for prompt detection")
			}
		})
	}
}

func TestPromptScannerStream(t *testing.T) {
	events := make(chan PromptEvent, 5)
	scanner := NewPromptScanner(WithEventsChannel(events))

	r, w := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = scanner.Stream(ctx, r)
	}()

	// Write prompt byte-by-byte
	msg := "Enter PIN for authenticator /id_sk: "
	for i := 0; i < len(msg); i++ {
		_, _ = w.Write([]byte{msg[i]})
		time.Sleep(2 * time.Millisecond)
	}

	select {
	case ev := <-events:
		if ev.Type != PromptTypePIN {
			t.Fatalf("expected PIN prompt, got %v", ev.Type)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for streamed prompt")
	}

	w.Close()
}

func TestPTYSession(t *testing.T) {
	cmd := exec.Command("cat")
	events := make(chan PromptEvent, 5)
	session, err := Start(cmd, WithEventsChannel(events))
	if err != nil {
		t.Fatalf("failed to start pty session: %v", err)
	}
	defer session.Close()

	if err := session.SetSize(24, 80); err != nil {
		t.Fatalf("failed to set size: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	session.StreamOutput(ctx)

	// Send prompt via cat
	_ = session.WriteLine("Confirm user presence for key id_ed25519_sk")

	select {
	case ev := <-events:
		if ev.Type != PromptTypeTouch {
			t.Fatalf("expected Touch prompt, got %v", ev.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for PTY prompt output")
	}

	_ = session.Cmd.Process.Kill()
}
