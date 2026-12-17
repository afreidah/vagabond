//go:build integration

// -------------------------------------------------------------------------------
// Event Store Integration Tests
//
// Author: Alex Freidah
//
// The event rules, run against Postgres and CockroachDB through pgtest.Each,
// racing writers included.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the event rules every store keeps.
func TestEvents_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.EventContract(t, func(t *testing.T) statetest.EventStore { return pgtest.Open(t, e) })
	})
}
