// -------------------------------------------------------------------------------
// Memory Deployment Tests
//
// Author: Alex Freidah
//
// The memory store follows the same deployment rules as Postgres.
// -------------------------------------------------------------------------------

package memory

import (
	"testing"

	"github.com/afreidah/vagabond/internal/state/statetest"
)

// The memory store keeps the deployment rules every store keeps.
func TestDeployments_Contract(t *testing.T) {
	statetest.DeploymentContract(t, func(*testing.T) statetest.DeploymentStore { return NewDeployments() })
}
