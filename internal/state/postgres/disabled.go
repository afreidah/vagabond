// -------------------------------------------------------------------------------
// Disabled Providers and Nodes
//
// Author: Alex Freidah
//
// Reads and writes the disabled table. Each call is a single statement, so none
// needs the retrying transaction other writes use. If two servers disable the
// same provider or node at once, both calls succeed and the row keeps whichever
// was written first, with the later drain's deadline.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"

	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/state"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// Disable stores that an operator turned ref off. If it is already off, the
// stored time and name are kept; a deadline in d replaces the stored one, and
// none keeps it.
func (s *Store) Disable(ctx context.Context, ref state.Ref, d state.Disabled) error {
	err := s.queries.Disable(ctx, db.DisableParams{
		Kind: string(ref.Kind), Name: ref.Name,
		DisabledAt: d.At, DisabledBy: d.By, DrainDeadline: nullTime(d.Deadline),
	})
	if err != nil {
		return fmt.Errorf("disable %s %s: %w", ref.Kind, ref.Name, err)
	}

	return nil
}

// Enable deletes ref's row, turning it back on and ending any drain. One that
// was not disabled is left alone.
func (s *Store) Enable(ctx context.Context, ref state.Ref) error {
	if err := s.queries.Enable(ctx, db.EnableParams{Kind: string(ref.Kind), Name: ref.Name}); err != nil {
		return fmt.Errorf("enable %s %s: %w", ref.Kind, ref.Name, err)
	}

	return nil
}

// Disabled returns every provider and node turned off through the API. An
// empty map means none is.
func (s *Store) Disabled(ctx context.Context) (map[state.Ref]state.Disabled, error) {
	rows, err := s.queries.ListDisabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("list disabled: %w", err)
	}

	out := make(map[state.Ref]state.Disabled, len(rows))
	for _, row := range rows {
		out[state.Ref{Kind: state.Kind(row.Kind), Name: row.Name}] = state.Disabled{
			At: row.DisabledAt, By: row.DisabledBy, Deadline: ptr.Deref(row.DrainDeadline),
		}
	}

	return out, nil
}
