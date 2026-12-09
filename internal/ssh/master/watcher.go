package master

import (
	"bytes"
	"io"
	"sync"
)

// tokenWatcher is an io.Writer that scans incoming byte streams for a target token
// (e.g., "STUI_READY") and fires a callback upon first match.
type tokenWatcher struct {
	mu      sync.Mutex
	token   []byte
	onMatch func()
	matched bool
	buf     []byte
	out     io.Writer
	maxBuf  int
}

// newTokenWatcher creates a watcher searching for the specified token.
// If out is non-nil, written bytes are also forwarded to out.
func newTokenWatcher(token string, onMatch func(), out io.Writer) *tokenWatcher {
	tb := []byte(token)
	return &tokenWatcher{
		token:   tb,
		onMatch: onMatch,
		out:     out,
		maxBuf:  len(tb) * 4,
	}
}

// Write processes incoming data, passes it through to downstream writer if configured,
// and checks for the token match across write boundaries.
func (w *tokenWatcher) Write(p []byte) (n int, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.out != nil {
		n, err = w.out.Write(p)
	} else {
		n = len(p)
	}

	if w.matched || len(p) == 0 {
		return n, err
	}

	// Append new data to internal search buffer
	w.buf = append(w.buf, p...)

	// Check if token exists in buffer
	if bytes.Contains(w.buf, w.token) {
		w.matched = true
		w.buf = nil // Free buffer
		if w.onMatch != nil {
			go w.onMatch()
		}
		return n, err
	}

	// Keep only the trailing bytes needed to match token across chunk boundaries
	if len(w.buf) > w.maxBuf {
		overlap := len(w.token) - 1
		if overlap < 0 {
			overlap = 0
		}
		if len(w.buf) > overlap {
			w.buf = w.buf[len(w.buf)-overlap:]
		}
	}

	return n, err
}

// IsMatched returns whether the token has been detected.
func (w *tokenWatcher) IsMatched() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.matched
}
