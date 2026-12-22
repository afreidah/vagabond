// -------------------------------------------------------------------------------
// Deployment Persistence
//
// Author: Alex Freidah
//
// Reads and writes the deployments table. Creating returns the row already
// there for the same job, version and provider, and a change applies only
// while the row is in the state the caller read, so servers working the same
// deployments need no lease. Each write that changes a deployment writes its
// event in the same transaction.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// CreateDeployment stores r, deploying, and returns it. When the same version
// of the job already has a deployment on the provider, that one is returned
// and r is not stored.
func (s *Store) CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error) {
	var created *deployment.Record

	err := s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		row, err := q.CreateDeployment(ctx, db.CreateDeploymentParams{
			ID: r.ID.String(), Namespace: r.Namespace, Job: r.Job, Version: r.Version,
			Provider: r.Provider, State: string(deployment.Deploying), CreatedAt: r.Created,
		})
		if err != nil {
			return nil, fmt.Errorf("create deployment of %s version %d on %s: %w", r.Job, r.Version, r.Provider, err)
		}

		if created, err = deploymentOf(&row); err != nil || created.ID != r.ID {
			return nil, err
		}

		return new(events.OfDeployment(created, string(created.State), "")), nil
	})

	return created, err
}

// ChangeDeployment applies c to deployment id, or returns
// deployment.ErrStale when it is no longer in c.From.
func (s *Store) ChangeDeployment(ctx context.Context, id execution.ID, c *deployment.Change) error {
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		rows, err := q.ChangeDeployment(ctx, db.ChangeDeploymentParams{
			ID: id.String(), FromState: string(c.From), ToState: string(c.To),
			Endpoint: c.Endpoint, Detail: c.Detail, UpdatedAt: c.At,
		})
		if err != nil {
			return nil, fmt.Errorf("change deployment %s: %w", id, err)
		}

		stale := fmt.Sprintf("deployment %s is no longer %s", id, c.From)
		if err := affected(int64(len(rows)), deployment.ErrStale, stale); err != nil {
			return nil, err
		}

		// A change that only moves the endpoint or detail along is no event
		if c.To == c.From {
			return nil, nil
		}

		return deploymentEvent(&rows[0], string(c.To), c.Detail)
	})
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
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		rows, err := q.DeleteDeployment(ctx, id.String())
		if err != nil {
			return nil, fmt.Errorf("delete deployment %s: %w", id, err)
		}

		if len(rows) == 0 {
			return nil, nil
		}

		return deploymentEvent(&rows[0], events.Removed, "")
	})
}

// deploymentEvent builds the event of the deployment in row reaching state,
// with detail saying why when it failed.
func deploymentEvent(row *db.Deployment, state, detail string) (*events.Event, error) {
	r, err := deploymentOf(row)
	if err != nil {
		return nil, err
	}

	return new(events.OfDeployment(r, state, detail)), nil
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
