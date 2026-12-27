// Package logredact filters secret material out of debug logs.
//
// It is applied at the single tea.LogToFile boundary in cmd/stui: every line
// written to stui-debug.log passes through Redact first. Redaction is
// fail-safe and always on in v1 — there is deliberately no opt-out.
//
// Rules (loud rather than clever):
//
//   - key=value assignments for known secret keys (password, passphrase,
//     passwd, token, secret, otp) have their value replaced;
//   - ssh/ssh-keygen passphrase flags (-N, -P) with a value have the
//     value replaced (lowercase -p is the ssh port flag and is left alone);
//     file *paths* (IdentityFile, -f, -i) are NOT secret and are left intact;
//   - long (>= 200 char) base64 blobs on lines mentioning "private"/"BEGIN"
//     are replaced with <redacted:NNN bytes>;
//   - the payload lines of multi-line PEM blocks (everything between
//     -----BEGIN ... and -----END ...) are replaced wholesale, since a key
//     dump split across lines defeats any single-line rule.
package logredact

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
)

var (
	// password=x, passphrase=x, token: x, ... — value replaced, key kept.
	credentialKVRe = regexp.MustCompile(`(?i)\b(password|passphrase|passwd|token|secret|otp)(s?)(\s*[=:]\s*)(\S+)`)

	// ssh/ssh-keygen passphrase flags with a following value: -N val, -P val.
	// The value may be a quoted string or a bare token that does not start
	// with "-" (so valueless flags like "ssh -M -N -S sock host" are left
	// alone). Empty values (-N "") stay as-is: there is nothing to hide.
	// Lowercase -p is deliberately excluded: in ssh it is the port flag, not
	// a passphrase.
	passphraseFlagRe = regexp.MustCompile(`(^|\s)(-[NP])(\s+)("[^"]+"|[^\s-"][^\s]*)`)

	// Long base64-ish blobs (only redacted on private/BEGIN lines).
	longBlobRe = regexp.MustCompile(`[A-Za-z0-9+/=]{200,}`)
)

// Redact applies the single-line redaction rules to one log line (without its
// trailing newline).
func Redact(line string) string {
	lower := strings.ToLower(line)
	inPrivateContext := strings.Contains(lower, "private") || strings.Contains(line, "BEGIN")

	line = credentialKVRe.ReplaceAllString(line, "${1}${2}${3}<redacted>")
	line = passphraseFlagRe.ReplaceAllString(line, "${1}${2}${3}<redacted>")

	if inPrivateContext {
		line = longBlobRe.ReplaceAllStringFunc(line, func(m string) string {
			return fmt.Sprintf("<redacted:%d bytes>", len(m))
		})
	}
	return line
}

// Writer is an io.Writer that redacts every complete line written through it
// before forwarding. It tracks multi-line PEM blocks across Write calls, so a
// private key dumped line-by-line never reaches the underlying writer.
//
// The zero value is not usable; construct with NewWriter.
type Writer struct {
	mu        sync.Mutex
	w         io.Writer
	pending   []byte // trailing partial line not yet terminated by \n
	inPEM     bool   // inside a -----BEGIN/-----END block
	redactPEM bool   // the open PEM block is a private-key block
}

// NewWriter returns a Writer that redacts lines forwarded to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// Write buffers p, redacts every complete line and forwards it. The trailing
// partial line (if any) is held until its newline arrives or Flush is called.
func (cw *Writer) Write(p []byte) (int, error) {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	n := len(p)
	cw.pending = append(cw.pending, p...)

	for {
		idx := bytes.IndexByte(cw.pending, '\n')
		if idx < 0 {
			break
		}
		line := string(cw.pending[:idx])
		cw.pending = cw.pending[idx+1:]
		cw.writeLine(line)
	}
	return n, nil
}

// writeLine processes one newline-free line. Callers must hold cw.mu.
func (cw *Writer) writeLine(line string) {
	out := line

	switch {
	case cw.inPEM:
		if strings.Contains(line, "-----END") {
			cw.inPEM = false
			cw.redactPEM = false
			// The END marker is not secret; keep it for context.
		} else if cw.redactPEM {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				out = "<redacted PEM content>"
			}
			// Blank lines inside the block are harmless; keep them.
		} else {
			// Non-private PEM block (e.g. a certificate): still redact
			// payloads to stay conservative, but keep it cheap.
			out = Redact(line)
		}
	case strings.Contains(line, "-----BEGIN"):
		cw.inPEM = true
		cw.redactPEM = strings.Contains(strings.ToUpper(line), "PRIVATE")
		// The BEGIN marker itself contains no key material.
		out = Redact(line)
	default:
		out = Redact(line)
	}

	_, _ = io.WriteString(cw.w, out+"\n")
}

// Flush forwards any buffered partial line (with a trailing newline) so a
// final, unterminated log record is not lost.
func (cw *Writer) Flush() {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	if len(cw.pending) > 0 {
		line := string(cw.pending)
		cw.pending = nil
		cw.writeLine(line)
	}
}
