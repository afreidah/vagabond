//go:build integration

// -------------------------------------------------------------------------------
// Deployment Store Integration Tests
//
// Author: Alex Freidah
//
// The deployment rules, run against Postgres and CockroachDB through
// pgtest.Each.
// -------------------------------------------------------------------------------

package postgres_test

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/state/statetest"
)

// Both engines keep the deployment rules every store keeps.
func TestDeployments_Contract(t *testing.T) {
	pgtest.Each(t, func(t *testing.T, e *pgtest.Engine, _ *postgres.Store) {
		statetest.DeploymentContract(t, func(t *testing.T) statetest.DeploymentStore { return pgtest.Open(t, e) })
	})
}
