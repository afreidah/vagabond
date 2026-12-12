// -------------------------------------------------------------------------------
// Memory Disabled Providers and Nodes
//
// Author: Alex Freidah
//
// The providers and nodes turned off through the API, kept in a map for a
// server started with -dev and for tests. Follows the same rules as the
// Postgres store and is lost with the process.
// -------------------------------------------------------------------------------

package memory

import (
	"context"
	"maps"
	"sync"

	"github.com/afreidah/vagabond/internal/state"
)

// Disabled holds every disabled provider and node by kind and name.
type Disabled struct {
	mu       sync.Mutex
	disabled map[state.Ref]state.Disabled
}

// NewDisabled returns a store in which nothing is disabled.
func NewDisabled() *Disabled {
	return &Disabled{disabled: make(map[state.Ref]state.Disabled)}
}

// Disable stores that an operator turned ref off. If it is already off, the
// stored time and name are kept; a deadline in d replaces the stored one, and
// none keeps it.
func (s *Disabled) Disable(_ context.Context, ref state.Ref, d state.Disabled) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if stored, ok := s.disabled[ref]; ok {
		if !d.Deadline.IsZero() {
			stored.Deadline = d.Deadline
		}

		d = stored
	}

	s.disabled[ref] = d

	return nil
}

// Enable deletes ref's record, turning it back on and ending any drain. One
// that was not disabled is left alone.
func (s *Disabled) Enable(_ context.Context, ref state.Ref) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.disabled, ref)

	return nil
}

// Disabled returns a copy of every disabled provider and node. An empty map
// means none is.
func (s *Disabled) Disabled(context.Context) (map[state.Ref]state.Disabled, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return maps.Clone(s.disabled), nil
}
