// -------------------------------------------------------------------------------
// Signing Key Contract
//
// Author: Alex Freidah
//
// The rules every store follows for the server's identity signing keys. A
// rotation stores its key only when every stored key is older than its cutoff,
// keys list newest first with their bytes intact, and deleting a key that is
// already gone is no error.
// -------------------------------------------------------------------------------

package statetest

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// CONTRACT
// -------------------------------------------------------------------------

// SigningKeyStore is the part of a store that keeps the server's identity
// signing keys.
type SigningKeyStore interface {
	SigningKeys(ctx context.Context) ([]state.SigningKey, error)
	RotateSigningKey(ctx context.Context, key state.SigningKey, after time.Time) (bool, error)
	DeleteSigningKey(ctx context.Context, id string) error
}

// SigningKeyContract runs every signing key rule against a fresh store from
// newStore.
func SigningKeyContract(t *testing.T, newStore func(t *testing.T) SigningKeyStore) {
	check(t, signingKeyRules, newStore)
}

// signingKeyRules are the promises SigningKeyContract checks.
var signingKeyRules = []rule[SigningKeyStore]{
	{"a store starts with no keys", noKeysAtFirst},
	{"the first rotation stores its key", firstRotationStores},
	{"a key at or after the cutoff stops a rotation", recentKeyStopsRotation},
	{"a rotation stores once every key is older than the cutoff", oldKeyLetsRotationStore},
	{"keys list newest first with their bytes intact", keysListNewestFirst},
	{"deleting a key removes only it, and deleting it again is no error", deleteRemoves},
}

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// noKeysAtFirst: a fresh store lists no keys, so a server's first rotation is
// the one that makes a key.
func noKeysAtFirst(t *testing.T, s SigningKeyStore) {
	if keys := keysIn(t, s); len(keys) != 0 {
		t.Errorf("SigningKeys() = %v, want none", keys)
	}
}

// firstRotationStores: a rotation in an empty store stores its key, whatever
// the cutoff.
func firstRotationStores(t *testing.T, s SigningKeyStore) {
	key := signingKey("first", keyEpoch)

	mustRotate(t, s, key, keyEpoch.Add(time.Hour))
	holds(t, s, key)
}

// recentKeyStopsRotation: with a key created exactly at the cutoff, or after
// it, a rotation reports false and stores nothing.
func recentKeyStopsRotation(t *testing.T, s SigningKeyStore) {
	stored := signingKey("stored", keyEpoch)

	mustRotate(t, s, stored, keyEpoch)

	for _, after := range []time.Time{keyEpoch, keyEpoch.Add(-time.Hour)} {
		ok, err := s.RotateSigningKey(t.Context(), signingKey("late", keyEpoch.Add(time.Minute)), after)
		if err != nil || ok {
			t.Errorf("RotateSigningKey(after %v) = %v, %v; want false, nil", after, ok, err)
		}
	}

	holds(t, s, stored)
}

// oldKeyLetsRotationStore: once the stored key is older than the cutoff, a
// rotation stores its key beside it.
func oldKeyLetsRotationStore(t *testing.T, s SigningKeyStore) {
	old := signingKey("old", keyEpoch)
	next := signingKey("next", keyEpoch.Add(30*24*time.Hour))

	mustRotate(t, s, old, keyEpoch)
	mustRotate(t, s, next, keyEpoch.Add(time.Microsecond))
	holds(t, s, next, old)
}

// keysListNewestFirst: keys stored out of order list by when they were made,
// newest first, each with the bytes it was stored with.
func keysListNewestFirst(t *testing.T, s SigningKeyStore) {
	middle := signingKey("middle", keyEpoch)
	newest := signingKey("newest", keyEpoch.Add(time.Hour))
	oldest := signingKey("oldest", keyEpoch.Add(-time.Hour))

	mustRotate(t, s, middle, keyEpoch)
	mustRotate(t, s, newest, keyEpoch.Add(time.Minute))
	mustRotate(t, s, oldest, keyEpoch.Add(2*time.Hour))
	holds(t, s, newest, middle, oldest)
}

// deleteRemoves: of two keys, deleting one leaves only the other, and deleting
// it again, or a key never stored, is no error.
func deleteRemoves(t *testing.T, s SigningKeyStore) {
	gone := signingKey("gone", keyEpoch)
	kept := signingKey("kept", keyEpoch.Add(time.Hour))

	mustRotate(t, s, gone, keyEpoch)
	mustRotate(t, s, kept, keyEpoch.Add(time.Minute))

	for _, id := range []string{"gone", "gone", "never-stored"} {
		if err := s.DeleteSigningKey(t.Context(), id); err != nil {
			t.Fatalf("DeleteSigningKey(%s) = %v", id, err)
		}
	}

	holds(t, s, kept)
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// keyEpoch is the time the rules' keys are made around, at the microsecond
// precision Postgres keeps.
var keyEpoch = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// signingKey returns a key named id made at created. Its bytes start as DER
// does and hold a zero byte and the ID, so a round trip that mangles or mixes
// them up shows.
func signingKey(id string, created time.Time) state.SigningKey {
	return state.SigningKey{ID: id, Created: created, Private: append([]byte{0x30, 0x00, 0xff}, id...)}
}

// mustRotate rotates key in with the cutoff after, failing the test unless the
// store stores it.
func mustRotate(t *testing.T, s SigningKeyStore, key state.SigningKey, after time.Time) {
	t.Helper()

	ok, err := s.RotateSigningKey(t.Context(), key, after)
	if err != nil {
		t.Fatalf("RotateSigningKey(%s) = %v", key.ID, err)
	}

	if !ok {
		t.Fatalf("RotateSigningKey(%s) stored nothing, want it stored", key.ID)
	}
}

// holds fails the test unless the store lists exactly want, in that order,
// each with the bytes it was stored with.
func holds(t *testing.T, s SigningKeyStore, want ...state.SigningKey) {
	t.Helper()

	if diff := cmp.Diff(want, keysIn(t, s)); diff != "" {
		t.Errorf("SigningKeys() (-want +got):\n%s", diff)
	}
}

// keysIn lists the store's signing keys, newest first, failing the test if it
// cannot.
func keysIn(t *testing.T, s SigningKeyStore) []state.SigningKey {
	t.Helper()

	keys, err := s.SigningKeys(t.Context())
	if err != nil {
		t.Fatalf("SigningKeys() = %v", err)
	}

	return keys
}
