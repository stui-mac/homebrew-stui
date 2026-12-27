package pty

import "testing"

// TestResetZeroesBuffer verifies the password-prompt sliding buffer is
// zeroed on Reset, not merely dropped: Reset must leave the previously
// buffered bytes overwritten in place.
func TestResetZeroesBuffer(t *testing.T) {
	s := NewPromptScanner()
	payload := []byte("Enter passphrase for key '/Users/u/.ssh/id_ed25519': ")
	if _, err := s.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// Keep a reference to the buffer before Reset nils the field.
	bufRef := s.buffer
	if string(bufRef) != string(payload) {
		t.Fatalf("unexpected buffer state: %q", string(bufRef))
	}

	s.Reset()

	for i, b := range bufRef {
		if b != 0 {
			t.Fatalf("buffer byte %d not zeroed after Reset: %q", i, string(bufRef))
		}
	}
	if s.buffer != nil {
		t.Fatalf("buffer field must be nil after Reset")
	}
}

// TestWindowTrimZeroesEvictedPrefix verifies that bytes pushed out of the
// sliding window are zeroed before being discarded, so stale prompt text does
// not linger in the slice's backing array.
func TestWindowTrimZeroesEvictedPrefix(t *testing.T) {
	s := NewPromptScanner()
	s.maxBufLength = 16
	// Pre-size the buffer so the trim cannot reallocate: the evicted prefix
	// stays observable through a header captured before the write.
	s.buffer = make([]byte, 0, 64)
	backing := s.buffer[:cap(s.buffer)]

	chunk := []byte("SECRET-PROMPT-TEXT-1234") // 24 bytes > 16 window
	if _, err := s.Write(chunk); err != nil {
		t.Fatalf("Write: %v", err)
	}

	want := string(chunk)[len(chunk)-s.maxBufLength:]
	if string(s.buffer) != want {
		t.Fatalf("window content = %q, want %q", string(s.buffer), want)
	}

	evicted := len(chunk) - s.maxBufLength
	for i := 0; i < evicted; i++ {
		if backing[i] != 0 {
			t.Fatalf("evicted byte %d = %q, want 0 (window: %q)", i, string(rune(backing[i])), string(s.buffer))
		}
	}
}
