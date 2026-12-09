package memzero

import (
	"testing"
)

func TestBytes(t *testing.T) {
	b := []byte("secret-password-123")
	Bytes(b)
	for i, v := range b {
		if v != 0 {
			t.Fatalf("byte at index %d was not zeroed: %d", i, v)
		}
	}

	// Should not panic on empty / nil
	Bytes(nil)
	Bytes([]byte{})
}

func TestSecureBuffer(t *testing.T) {
	sb := NewSecureBuffer([]byte("my-pin-4567"))
	if sb.String() != "my-pin-4567" {
		t.Fatalf("expected 'my-pin-4567', got %s", sb.String())
	}

	underlying := sb.Bytes()
	sb.Destroy()

	if sb.Bytes() != nil {
		t.Fatalf("expected underlying slice to be nil after Destroy")
	}
	for i, v := range underlying {
		if v != 0 {
			t.Fatalf("underlying byte at index %d was not zeroed after Destroy: %d", i, v)
		}
	}
}
