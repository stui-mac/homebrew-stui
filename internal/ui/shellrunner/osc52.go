package shellrunner

import (
	"bytes"
	"encoding/base64"
	"log"
	"strings"
)

// osc52Prefix starts every OSC 52 clipboard sequence: ESC ] 52 ;
var osc52Prefix = []byte("\x1b]52;")

// osc52MaxPending bounds the bytes kept while a single OSC 52 sequence is
// being received.(tmux may emit very large selections; anything beyond this
// is treated as a corrupted stream and dropped.)
const osc52MaxPending = 4 << 20

// Osc52Watcher incrementally extracts OSC 52 clipboard payloads — the
// "ESC ] 52 ; SELECTION ; BASE64 BEL" (or ST-terminated) sequences programs
// emit to write the clipboard — from a raw terminal output stream and reports
// each decoded string to its callback.
//
// It exists because the embedded tmux client cannot reach the local clipboard
// directly: with tmux's "set-clipboard on", a completed mouse selection is
// emitted as OSC 52 on the PTY, and this watcher turns it into a local copy.
// Sequences may be split across arbitrary chunk boundaries (tmux writes its
// output in bounded chunks), so the watcher keeps a pending tail between
// Feed calls. Feeding is not safe for concurrent use; one watcher belongs to
// one terminal's output stream.
type Osc52Watcher struct {
	pending []byte
	out     func(text string)
}

// NewOsc52Watcher returns a watcher that delivers every decoded, non-empty
// clipboard payload to out.
func NewOsc52Watcher(out func(text string)) *Osc52Watcher {
	return &Osc52Watcher{out: out}
}

// Feed processes one chunk of raw terminal output.
func (w *Osc52Watcher) Feed(p []byte) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.Index(w.pending, osc52Prefix)
		if i < 0 {
			// No (complete) prefix yet: keep only the tail that could still
			// start a sequence across the chunk boundary.
			if n := len(osc52Prefix) - 1; len(w.pending) > n {
				w.pending = append([]byte(nil), w.pending[len(w.pending)-n:]...)
			}
			return
		}
		w.pending = w.pending[i:]

		payload, end, complete := scanOsc52(w.pending)
		if !complete {
			if len(w.pending) > osc52MaxPending {
				log.Printf("[shellrunner] OSC 52 sequence exceeded %d bytes without terminator, dropping", osc52MaxPending)
				w.pending = nil
			}
			return // incomplete: wait for more bytes
		}
		w.pending = append([]byte(nil), w.pending[end:]...)
		if text, ok := decodeOsc52Payload(payload); ok && text != "" {
			w.out(text)
		}
	}
}

// scanOsc52 splits one buffered OSC 52 sequence (which must start with
// osc52Prefix) into its "selection;base64" payload and the number of bytes
// consumed. complete is false while the terminator has not arrived yet.
func scanOsc52(b []byte) (payload []byte, end int, complete bool) {
	for j := len(osc52Prefix); j < len(b); j++ {
		switch b[j] {
		case 0x07: // BEL terminator
			return b[len(osc52Prefix):j], j + 1, true
		case 0x1b: // possible ST (ESC \) terminator
			if j+1 >= len(b) {
				return nil, 0, false // need one more byte
			}
			if b[j+1] == '\\' {
				return b[len(osc52Prefix):j], j + 2, true
			}
			// A bare ESC that is not ST: treat the sequence as broken.
			return nil, 0, false
		}
	}
	return nil, 0, false
}

// decodeOsc52Payload decodes the "selection;base64" body of an OSC 52
// sequence. Empty base64 (a clipboard-clear request) yields ok=false.
func decodeOsc52Payload(payload []byte) (string, bool) {
	parts := strings.SplitN(string(payload), ";", 2)
	if len(parts) != 2 || parts[1] == "" {
		return "", false
	}
	data, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		log.Printf("[shellrunner] OSC 52 payload is not valid base64: %v", err)
		return "", false
	}
	return string(data), true
}
