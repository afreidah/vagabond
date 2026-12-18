// -------------------------------------------------------------------------------
// Memory Event Log Tests
//
// Author: Alex Freidah
//
// The memory stores, built to share one log, follow the same event rules as
// Postgres.
// -------------------------------------------------------------------------------

package memory

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/statetest"
)

// eventStores is every store that writes events, sharing one log, as the
// event contract reads them.
type eventStores struct {
	*Jobs
	*Executions
	*Deployments
	*EventLog
}

// The memory stores keep the event rules every store keeps.
func TestEvents_Contract(t *testing.T) {
	statetest.EventContract(t, func(*testing.T) statetest.EventStore {
		s := NewStores()

		return eventStores{s.Jobs, s.Executions, s.Deployments, s.Events}
	})
}
