// -------------------------------------------------------------------------------
// Memory Disabled Tests
//
// Author: Alex Freidah
//
// The memory store follows the same disabled rules as Postgres, and hands out
// copies, so a caller cannot change what it holds.
// -------------------------------------------------------------------------------

package memory

import (
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// The memory store keeps the disabled rules every store keeps.
func TestDisabled_Contract(t *testing.T) {
	statetest.DisabledContract(t, func(*testing.T) statetest.DisabledStore { return NewDisabled() })
}

// Deleting from the map Disabled returned leaves the provider disabled in the
// store.
func TestDisabled_ListIsACopy(t *testing.T) {
	s := NewDisabled()
	box := state.Ref{Kind: state.KindProvider, Name: "box"}

	if err := s.Disable(t.Context(), box, state.Disabled{At: time.Now()}); err != nil {
		t.Fatalf("Disable() = %v", err)
	}

	listed, _ := s.Disabled(t.Context())
	delete(listed, box)

	if again, _ := s.Disabled(t.Context()); len(again) != 1 {
		t.Errorf("Disabled() = %v after changing a copy, want box still disabled", again)
	}
}
