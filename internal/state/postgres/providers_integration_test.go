//go:build integration

// -------------------------------------------------------------------------------
// Disabled Provider Store Integration Tests
//
// Author: Alex Freidah
//
// The disabled provider rules, run against Postgres and CockroachDB through
// pgtest.Each.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the disabled provider rules every store keeps.
func TestProviders_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.ProviderContract(t, func(t *testing.T) statetest.ProviderStore { return pgtest.Open(t, e) })
	})
}
