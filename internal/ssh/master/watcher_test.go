package master

import (
	"bytes"
	"sync/atomic"
	"testing"
)

func TestTokenWatcher_ExactMatch(t *testing.T) {
	var matched int32
	var outBuf bytes.Buffer

	w := newTokenWatcher("STUI_READY", func() {
		atomic.AddInt32(&matched, 1)
	}, &outBuf)

	input := "Connecting to host...\nAuthenticated.\nSTUI_READY\n"
	n, err := w.Write([]byte(input))
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if n != len(input) {
		t.Errorf("Expected %d bytes written, got %d", len(input), n)
	}

	if outBuf.String() != input {
		t.Errorf("Downstream buffer mismatch: expected %q, got %q", input, outBuf.String())
	}

	if !w.IsMatched() {
		t.Errorf("Expected IsMatched to be true")
	}
}

func TestTokenWatcher_ChunkedMatch(t *testing.T) {
	var matched int32

	w := newTokenWatcher("STUI_READY", func() {
		atomic.AddInt32(&matched, 1)
	}, nil)

	chunks := []string{"ST", "UI_", "REA", "DY\n"}
	for _, chunk := range chunks {
		_, err := w.Write([]byte(chunk))
		if err != nil {
			t.Fatalf("Write failed: %v", err)
		}
	}

	if !w.IsMatched() {
		t.Errorf("Expected token to be matched across chunks")
	}
}

func TestTokenWatcher_NoMatch(t *testing.T) {
	var matched int32

	w := newTokenWatcher("STUI_READY", func() {
		atomic.AddInt32(&matched, 1)
	}, nil)

	_, _ = w.Write([]byte("Permission denied (publickey).\n"))
	if w.IsMatched() {
		t.Errorf("Expected not matched")
	}
	if atomic.LoadInt32(&matched) != 0 {
		t.Errorf("Expected callback not fired")
	}
}
