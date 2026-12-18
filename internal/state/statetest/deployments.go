// -------------------------------------------------------------------------------
// Deployment Contract
//
// Author: Alex Freidah
//
// The rules every store follows for deployments of service jobs: one per job
// version and provider however many servers create it, a change only from the
// state the caller read, and a deleted record gone from the list.
// -------------------------------------------------------------------------------

package statetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// CONTRACT
// -------------------------------------------------------------------------

// DeploymentStore is the part of a store that records deployments.
type DeploymentStore interface {
	CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error)
	ChangeDeployment(ctx context.Context, id execution.ID, c *deployment.Change) error
	Deployments(ctx context.Context) ([]*deployment.Record, error)
	DeleteDeployment(ctx context.Context, id execution.ID) error
}

// DeploymentContract runs every deployment rule against a fresh store from
// newStore.
func DeploymentContract(t *testing.T, newStore func(t *testing.T) DeploymentStore) {
	check(t, deploymentRules, newStore)
}

// deploymentRules are the promises DeploymentContract checks.
var deploymentRules = []rule[DeploymentStore]{
	{"a second create of the same version on a provider returns the first", firstCreateKept},
	{"a change applies only from the state it was read in", changeFromReadState},
	{"a deleted deployment is no longer listed, and deleting again is no error", deleteForgets},
}

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// firstCreateKept: two servers creating version 1 on homelab end with one
// record, the first one's, deploying; another provider or version is its own.
func firstCreateKept(t *testing.T, s DeploymentStore) {
	first := createDeployment(t, s, 1, "homelab")
	again := createDeployment(t, s, 1, "homelab")

	if again.ID != first.ID || first.State != deployment.Deploying {
		t.Errorf("second create = %s %s, want the first's %s, deploying", again.ID, again.State, first.ID)
	}

	createDeployment(t, s, 1, "cloud")
	createDeployment(t, s, 2, "homelab")

	if listed := deploymentsIn(t, s); len(listed) != 3 {
		t.Errorf("Deployments() = %d records, want 3", len(listed))
	}
}

// changeFromReadState: a change from deploying to ready applies and is read
// back whole, and a second change from deploying is stale.
func changeFromReadState(t *testing.T, s DeploymentStore) {
	created := createDeployment(t, s, 1, "homelab")
	ready := &deployment.Change{
		From: deployment.Deploying, To: deployment.Ready, Endpoint: "https://web.example.com", At: instant(),
	}

	if err := s.ChangeDeployment(t.Context(), created.ID, ready); err != nil {
		t.Fatalf("ChangeDeployment(ready) = %v", err)
	}

	failed := &deployment.Change{From: deployment.Deploying, To: deployment.Failed, Detail: "no", At: instant()}
	if err := s.ChangeDeployment(t.Context(), created.ID, failed); !errors.Is(err, deployment.ErrStale) {
		t.Errorf("ChangeDeployment(from deploying again) = %v, want ErrStale", err)
	}

	want := *created
	want.State, want.Endpoint, want.Updated = deployment.Ready, ready.Endpoint, ready.At

	if diff := cmp.Diff([]*deployment.Record{&want}, deploymentsIn(t, s)); diff != "" {
		t.Errorf("Deployments() (-want +got):\n%s", diff)
	}
}

// deleteForgets: deleting one of two deployments leaves the other listed, and
// deleting it again, or changing it, is handled.
func deleteForgets(t *testing.T, s DeploymentStore) {
	gone := createDeployment(t, s, 1, "homelab")
	kept := createDeployment(t, s, 1, "cloud")

	for range 2 {
		if err := s.DeleteDeployment(t.Context(), gone.ID); err != nil {
			t.Fatalf("DeleteDeployment() = %v", err)
		}
	}

	if listed := deploymentsIn(t, s); len(listed) != 1 || listed[0].ID != kept.ID {
		t.Errorf("Deployments() = %+v, want only the cloud deployment", listed)
	}

	change := &deployment.Change{From: deployment.Deploying, To: deployment.Ready, At: instant()}
	if err := s.ChangeDeployment(t.Context(), gone.ID, change); !errors.Is(err, deployment.ErrStale) {
		t.Errorf("ChangeDeployment(deleted) = %v, want ErrStale", err)
	}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// createDeployment creates version of job web in default on provider, failing
// the test if the store refuses.
func createDeployment(
	t *testing.T, s interface {
		CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error)
	}, version int64, provider string,
) *deployment.Record {
	t.Helper()

	created, err := s.CreateDeployment(t.Context(), &deployment.Record{
		ID: newID(t), Namespace: "default", Job: "web", Version: version, Provider: provider,
		Created: instant().Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateDeployment() = %v", err)
	}

	return created
}

// deploymentsIn lists the store's deployments, failing the test if it cannot.
func deploymentsIn(t *testing.T, s DeploymentStore) []*deployment.Record {
	t.Helper()

	out, err := s.Deployments(t.Context())
	if err != nil {
		t.Fatalf("Deployments() = %v", err)
	}

	return out
}
