//go:build integration

// -------------------------------------------------------------------------------
// Disabled Store Integration Tests
//
// Author: Alex Freidah
//
// The disabled provider and node rules, run against Postgres and CockroachDB
// through pgtest.Each.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the disabled rules every store keeps.
func TestDisabled_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.DisabledContract(t, func(t *testing.T) statetest.DisabledStore { return pgtest.Open(t, e) })
	})
}
