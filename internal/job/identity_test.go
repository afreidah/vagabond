// -------------------------------------------------------------------------------
// Workload Identity Tests
//
// Author: Alex Freidah
//
// Where a token is handed over, how long it lives, and what an identity block
// makes a task need: a render at submit, and a provider that places files.
// -------------------------------------------------------------------------------

package job

import (
	"testing"
	"time"
)

// An identity's token is handed over as VAGABOND_TOKEN_<name> and as
// secrets/vagabond_<name>.jwt.
func TestIdentity_HandedOver(t *testing.T) {
	t.Parallel()

	id := Identity{Name: "aws"}

	if id.EnvName() != "VAGABOND_TOKEN_aws" || id.Path() != "secrets/vagabond_aws.jwt" {
		t.Errorf("EnvName() = %q, Path() = %q", id.EnvName(), id.Path())
	}

	if _, ok := TaskPath(id.Path()); !ok {
		t.Errorf("Path() %q is not under the task directory", id.Path())
	}
}

// A token lives the default with no ttl, and a ttl above zero and within the
// longest a token lives is accepted.
func TestIdentity_Lifetime(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		ttl  *Duration
		want time.Duration
		ok   bool
	}{
		"unset":       {ttl: nil, want: DefaultIdentityTTL, ok: true},
		"an hour":     {ttl: new(Duration("1h")), want: time.Hour, ok: true},
		"the longest": {ttl: new(FromDuration(MaxIdentityTTL)), want: MaxIdentityTTL, ok: true},
		"too long":    {ttl: new(Duration("12h1s")), want: MaxIdentityTTL + time.Second},
		"zero":        {ttl: new(Duration("0s"))},
		"not a time":  {ttl: new(Duration("soon"))},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := (&Identity{TTL: tt.ttl}).Lifetime()
			if ok != tt.ok || (ok && got != tt.want) {
				t.Errorf("Lifetime() = %s, %v; want %s, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// A task renders when it has a template or hands an identity over; only an
// identity handed over as a file needs a provider that places files; and a
// task finds its identity by name.
func TestTask_Identities(t *testing.T) {
	t.Parallel()

	vaultOnly := &Task{Identities: []Identity{{Name: VaultIdentity}}}
	if vaultOnly.Renders() || vaultOnly.WritesFiles() {
		t.Error("an identity handed over nowhere renders or writes a file")
	}

	env := &Task{Identities: []Identity{{Name: "aws", Env: true}}}
	if !env.Renders() || env.WritesFiles() {
		t.Error("an identity handed over in the environment does not render, or writes a file")
	}

	file := &Task{Identities: []Identity{{Name: VaultIdentity}, {Name: "aws", File: true}}}
	if !file.Renders() || !file.WritesFiles() {
		t.Error("an identity handed over as a file does not render, or writes no file")
	}

	if id, ok := file.Identity("aws"); !ok || id != &file.Identities[1] {
		t.Errorf("Identity(aws) = %v, %v; want the second block", id, ok)
	}

	if _, ok := file.Identity("gcp"); ok {
		t.Error("Identity(gcp) found a block the task does not declare")
	}
}
