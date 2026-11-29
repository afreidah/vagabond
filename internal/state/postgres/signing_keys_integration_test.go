//go:build integration

// -------------------------------------------------------------------------------
// Signing Key Store Integration Tests
//
// Author: Alex Freidah
//
// The signing key rules, run against Postgres and CockroachDB through
// pgtest.Each, and servers racing to rotate at once.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the signing key rules every store keeps, each on a store
// with every table emptied.
func TestSigningKeys_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.SigningKeyContract(t, func(t *testing.T) statetest.SigningKeyStore { return pgtest.Open(t, e) })
	})
}

// The case the serializable transaction exists for. Twenty servers find the
// key due and rotate with the same cutoff at once, and exactly one key is
// stored.
func TestRotateSigningKey_ConcurrentRotationsStoreOne(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, _ *pgtest.Engine, store *postgres.Store) {
		ctx := t.Context()

		const attempts = 20

		now := time.Now()

		var (
			wg     sync.WaitGroup
			stored atomic.Int64
		)

		for i := range attempts {
			key := state.SigningKey{ID: fmt.Sprintf("key-%d", i), Created: now, Private: []byte{byte(i)}}

			wg.Go(func() {
				ok, err := store.RotateSigningKey(ctx, key, now)
				if err != nil {
					t.Errorf("RotateSigningKey(%s) = %v", key.ID, err)
				}

				if ok {
					stored.Add(1)
				}
			})
		}

		wg.Wait()

		keys, err := store.SigningKeys(ctx)
		if err != nil {
			t.Fatalf("SigningKeys() = %v", err)
		}

		if stored.Load() != 1 || len(keys) != 1 {
			t.Errorf("%d of %d rotations stored and %d keys listed, want 1 and 1", stored.Load(), attempts, len(keys))
		}
	})
}
