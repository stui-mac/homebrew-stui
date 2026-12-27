package master

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"

	"stui/internal/bundle"
)

// Manager coordinates multiple MasterSession instances across different host aliases.
type Manager struct {
	mu          sync.RWMutex
	sessions    map[string]*MasterSession
	bundle      *bundle.Bundle
	defaultOpts []Option
}

// NewManager creates a MasterSession manager.
func NewManager(bundle *bundle.Bundle, defaultOpts ...Option) *Manager {
	return &Manager{
		sessions:    make(map[string]*MasterSession),
		bundle:      bundle,
		defaultOpts: defaultOpts,
	}
}

// GetSession retrieves the MasterSession for a given host alias if it exists.
func (m *Manager) GetSession(host string) (*MasterSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[host]
	return s, ok
}

// GetOrCreateSession retrieves an active MasterSession or creates a fresh one.
func (m *Manager) GetOrCreateSession(host string, opts ...Option) (*MasterSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if s, ok := m.sessions[host]; ok {
		if s.GetState() == StateConnected || s.GetState() == StateConnecting {
			log.Printf("[master/mgr] Reusing active MasterSession for %q (state=%v)", host, s.GetState())
			return s, nil
		}
		if s.GetState() == StateReconnecting {
			// A fresh connect request supersedes the supervisor loop: stop
			// the old session (which cancels the loop) and build a new one.
			log.Printf("[master/mgr] Stopping reconnecting MasterSession for %q before recreating", host)
			_ = s.Stop()
		}
		log.Printf("[master/mgr] Recreating inactive MasterSession for %q (prior state=%v)", host, s.GetState())
	} else {
		log.Printf("[master/mgr] Creating new MasterSession for %q", host)
	}

	combinedOpts := make([]Option, 0, len(m.defaultOpts)+len(opts)+1)
	if m.bundle != nil {
		combinedOpts = append(combinedOpts, WithBundle(m.bundle))
	}
	combinedOpts = append(combinedOpts, m.defaultOpts...)
	combinedOpts = append(combinedOpts, opts...)

	s, err := NewSession(host, combinedOpts...)
	if err != nil {
		log.Printf("[master/mgr] Failed to initialize MasterSession for %q: %v", host, err)
		return nil, err
	}

	m.sessions[host] = s
	return s, nil
}

// Start initiates a master connection to the target host.
func (m *Manager) Start(ctx context.Context, host string, ptyMaster *os.File, opts ...Option) (*MasterSession, error) {
	s, err := m.GetOrCreateSession(host, opts...)
	if err != nil {
		return nil, err
	}

	if err := s.Start(ctx, ptyMaster); err != nil {
		return s, err
	}

	return s, nil
}

// Stop terminates the master connection for the given host.
func (m *Manager) Stop(host string) error {
	m.mu.RLock()
	s, ok := m.sessions[host]
	m.mu.RUnlock()

	if !ok {
		log.Printf("[master/mgr] Stop requested for %q but no session found", host)
		return nil
	}

	log.Printf("[master/mgr] Stopping session for %q", host)
	return s.Stop()
}

// StopAll gracefully terminates all active master sessions.
func (m *Manager) StopAll() error {
	m.mu.RLock()
	active := make([]*MasterSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		active = append(active, s)
	}
	m.mu.RUnlock()

	log.Printf("[master/mgr] StopAll stopping %d managed sessions", len(active))

	var errs []error
	for _, s := range active {
		if err := s.Stop(); err != nil {
			errs = append(errs, fmt.Errorf("error stopping %s: %w", s.Host, err))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	return nil
}

// Sessions returns all managed master sessions.
func (m *Manager) Sessions() []*MasterSession {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]*MasterSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	return list
}
