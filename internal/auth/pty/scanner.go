package pty

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"
	"sync"

	"stui/internal/auth/memzero"
)

// PromptType identifies the category of SSH authentication / verification prompt.
type PromptType string

const (
	PromptTypeNone           PromptType = "none"
	PromptTypePIN            PromptType = "pin"
	PromptTypeTouch          PromptType = "touch"
	PromptTypeHostKeyConfirm PromptType = "hostkey_confirm"
	PromptTypePassphrase     PromptType = "passphrase"
)

// PromptEvent represents a detected authentication or verification prompt.
type PromptEvent struct {
	Type   PromptType
	Prompt string
	Raw    string
}

// promptMatcher defines a regex and associated prompt type.
type promptMatcher struct {
	promptType PromptType
	regex      *regexp.Regexp
}

var defaultMatchers = []promptMatcher{
	{
		promptType: PromptTypePIN,
		regex:      regexp.MustCompile(`(?i)enter\s+pin\s+for\s+([^\r\n:]+)`),
	},
	{
		promptType: PromptTypeTouch,
		regex:      regexp.MustCompile(`(?i)confirm\s+user\s+presence\s+for\s+key\s+([^\r\n:]+)`),
	},
	{
		promptType: PromptTypeHostKeyConfirm,
		regex:      regexp.MustCompile(`(?i)are\s+you\s+sure\s+you\s+want\s+to\s+continue\s+connecting\s*\(([^)]+)\)\?`),
	},
	{
		promptType: PromptTypePassphrase,
		regex:      regexp.MustCompile(`(?i)(?:enter\s+passphrase\s+for\s+(?:key\s+)?([^\r\n:]+)|([^\r\n:]*password\s*:\s*$))`),
	},
}

// PromptCallback is called when a prompt is detected.
type PromptCallback func(event PromptEvent)

// PromptScanner reads raw byte streams (such as PTY master output),
// normalizes ANSI escape codes, detects interactive OpenSSH prompts,
// and notifies listeners immediately without waiting for trailing newlines.
type PromptScanner struct {
	mu           sync.Mutex
	downstream   io.Writer
	onPrompt     PromptCallback
	eventsChan   chan PromptEvent
	buffer       []byte
	lastMatched  PromptType
	maxBufLength int
	matchers     []promptMatcher
}

// Option configures PromptScanner.
type Option func(*PromptScanner)

// WithDownstreamWriter forwards written bytes to another io.Writer (e.g. TUI viewport).
func WithDownstreamWriter(w io.Writer) Option {
	return func(s *PromptScanner) {
		s.downstream = w
	}
}

// WithPromptCallback registers a callback for detected prompts.
func WithPromptCallback(cb PromptCallback) Option {
	return func(s *PromptScanner) {
		s.onPrompt = cb
	}
}

// WithEventsChannel sends detected prompt events to the provided channel.
func WithEventsChannel(ch chan PromptEvent) Option {
	return func(s *PromptScanner) {
		s.eventsChan = ch
	}
}

// NewPromptScanner creates a new PromptScanner instance.
func NewPromptScanner(opts ...Option) *PromptScanner {
	s := &PromptScanner{
		maxBufLength: 4096,
		matchers:     defaultMatchers,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Write processes incoming chunk of bytes from PTY output.
func (s *PromptScanner) Write(p []byte) (n int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.downstream != nil {
		n, err = s.downstream.Write(p)
	} else {
		n = len(p)
	}

	if len(p) == 0 {
		return n, err
	}

	// Append to sliding window buffer
	s.buffer = append(s.buffer, p...)
	if len(s.buffer) > s.maxBufLength {
		// Memory hygiene: zero the evicted prefix before dropping it. The
		// window can hold text around password/PIN prompts; leaving stale
		// copies of the discarded tail in freed capacity would defeat the
		// point of wiping on Reset.
		drop := len(s.buffer) - s.maxBufLength
		memzero.Bytes(s.buffer[:drop])
		s.buffer = s.buffer[drop:]
	}

	s.scanBufferLocked()
	return n, err
}

// scanBufferLocked analyzes the current buffer content for matching prompts.
func (s *PromptScanner) scanBufferLocked() {
	clean := StripANSI(string(s.buffer))
	// Look at the trailing portion of the text
	for _, m := range s.matchers {
		matches := m.regex.FindStringSubmatch(clean)
		if len(matches) > 0 {
			fullPrompt := strings.TrimSpace(matches[0])
			// Prevent repeated rapid triggers of the same exact prompt type on every single byte
			if s.lastMatched == m.promptType {
				continue
			}
			s.lastMatched = m.promptType
			ev := PromptEvent{
				Type:   m.promptType,
				Prompt: fullPrompt,
				Raw:    string(s.buffer),
			}

			if s.onPrompt != nil {
				go s.onPrompt(ev)
			}
			if s.eventsChan != nil {
				select {
				case s.eventsChan <- ev:
				default:
					go func(event PromptEvent) {
						s.eventsChan <- event
					}(ev)
				}
			}
			break
		}
	}
}

// Reset clears the matched state and internal sliding buffer. The buffer
// contents (which may include text around password/PIN prompts) are zeroed
// first, not just dropped.
func (s *PromptScanner) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	memzero.Bytes(s.buffer)
	s.buffer = nil
	s.lastMatched = PromptTypeNone
}

// Stream reads from an io.Reader asynchronously and feeds bytes into the PromptScanner until EOF or ctx cancel.
func (s *PromptScanner) Stream(ctx context.Context, r io.Reader) error {
	buf := make([]byte, 256)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, err := r.Read(buf)
		if n > 0 {
			if _, wErr := s.Write(buf[:n]); wErr != nil {
				return wErr
			}
		}
		if err != nil {
			if err == io.EOF || err == io.ErrClosedPipe {
				return nil
			}
			return err
		}
	}
}

// SanitizeViewportOutput sanitizes terminal output for TUI display (stripping control chars if desired).
func SanitizeViewportOutput(raw []byte) string {
	cleaned := StripANSIBytes(raw)
	return string(bytes.ReplaceAll(cleaned, []byte{'\r', '\n'}, []byte{'\n'}))
}
