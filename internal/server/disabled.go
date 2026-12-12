// -------------------------------------------------------------------------------
// Disabled Providers and Nodes
//
// Author: Alex Freidah
//
// What the provider and node routes share for turning one off: stamping who
// asked and when, reading what the store holds disabled into the registry, and
// the record as the wire carries it. The server that took a request applies the
// change before answering, and the others read it within disabledInterval.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/state"
)

// disabling is the record of the caller of r turning something off now.
func (s *Server) disabling(r *http.Request) state.Disabled {
	return state.Disabled{At: s.now().UTC(), By: caller(r)}
}

// refreshDisabled reads which providers and nodes operators turned off
// through the API and hands them to the registry. A failed read keeps the
// last set.
func (s *Server) refreshDisabled(ctx context.Context) error {
	disabled, err := s.disabled.Disabled(ctx)
	if err != nil {
		return fmt.Errorf("reading disabled providers and nodes: %w", err)
	}

	s.registry.SetDisabled(disabled)

	return nil
}

// disabledStub is d as the wire carries it, or nil when nothing is disabled.
func disabledStub(d *state.Disabled) *api.Disabled {
	if d == nil {
		return nil
	}

	out := &api.Disabled{At: d.At.UTC(), By: d.By}
	if !d.Deadline.IsZero() {
		out.Deadline = new(d.Deadline.UTC())
	}

	return out
}
