package config

import (
	"sync"
	"sync/atomic"
)

// Store holds the current configuration snapshot. Snapshots returned by Get
// must be treated as read-only; all changes go through Update.
type Store struct {
	path      string
	mu        sync.Mutex // serialises Update
	cur       atomic.Pointer[Config]
	lmu       sync.Mutex
	listeners []func(old, new *Config)
}

// NewStore creates a store for the file at path with the initial snapshot c.
func NewStore(path string, c *Config) *Store {
	s := &Store{path: path}
	s.cur.Store(c)
	return s
}

// Get returns the current snapshot.
func (s *Store) Get() *Config { return s.cur.Load() }

// Path returns the INI file path.
func (s *Store) Path() string { return s.path }

// Update clones the current snapshot, applies fn, validates, saves the file
// and swaps the snapshot in. If any step fails nothing is swapped or written.
// Listeners are notified after a successful swap.
func (s *Store) Update(fn func(c *Config) error) error {
	s.mu.Lock()
	old := s.cur.Load()
	n := old.Clone()
	if err := fn(n); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := n.Validate(); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := n.Save(s.path); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cur.Store(n)
	s.mu.Unlock()

	s.lmu.Lock()
	ls := append(([]func(old, new *Config))(nil), s.listeners...)
	s.lmu.Unlock()
	for _, l := range ls {
		l(old, n)
	}
	return nil
}

// OnChange registers fn to be called after every successful Update.
func (s *Store) OnChange(fn func(old, new *Config)) {
	s.lmu.Lock()
	s.listeners = append(s.listeners, fn)
	s.lmu.Unlock()
}

// ReplaceWith returns an Update function that replaces the whole
// configuration with src (used by reload), keeping BaseDir.
func ReplaceWith(src *Config) func(c *Config) error {
	return func(c *Config) error {
		base := c.BaseDir
		*c = *src.Clone()
		if c.BaseDir == "" {
			c.BaseDir = base
		}
		return nil
	}
}
