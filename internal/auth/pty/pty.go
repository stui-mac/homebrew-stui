package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
)

// Session represents an active PTY session wrapping a child command.
type Session struct {
	Cmd       *exec.Cmd
	PTYMaster *os.File
	Scanner   *PromptScanner

	mu     sync.Mutex
	closed bool
}

// Start launches a command attached to a pseudo-terminal.
func Start(cmd *exec.Cmd, scannerOpts ...Option) (*Session, error) {
	if cmd == nil {
		return nil, errors.New("cmd cannot be nil")
	}

	ptyMaster, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to start process in pty: %w", err)
	}

	scanner := NewPromptScanner(scannerOpts...)

	s := &Session{
		Cmd:       cmd,
		PTYMaster: ptyMaster,
		Scanner:   scanner,
	}

	return s, nil
}

// SetSize updates the pseudo-terminal window dimensions.
func (s *Session) SetSize(rows, cols uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.PTYMaster == nil || s.closed {
		return errors.New("pty session is closed")
	}

	return pty.Setsize(s.PTYMaster, &pty.Winsize{
		Rows: rows,
		Cols: cols,
	})
}

// Write transmits raw bytes directly to PTY stdin (e.g. keystrokes or PINs).
func (s *Session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.PTYMaster == nil || s.closed {
		return 0, errors.New("pty session is closed")
	}

	return s.PTYMaster.Write(p)
}

// WriteLine writes a string followed by a newline (\n) to PTY stdin.
func (s *Session) WriteLine(line string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.PTYMaster == nil || s.closed {
		return errors.New("pty session is closed")
	}

	_, err := io.WriteString(s.PTYMaster, line+"\n")
	return err
}

// StreamOutput starts reading from PTY master into PromptScanner in the background.
func (s *Session) StreamOutput(ctx context.Context) <-chan error {
	errChan := make(chan error, 1)
	go func() {
		defer close(errChan)
		err := s.Scanner.Stream(ctx, s.PTYMaster)
		if err != nil && !errors.Is(err, context.Canceled) {
			errChan <- err
		}
	}()
	return errChan
}

// Close closes the PTY master descriptor cleanly.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}
	s.closed = true

	if s.PTYMaster != nil {
		return s.PTYMaster.Close()
	}
	return nil
}
