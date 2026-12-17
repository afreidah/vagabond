// -------------------------------------------------------------------------------
// Memory Deployments
//
// Author: Alex Freidah
//
// Deployments of service jobs in a map, for a server started with -dev and
// for tests. The same rules as the Postgres store: one deployment per job
// version and provider, and a change only from the state the caller read.
// Lost with the process.
// -------------------------------------------------------------------------------

package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
)

// Deployments holds every deployment by ID, and hands out copies, so a caller
// changes nothing it did not write back. It writes an event to events as a
// deployment is created, changes state and is removed.
type Deployments struct {
	mu          sync.Mutex
	deployments map[execution.ID]*deployment.Record
	events      *EventLog
}

// NewDeployments returns a store holding no deployments.
func NewDeployments() *Deployments {
	return &Deployments{deployments: make(map[execution.ID]*deployment.Record)}
}

// CreateDeployment stores r, deploying, and returns it. When the same version
// of the job already has a deployment on the provider, that one is returned
// and r is not stored.
func (s *Deployments) CreateDeployment(_ context.Context, r *deployment.Record) (*deployment.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, stored := range s.deployments {
		if stored.Namespace == r.Namespace && stored.Job == r.Job && stored.Version == r.Version &&
			stored.Provider == r.Provider {
			return new(*stored), nil
		}
	}

	stored := &deployment.Record{
		ID: r.ID, Namespace: r.Namespace, Job: r.Job, Version: r.Version, Provider: r.Provider,
		State: deployment.Deploying, Created: r.Created, Updated: r.Created,
	}
	s.deployments[r.ID] = stored
	s.events.append(events.OfDeployment(stored, string(stored.State), ""))

	return new(*stored), nil
}

// ChangeDeployment applies c to deployment id, or returns
// deployment.ErrStale when it is no longer in c.From.
func (s *Deployments) ChangeDeployment(_ context.Context, id execution.ID, c *deployment.Change) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.deployments[id]
	if !ok || stored.State != c.From {
		return fmt.Errorf("%w: deployment %s is no longer %s", deployment.ErrStale, id, c.From)
	}

	stored.State, stored.Endpoint, stored.Detail, stored.Updated = c.To, c.Endpoint, c.Detail, c.At

	if c.To != c.From {
		s.events.append(events.OfDeployment(stored, string(c.To), c.Detail))
	}

	return nil
}

// Deployments returns every deployment, by namespace, job, version and
// provider.
func (s *Deployments) Deployments(_ context.Context) ([]*deployment.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]*deployment.Record, 0, len(s.deployments))
	for _, stored := range s.deployments {
		out = append(out, new(*stored))
	}

	slices.SortFunc(out, func(a, b *deployment.Record) int {
		return cmp.Or(
			strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Job, b.Job),
			cmp.Compare(a.Version, b.Version), strings.Compare(a.Provider, b.Provider),
		)
	})

	return out, nil
}

// DeleteDeployment deletes deployment id's record. One already deleted is no
// error.
func (s *Deployments) DeleteDeployment(_ context.Context, id execution.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if stored, ok := s.deployments[id]; ok {
		delete(s.deployments, id)
		s.events.append(events.OfDeployment(stored, events.Removed, ""))
	}

	return nil
}
