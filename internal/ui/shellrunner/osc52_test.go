package shellrunner

import (
	"encoding/base64"
	"strings"
	"testing"
)

func osc52Seq(selection, text string, st bool) string {
	enc := base64.StdEncoding.EncodeToString([]byte(text))
	if st {
		return "\x1b]52;" + selection + ";" + enc + "\x1b\\"
	}
	return "\x1b]52;" + selection + ";" + enc + "\x07"
}

func TestOsc52WatcherBEL(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	w.Feed([]byte("some output " + osc52Seq("c", "hello clipboard", false) + " more output"))
	if len(got) != 1 || got[0] != "hello clipboard" {
		t.Fatalf("got %q, want [hello clipboard]", got)
	}
}

func TestOsc52WatcherST(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	w.Feed([]byte(osc52Seq("p", "via ST terminator", true)))
	if len(got) != 1 || got[0] != "via ST terminator" {
		t.Fatalf("got %q, want [via ST terminator]", got)
	}
}

func TestOsc52WatcherSplitAcrossChunks(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	seq := []byte("prefix" + osc52Seq("c", "split payload across writes", false) + "suffix")
	// Feed every possible split point: the watcher must reconstruct the
	// sequence no matter where the chunk boundaries fall.
	for cut := 1; cut < len(seq); cut++ {
		got = nil
		w = NewOsc52Watcher(func(s string) { got = append(got, s) })
		w.Feed(seq[:cut])
		w.Feed(seq[cut:])
		if len(got) != 1 || got[0] != "split payload across writes" {
			t.Fatalf("cut=%d: got %q, want one payload", cut, got)
		}
	}
}

func TestOsc52WatcherMultipleAndNoise(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	// Two sequences in one chunk, a clear request (empty payload, must be
	// ignored) and an invalid-base64 payload (ignored, no crash).
	feed := "a" + osc52Seq("c", "first", false) + osc52Seq("c", "", false) +
		"\x1b]52;c;!!!not-base64\x07" + osc52Seq("0", "second", true) + "b"
	w.Feed([]byte(feed))
	if len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("got %q, want [first second]", got)
	}
}

func TestOsc52WatcherIgnoresOtherOSC(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	// OSC 0 (set title) and OSC 4 (color) must pass through untouched.
	w.Feed([]byte("\x1b]0;title\x07\x1b]4;1;rgb:ff/00/00\x07" + osc52Seq("c", "kept", false)))
	if len(got) != 1 || got[0] != "kept" {
		t.Fatalf("got %q, want [kept]", got)
	}
}

func TestOsc52WatcherHugePayloadBounded(t *testing.T) {
	var got []string
	w := NewOsc52Watcher(func(s string) { got = append(got, s) })
	// An unterminated sequence must not grow the pending buffer forever.
	big := strings.Repeat("x", osc52MaxPending+1024)
	w.Feed([]byte("\x1b]52;c;" + big))
	w.Feed([]byte("y"))
	if len(w.pending) > osc52MaxPending {
		t.Fatalf("pending buffer grew beyond the bound: %d", len(w.pending))
	}
	if len(got) != 0 {
		t.Fatalf("expected no payloads, got %q", got)
	}
}
