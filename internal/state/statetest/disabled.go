// -------------------------------------------------------------------------------
// Disabled Contract
//
// Author: Alex Freidah
//
// The rules every store follows for providers and nodes turned off through the
// API. A second disable keeps the first record and a drain's deadline replaces
// an earlier one, a provider and a node of the same name stay apart, enabling
// deletes the record, and the list holds exactly what is still disabled.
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

// DisabledStore is the part of a store that records disabled providers and
// nodes.
type DisabledStore interface {
	Disable(ctx context.Context, ref state.Ref, d state.Disabled) error
	Enable(ctx context.Context, ref state.Ref) error
	Disabled(ctx context.Context) (map[state.Ref]state.Disabled, error)
}

// DisabledContract runs every disabled rule against a fresh store from
// newStore.
func DisabledContract(t *testing.T, newStore func(t *testing.T) DisabledStore) {
	check(t, disabledRules, newStore)
}

// disabledRules are the promises DisabledContract checks.
var disabledRules = []rule[DisabledStore]{
	{"a second disable keeps the first time and name", firstDisableKept},
	{"a provider and a node of the same name stay apart", kindsApart},
	{"a drain's deadline replaces an earlier one and a disable keeps it", drainDeadlines},
	{"enabling deletes only its own record", enableDeletes},
}

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// firstDisableKept: a provider disabled twice is listed once, with the time
// and name of the first disable and no deadline.
func firstDisableKept(t *testing.T, s DisabledStore) {
	first := state.Disabled{At: instant(), By: "alice"}

	disable(t, s, provider("box"), first)
	disable(t, s, provider("box"), state.Disabled{At: first.At.Add(time.Minute), By: "bob"})

	wantDisabled(t, s, map[state.Ref]state.Disabled{provider("box"): first})
}

// kindsApart: a provider and a node named alike are two records, each with
// its own time and name.
func kindsApart(t *testing.T, s DisabledStore) {
	p := state.Disabled{At: instant(), By: "alice"}
	n := state.Disabled{At: p.At.Add(time.Minute), By: "bob"}

	disable(t, s, provider("homelab"), p)
	disable(t, s, node("homelab"), n)

	wantDisabled(t, s, map[state.Ref]state.Disabled{provider("homelab"): p, node("homelab"): n})
}

// drainDeadlines: draining a disabled node sets its deadline and keeps the
// first time and name, a later drain replaces the deadline, and disabling it
// again keeps the deadline.
func drainDeadlines(t *testing.T, s DisabledStore) {
	first := state.Disabled{At: instant(), By: "alice"}
	later := first.At.Add(time.Hour)

	disable(t, s, node("box1"), first)
	disable(t, s, node("box1"), state.Disabled{At: first.At.Add(time.Minute), By: "bob", Deadline: first.At})
	disable(t, s, node("box1"), state.Disabled{At: first.At.Add(2 * time.Minute), By: "bob", Deadline: later})
	disable(t, s, node("box1"), state.Disabled{At: first.At.Add(3 * time.Minute), By: "carol"})

	wantDisabled(t, s, map[state.Ref]state.Disabled{node("box1"): {At: first.At, By: "alice", Deadline: later}})
}

// enableDeletes: of a provider and two nodes, enabling one node leaves the
// others listed, and enabling something never disabled is no error.
func enableDeletes(t *testing.T, s DisabledStore) {
	d := state.Disabled{At: instant()}

	disable(t, s, provider("a"), d)
	disable(t, s, node("a"), d)
	disable(t, s, node("b"), d)

	for _, ref := range []state.Ref{node("a"), node("never-disabled")} {
		if err := s.Enable(t.Context(), ref); err != nil {
			t.Fatalf("Enable(%v) = %v", ref, err)
		}
	}

	wantDisabled(t, s, map[state.Ref]state.Disabled{provider("a"): d, node("b"): d})
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// provider is the reference to the provider named name.
func provider(name string) state.Ref {
	return state.Ref{Kind: state.KindProvider, Name: name}
}

// node is the reference to the node named name.
func node(name string) state.Ref {
	return state.Ref{Kind: state.KindNode, Name: name}
}

// disable disables ref with d, failing the test if the store refuses.
func disable(t *testing.T, s DisabledStore, ref state.Ref, d state.Disabled) {
	t.Helper()

	if err := s.Disable(t.Context(), ref, d); err != nil {
		t.Fatalf("Disable(%v) = %v", ref, err)
	}
}

// wantDisabled fails the test unless the store lists exactly want as
// disabled, or when it cannot list at all.
func wantDisabled(t *testing.T, s DisabledStore, want map[state.Ref]state.Disabled) {
	t.Helper()

	got, err := s.Disabled(t.Context())
	if err != nil {
		t.Fatalf("Disabled() = %v", err)
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Disabled() (-want +got):\n%s", diff)
	}
}
