// -------------------------------------------------------------------------------
// Signing Keys
//
// Author: Alex Freidah
//
// Reads and writes the signing_keys table. A rotation checks for a recent key
// and inserts in one serializable transaction, retried on conflict, so servers
// rotating at once store one key. Listing and deleting are single statements.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/afreidah/vagabond/internal/state"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// SigningKeys returns every stored signing key, newest first. An empty slice
// means none has been made yet.
func (s *Store) SigningKeys(ctx context.Context) ([]state.SigningKey, error) {
	rows, err := s.queries.ListSigningKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list signing keys: %w", err)
	}

	out := make([]state.SigningKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, state.SigningKey{ID: row.ID, Created: row.CreatedAt, Private: row.PrivateKey})
	}

	return out, nil
}

// RotateSigningKey stores key unless a stored key was created at or after
// after, and reports whether it stored it. Of several servers rotating at once
// with the same after, one stores its key and the rest find that one.
func (s *Store) RotateSigningKey(ctx context.Context, key state.SigningKey, after time.Time) (bool, error) {
	var stored bool

	err := s.serializable(ctx, func(q *db.Queries) error {
		recent, err := q.SigningKeySince(ctx, after)
		if err != nil {
			return fmt.Errorf("read signing keys: %w", err)
		}

		// Set on every attempt, since a retry can find the key another server stored
		stored = !recent
		if recent {
			return nil
		}

		err = q.InsertSigningKey(ctx, db.InsertSigningKeyParams{
			ID: key.ID, CreatedAt: key.Created, PrivateKey: key.Private,
		})
		if err != nil {
			return fmt.Errorf("insert signing key %s: %w", key.ID, err)
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	return stored, nil
}

// DeleteSigningKey deletes the signing key with id. A key already deleted,
// by this server or another, is not an error.
func (s *Store) DeleteSigningKey(ctx context.Context, id string) error {
	if err := s.queries.DeleteSigningKey(ctx, id); err != nil {
		return fmt.Errorf("delete signing key %s: %w", id, err)
	}

	return nil
}
