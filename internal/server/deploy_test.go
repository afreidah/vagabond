// -------------------------------------------------------------------------------
// Deployer Tests
//
// Author: Alex Freidah
//
// Each step a deployment takes against a platform the test scripts: deployed
// when the platform holds nothing, failed when it refuses or takes too long,
// retried after a wait, kept serving while its replacement deploys, and
// removed or forgotten when it is no longer wanted.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/state/memory"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// webService is the service job the deployer tests deploy.
const webService = `
job "web" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    service {
      port = 8080
    }
  }
}
`

// platform is a service host a test scripts: what Deploy and Deployment
// answer, and every deploy and undeploy it was asked for.
type platform struct {
	held       map[execution.ID]plugin.Deployment
	deployed   int
	undeployed int
	deployErr  error
	pollErr    error
	removeErr  error
	answer     deployment.State
}

// Deploy holds id in the scripted state, or refuses with deployErr.
func (p *platform) Deploy(_ context.Context, id execution.ID, _ *job.Job) (plugin.Deployment, error) {
	p.deployed++
	if p.deployErr != nil {
		return plugin.Deployment{}, p.deployErr
	}

	d := plugin.Deployment{ID: id, State: p.answer, Endpoint: "https://web.example.com"}
	p.held[id] = d

	return d, nil
}

// Deployment reports id as held, not found when it is not, or pollErr.
func (p *platform) Deployment(_ context.Context, id execution.ID) (plugin.Deployment, error) {
	if p.pollErr != nil {
		return plugin.Deployment{}, p.pollErr
	}

	d, ok := p.held[id]
	if !ok {
		return plugin.Deployment{}, deployment.ErrNotFound
	}

	return d, nil
}

// Undeploy forgets id, or refuses with removeErr.
func (p *platform) Undeploy(_ context.Context, id execution.ID) error {
	p.undeployed++
	if p.removeErr != nil {
		return p.removeErr
	}

	delete(p.held, id)

	return nil
}

// Transport is never called by the deployer.
func (p *platform) Transport(plugin.Deployment, *job.Job, plugin.Render) http.RoundTripper {
	return nil
}

// deployer is a server over an empty deployment store, its clock at now, and
// a rollout holding the web service's spec at version 1.
func deployer(t *testing.T, now time.Time) (*Server, *memory.Deployments, *rollout) {
	t.Helper()

	reg, led := fixtures(t)
	store := memory.NewDeployments()

	stores := memoryStores()
	stores.Deployments = store

	s := New(reg, led, stores, nil)
	s.now = func() time.Time { return now }

	parsed, diags := jobs.ForRegister("web", []byte(webService))
	if diags.HasErrors() {
		t.Fatalf("loading the service: %s", diags.Error())
	}

	p := &rollout{
		have:   make(map[target]*deployment.Record),
		wanted: make(map[target]bool),
		specs:  map[target]*job.Job{{namespace: "default", job: "web", version: 1}: &parsed.Spec.Jobs[0]},
	}

	return s, store, p
}

// recorded stores a deployment of web at version on box in state, last
// changed at updated, and returns it as the store holds it.
func recorded(
	t *testing.T, store *memory.Deployments, version int64, state deployment.State, updated time.Time,
) *deployment.Record {
	t.Helper()

	r, err := store.CreateDeployment(t.Context(), &deployment.Record{
		ID: newDeploymentID(t), Namespace: "default", Job: "web", Version: version, Provider: "box", Created: updated,
	})
	if err != nil {
		t.Fatalf("CreateDeployment() = %v", err)
	}

	if state != deployment.Deploying {
		change := &deployment.Change{From: deployment.Deploying, To: state, At: updated}
		if err := store.ChangeDeployment(t.Context(), r.ID, change); err != nil {
			t.Fatalf("ChangeDeployment() = %v", err)
		}
	}

	return stored(t, store, r.ID)
}

// stored reads deployment id back, or nil when the store no longer holds it.
func stored(t *testing.T, store *memory.Deployments, id execution.ID) *deployment.Record {
	t.Helper()

	all, err := store.Deployments(t.Context())
	if err != nil {
		t.Fatalf("Deployments() = %v", err)
	}

	for _, r := range all {
		if r.ID == id {
			return r
		}
	}

	return nil
}

// newDeploymentID mints a deployment ID, failing the test if it cannot.
func newDeploymentID(t *testing.T) execution.ID {
	t.Helper()

	id, err := execution.NewID()
	if err != nil {
		t.Fatalf("NewID() = %v", err)
	}

	return id
}

// -------------------------------------------------------------------------
// ADVANCING
// -------------------------------------------------------------------------

// A deployment the platform holds nothing for is deployed, and is ready with
// the platform's endpoint when the platform answers ready.
func TestAdvance_DeploysWhatThePlatformLacks(t *testing.T) {
	now := time.Now().UTC()
	s, store, p := deployer(t, now)
	host := &platform{held: map[execution.ID]plugin.Deployment{}, answer: deployment.Ready}

	r := recorded(t, store, 1, deployment.Deploying, now)
	if err := s.advance(t.Context(), p, host, r); err != nil {
		t.Fatalf("advance() = %v", err)
	}

	got := stored(t, store, r.ID)
	if host.deployed != 1 || got.State != deployment.Ready || got.Endpoint != "https://web.example.com" {
		t.Errorf("after %d deploys, stored %s at %q; want 1 deploy, ready at the endpoint",
			host.deployed, got.State, got.Endpoint)
	}
}

// A deploy the platform refuses fails with the platform's error, a deployment
// still deploying past the timeout fails, and an error asking after one is
// returned while it stays deploying.
func TestAdvance_Failures(t *testing.T) {
	now := time.Now().UTC()

	cases := map[string]struct {
		host    *platform
		updated time.Time
		state   deployment.State
		detail  string
		err     bool
	}{
		"the platform refuses the deploy": {
			host:    &platform{held: map[execution.ID]plugin.Deployment{}, deployErr: errors.New("quota")},
			updated: now, state: deployment.Failed, detail: "quota",
		},
		"not ready within the timeout": {
			host:    &platform{held: map[execution.ID]plugin.Deployment{}, answer: deployment.Deploying},
			updated: now.Add(-deployTimeout - time.Second), state: deployment.Failed, detail: "not ready after",
		},
		"asking after it fails": {
			host:    &platform{pollErr: errors.New("timeout")},
			updated: now, state: deployment.Deploying, err: true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, store, p := deployer(t, now)
			r := recorded(t, store, 1, deployment.Deploying, tc.updated)

			err := s.advance(t.Context(), p, tc.host, r)
			if (err != nil) != tc.err {
				t.Fatalf("advance() = %v, want an error %t", err, tc.err)
			}

			got := stored(t, store, r.ID)
			if got.State != tc.state || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("stored %s %q, want %s %q", got.State, got.Detail, tc.state, tc.detail)
			}
		})
	}
}

// A failed deployment is left alone until it has waited out the retry, then
// deployed again even though the platform still reports the failure.
func TestAdvance_RetriesAFailureAfterTheWait(t *testing.T) {
	now := time.Now().UTC()
	s, store, p := deployer(t, now)

	r := recorded(t, store, 1, deployment.Failed, now.Add(-time.Minute))
	host := &platform{
		held:   map[execution.ID]plugin.Deployment{r.ID: {ID: r.ID, State: deployment.Failed}},
		answer: deployment.Ready,
	}

	if err := s.advance(t.Context(), p, host, r); err != nil || host.deployed != 0 {
		t.Fatalf("advance() a minute after failing = %v after %d deploys, want nothing done", err, host.deployed)
	}

	r.Updated = now.Add(-deployRetry - time.Second)

	if err := s.advance(t.Context(), p, host, r); err != nil {
		t.Fatalf("advance() past the retry = %v", err)
	}

	if got := stored(t, store, r.ID); host.deployed != 1 || got.State != deployment.Ready {
		t.Errorf("after %d deploys, stored %s; want 1 deploy, ready", host.deployed, got.State)
	}
}

// -------------------------------------------------------------------------
// STEPPING
// -------------------------------------------------------------------------

// An older version is being replaced while the current one is unrecorded or
// deploying on the same provider, and no longer once that one is ready. The
// current version on another provider does not count.
func TestReplacing_UntilTheNewIsReady(t *testing.T) {
	now := time.Now().UTC()
	_, store, p := deployer(t, now)

	old := recorded(t, store, 1, deployment.Ready, now)
	next := target{namespace: "default", job: "web", version: 2, provider: "box"}
	elsewhere := target{namespace: "default", job: "web", version: 2, provider: "fn"}

	p.wanted[elsewhere] = true
	p.have[elsewhere] = &deployment.Record{State: deployment.Ready}

	if p.replacing(old) {
		t.Error("replacing() with only another provider's version wanted = true, want false")
	}

	p.wanted[next] = true

	for _, state := range []deployment.State{"", deployment.Deploying, deployment.Failed} {
		if state != "" {
			p.have[next] = &deployment.Record{State: state}
		}

		if !p.replacing(old) {
			t.Errorf("replacing() with the new version %q = false, want true", state)
		}
	}

	p.have[next] = &deployment.Record{State: deployment.Ready}

	if p.replacing(old) {
		t.Error("replacing() once the new version is ready = true, want false")
	}
}

// Removal undeploys and deletes the record. When the platform refuses, the
// record stays removing, and the next step finishes it.
func TestRemove_RetriesUntilThePlatformLetsGo(t *testing.T) {
	now := time.Now().UTC()
	s, store, _ := deployer(t, now)
	host := &platform{held: map[execution.ID]plugin.Deployment{}, removeErr: errors.New("busy")}

	r := recorded(t, store, 1, deployment.Ready, now)
	if err := s.remove(t.Context(), host, r); err == nil {
		t.Fatal("remove() while the platform refuses = nil, want its error")
	}

	if got := stored(t, store, r.ID); got.State != deployment.Removing {
		t.Fatalf("stored %s after a refused undeploy, want removing", got.State)
	}

	host.removeErr = nil

	if err := s.remove(t.Context(), host, r); err != nil || stored(t, store, r.ID) != nil || host.undeployed != 2 {
		t.Errorf("remove() = %v after %d undeploys, want the record deleted after 2", err, host.undeployed)
	}
}

// A deployment on a provider the configuration no longer names is deleted,
// since nothing can be asked to undeploy it.
func TestStep_ForgetsAProviderNoLongerConfigured(t *testing.T) {
	now := time.Now().UTC()
	s, store, p := deployer(t, now)

	r := recorded(t, store, 1, deployment.Ready, now)
	r.Provider = "retired"

	if err := s.step(t.Context(), p, r); err != nil || stored(t, store, r.ID) != nil {
		t.Errorf("step() = %v, want the record deleted", err)
	}
}
