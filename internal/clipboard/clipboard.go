// Package clipboard centralizes every clipboard write/read in stui so the
// secret-hygiene rules (sensitive copies auto-clear after a TTL) live in one
// place instead of being re-implemented per UI package.
//
// Writes mirror the historical stui strategy: an OSC 52 sequence is emitted
// for tmux/screen/remote-terminal integration and the native clipboard
// (pbcopy, xclip, wl-copy, Windows API) is written as well. Either path
// succeeding is enough; failures are only logged.
//
// Documented limitations (by design, see TASK-secrets-hygiene.md):
//
//   - OSC 52 pushes the text into the *terminal emulator's* clipboard and
//     some terminals keep OSC 52 payloads in their scrollback/history. stui
//     can only clear the system clipboard it controls; terminal-side history
//     is out of reach.
//   - tmux keeps its own paste buffers; a tmux copy retained in a tmux buffer
//     is not cleared by this package.
package clipboard

import (
	"errors"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/atotto/clipboard"
	osc52 "github.com/aymanbagabas/go-osc52/v2"
)

// DefaultSensitiveTTL is how long sensitive clipboard content (private key
// material, passphrases) survives before an auto-clear wipes it — provided
// only if the clipboard still holds exactly what we wrote (a later user copy
// is never clobbered). 0 means never clear.
//
// This is a package-level default until the prefs store (TASK-sftp-file-
// operations.md Part 1) lands, at which point it becomes a user setting.
var DefaultSensitiveTTL = 60 * time.Second

// Native clipboard hooks; swapped out by tests to avoid touching the real
// system clipboard.
var (
	writeNative = clipboard.WriteAll
	readNative  = clipboard.ReadAll
)

// mu serializes clear-on-expiry checks against concurrent copies so a timer
// firing for an old copy can never observe a half-written newer one.
var mu sync.Mutex

// Write copies text to both the system clipboard and the terminal via OSC 52.
// It is the low-level primitive; prefer CopyNormal/CopySensitive/Copy which
// apply the classification policy.
func Write(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to copy")
	}

	mu.Lock()
	defer mu.Unlock()

	oscSeq := osc52.New(text)
	switch {
	case os.Getenv("TMUX") != "":
		_, _ = oscSeq.Tmux().WriteTo(os.Stderr)
	case strings.HasPrefix(os.Getenv("TERM"), "screen"):
		_, _ = oscSeq.Screen().WriteTo(os.Stderr)
	default:
		_, _ = oscSeq.WriteTo(os.Stderr)
	}

	if err := writeNative(text); err != nil {
		log.Printf("[clipboard] Native clipboard write returned: %v (OSC 52 sequence was also sent)", err)
	}
	return nil
}

// CopyNormal copies text with no auto-clear: public keys, fingerprints,
// regular terminal selections and anything else not classified as sensitive.
func CopyNormal(text string) error {
	return Write(text)
}

// CopySensitive copies text and, after ttl elapses, clears the clipboard —
// but only if it still contains exactly this text (read-back compare). If the
// user copied something else in the meantime, their content is left alone.
// ttl <= 0 disables the auto-clear.
func CopySensitive(text string, ttl time.Duration) error {
	if err := Write(text); err != nil {
		return err
	}
	if ttl > 0 {
		time.AfterFunc(ttl, func() {
			if err := ClearIfStillCurrent(text); err != nil {
				log.Printf("[clipboard] Sensitive clipboard auto-clear failed: %v", err)
			}
		})
	}
	return nil
}

// Copy copies text with automatic sensitivity classification: content that
// LooksLikeSecret (private key material, embedded passwords/tokens, long
// high-entropy base64 blobs) is treated as sensitive and auto-clears after
// DefaultSensitiveTTL; everything else is a plain copy. Callers on key-handling
// paths use this so future private-key copy features inherit the policy.
func Copy(text string) error {
	if LooksLikeSecret(text) {
		return CopySensitive(text, DefaultSensitiveTTL)
	}
	return CopyNormal(text)
}

// Read returns the current system clipboard contents, or "" when the
// clipboard is unavailable or empty.
func Read() string {
	text, err := readNative()
	if err != nil {
		log.Printf("[clipboard] Clipboard read failed: %v", err)
		return ""
	}
	return text
}

// ClearIfStillCurrent empties the clipboard when (and only when) it currently
// holds exactly text — ignoring a single trailing newline, which some
// xclip-era implementations append on read-back. Returns an error only when
// the clearing write itself fails.
func ClearIfStillCurrent(text string) error {
	mu.Lock()
	defer mu.Unlock()

	current, err := readNative()
	if err != nil {
		return err
	}
	if strings.TrimRight(current, "\n") != strings.TrimRight(text, "\n") {
		// The user copied something else since: never clobber their content.
		return nil
	}
	return writeNative("")
}

// --- Secret-content heuristics ---------------------------------------------

var (
	// "BEGIN <anything> PRIVATE KEY" (also matches "BEGIN OPENSSH PRIVATE KEY").
	privateKeyHeaderRe = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	// password=/passphrase=/token=/secret= followed by a value.
	credentialKVRe = regexp.MustCompile(`(?i)\b(password|passphrase|passwd|token|secret)s?\s*[=:]\s*\S+`)
	// A long run of base64-ish characters.
	base64RunRe = regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`)
)

// LooksLikeSecret reports whether text has the shape of secret material:
// a PEM private-key header, an embedded password/token assignment, or a
// high-entropy base64 run (>= 40 chars mixing at least three character
// classes — plain hex digests like git SHAs do not trip it).
//
// It is intentionally a heuristic used for warnings and auto-clear policy,
// never for security decisions.
func LooksLikeSecret(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if privateKeyHeaderRe.MatchString(text) || credentialKVRe.MatchString(text) {
		return true
	}
	for _, m := range base64RunRe.FindAllStringSubmatchIndex(text, -1) {
		start := m[0]
		// SHA256 fingerprints are long mixed-class base64 but explicitly
		// non-sensitive: skip runs directly introduced by "SHA256:".
		if start >= 7 && strings.EqualFold(text[start-7:start], "SHA256:") {
			continue
		}
		if highEntropyBase64(text[start:m[1]]) {
			return true
		}
	}
	return false
}

// highEntropyBase64 approximates "looks like a key/blob, not prose": the run
// must mix at least three of the four character classes lower/upper/digit/
// symbol (+ or /). Hex strings (two classes) and words (fewer) stay silent.
func highEntropyBase64(run string) bool {
	var classes int
	var sawLower, sawUpper, sawDigit, sawSymbol bool
	for _, r := range run {
		switch {
		case r >= 'a' && r <= 'z':
			sawLower = true
		case r >= 'A' && r <= 'Z':
			sawUpper = true
		case r >= '0' && r <= '9':
			sawDigit = true
		case r == '+' || r == '/':
			sawSymbol = true
		}
	}
	classes = 0
	for _, ok := range []bool{sawLower, sawUpper, sawDigit, sawSymbol} {
		if ok {
			classes++
		}
	}
	return classes >= 3
}
