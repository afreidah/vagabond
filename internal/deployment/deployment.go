// -------------------------------------------------------------------------------
// Deployment Record
//
// Author: Alex Freidah
//
// One version of a service job on one provider: where it stands, where the
// platform serves it, and why it failed if it did. The unique key is the job,
// its version and the provider, so a second server's attempt to deploy the
// same version finds the first one's record instead of making another.
// -------------------------------------------------------------------------------

package deployment

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// STATES
// -------------------------------------------------------------------------

// State is where a deployment stands.
type State string

// The deployment states. Only ready takes traffic. A failed deployment is
// deployed again a while after it failed, not on every pass. A removing one is
// being undeployed, and its record is deleted once the platform no longer
// holds it.
const (
	Deploying State = "deploying"
	Ready     State = "ready"
	Failed    State = "failed"
	Removing  State = "removing"
)

var states = []State{Deploying, Ready, Failed, Removing}

// ErrUnknownState is the sentinel behind every unrecognized state name.
var ErrUnknownState = errors.New("unknown deployment state")

// ParseState converts in into a State, or reports that it is not one.
func ParseState(in string) (State, error) {
	s := State(in)
	if !slices.Contains(states, s) {
		return "", fmt.Errorf("%w: %q", ErrUnknownState, in)
	}

	return s, nil
}

// -------------------------------------------------------------------------
// RECORD
// -------------------------------------------------------------------------

// ErrNotFound reports a deployment that neither the store nor the platform
// holds.
var ErrNotFound = errors.New("deployment not found")

// ErrStale reports a change made against a state the record has since left,
// because another server changed it first.
var ErrStale = errors.New("deployment changed since it was read")

// Record is one version of a service job deployed to one provider. Endpoint
// is where the platform serves it, empty where the provider reaches its
// instances some other way; Detail says why it failed.
type Record struct {
	ID        execution.ID
	Namespace string
	Job       string
	Version   int64
	Provider  string
	State     State
	Endpoint  string
	Detail    string
	Created   time.Time
	Updated   time.Time
}

// Change moves a deployment from the state it was read in to another, with
// where it is served or why it failed.
type Change struct {
	From     State
	To       State
	Endpoint string
	Detail   string
	At       time.Time
}
