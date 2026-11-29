// -------------------------------------------------------------------------------
// Memory Signing Keys
//
// Author: Alex Freidah
//
// The server's identity signing keys, kept in a slice for a server started
// with -dev and for tests. Follows the same rules as the Postgres store and is
// lost with the process.
// -------------------------------------------------------------------------------

package memory

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/state"
)

// SigningKeys holds every stored signing key, in the order they were stored.
type SigningKeys struct {
	mu   sync.Mutex
	keys []state.SigningKey
}

// NewSigningKeys returns a store that holds no signing key, as a server finds
// before its first rotation.
func NewSigningKeys() *SigningKeys {
	return &SigningKeys{}
}

// SigningKeys returns a copy of every stored signing key, newest first, so a
// caller cannot change what the store holds.
func (s *SigningKeys) SigningKeys(context.Context) ([]state.SigningKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]state.SigningKey, len(s.keys))
	for i, key := range s.keys {
		key.Private = bytes.Clone(key.Private)
		out[i] = key
	}

	slices.SortStableFunc(out, func(a, b state.SigningKey) int { return b.Created.Compare(a.Created) })

	return out, nil
}

// RotateSigningKey stores a copy of key unless a stored key was created at or
// after after, and reports whether it stored it. The lock makes the check and
// the store one step, so of several rotations at once only one stores.
func (s *SigningKeys) RotateSigningKey(_ context.Context, key state.SigningKey, after time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	recent := slices.ContainsFunc(s.keys, func(k state.SigningKey) bool { return !k.Created.Before(after) })
	if recent {
		return false, nil
	}

	key.Private = bytes.Clone(key.Private)
	s.keys = append(s.keys, key)

	return true, nil
}

// DeleteSigningKey deletes the signing key with id. A key already deleted is
// not an error.
func (s *SigningKeys) DeleteSigningKey(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.keys = slices.DeleteFunc(s.keys, func(k state.SigningKey) bool { return k.ID == id })

	return nil
}
