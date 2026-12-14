// -------------------------------------------------------------------------------
// Deployment Persistence
//
// Author: Alex Freidah
//
// Reads and writes the deployments table. Each call is a single statement:
// creating returns the row already there for the same job, version and
// provider, and a change applies only while the row is in the state the
// caller read, so servers working the same deployments need no lease.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// CreateDeployment stores r, deploying, and returns it. When the same version
// of the job already has a deployment on the provider, that one is returned
// and r is not stored.
func (s *Store) CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error) {
	row, err := s.queries.CreateDeployment(ctx, db.CreateDeploymentParams{
		ID: r.ID.String(), Namespace: r.Namespace, Job: r.Job, Version: r.Version,
		Provider: r.Provider, State: string(deployment.Deploying), CreatedAt: r.Created,
	})
	if err != nil {
		return nil, fmt.Errorf("create deployment of %s version %d on %s: %w", r.Job, r.Version, r.Provider, err)
	}

	return deploymentOf(&row)
}

// ChangeDeployment applies c to deployment id, or returns
// deployment.ErrStale when it is no longer in c.From.
func (s *Store) ChangeDeployment(ctx context.Context, id execution.ID, c *deployment.Change) error {
	changed, err := s.queries.ChangeDeployment(ctx, db.ChangeDeploymentParams{
		ID: id.String(), FromState: string(c.From), ToState: string(c.To),
		Endpoint: c.Endpoint, Detail: c.Detail, UpdatedAt: c.At,
	})
	if err != nil {
		return fmt.Errorf("change deployment %s: %w", id, err)
	}

	return affected(changed, deployment.ErrStale, fmt.Sprintf("deployment %s is no longer %s", id, c.From))
}

// Deployments returns every deployment, by namespace, job, version and
// provider.
func (s *Store) Deployments(ctx context.Context) ([]*deployment.Record, error) {
	rows, err := s.queries.ListDeployments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}

	return mapRows(rows, deploymentOf)
}

// DeleteDeployment deletes deployment id's record. One already deleted is no
// error.
func (s *Store) DeleteDeployment(ctx context.Context, id execution.ID) error {
	if err := s.queries.DeleteDeployment(ctx, id.String()); err != nil {
		return fmt.Errorf("delete deployment %s: %w", id, err)
	}

	return nil
}

// deploymentOf maps a deployments row, failing on an ID or state no server
// writes.
func deploymentOf(row *db.Deployment) (*deployment.Record, error) {
	id, err := execution.ParseID(row.ID)
	if err != nil {
		return nil, fmt.Errorf("deployment %q: %w", row.ID, err)
	}

	state, err := deployment.ParseState(row.State)
	if err != nil {
		return nil, fmt.Errorf("deployment %s: %w", row.ID, err)
	}

	return &deployment.Record{
		ID: id, Namespace: row.Namespace, Job: row.Job, Version: row.Version, Provider: row.Provider,
		State: state, Endpoint: row.Endpoint, Detail: row.Detail, Created: row.CreatedAt, Updated: row.UpdatedAt,
	}, nil
}
