// -------------------------------------------------------------------------------
// Memory Signing Key Tests
//
// Author: Alex Freidah
//
// The memory store follows the same signing key rules as Postgres, and keeps
// and hands out copies, so a caller cannot change what it holds.
// -------------------------------------------------------------------------------

package memory

import (
	"bytes"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// The memory store keeps the signing key rules every store keeps, each on a
// fresh store.
func TestSigningKeys_Contract(t *testing.T) {
	statetest.SigningKeyContract(t, func(*testing.T) statetest.SigningKeyStore { return NewSigningKeys() })
}

// Changing the bytes rotated in, or the bytes SigningKeys returned, leaves the
// stored key as it was.
func TestSigningKeys_BytesAreCopies(t *testing.T) {
	s := NewSigningKeys()
	private := []byte{1, 2, 3}
	now := time.Now()

	if _, err := s.RotateSigningKey(t.Context(), state.SigningKey{ID: "k", Created: now, Private: private}, now); err != nil {
		t.Fatalf("RotateSigningKey() = %v", err)
	}

	private[0] = 9

	listed, _ := s.SigningKeys(t.Context())
	listed[0].Private[1] = 9

	if again, _ := s.SigningKeys(t.Context()); !bytes.Equal(again[0].Private, []byte{1, 2, 3}) {
		t.Errorf("stored bytes = %v after changing copies, want [1 2 3]", again[0].Private)
	}
}
