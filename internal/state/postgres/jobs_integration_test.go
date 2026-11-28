//go:build integration

// -------------------------------------------------------------------------------
// Registered Job Store Integration Tests
//
// Author: Alex Freidah
//
// The registered job rules, periodic launches included, run against Postgres
// and CockroachDB through pgtest.Each.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the registered job rules every store keeps.
func TestJobs_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.JobContract(t, func(t *testing.T) statetest.JobStore { return pgtest.Open(t, e) })
	})
}
