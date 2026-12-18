// -------------------------------------------------------------------------------
// Service - a task that answers requests instead of running to completion
//
// Author: Alex Freidah
//
// A service job's one task carries this block: the port its image listens on,
// how many requests one instance takes at once and how many instances one
// provider runs, who may call it, and what an instance answers before it takes
// traffic. Optional fields are pointers so an omitted one takes its default.
// -------------------------------------------------------------------------------

package job

import (
	"slices"

	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// The defaults for what a service block leaves out. One instance per provider
// keeps a traffic spike from spending more than one instance's allowance.
const (
	DefaultConcurrency  = 80
	DefaultMaxInstances = 1
)

// Access is who may call a service through the proxy.
type Access string

// The access modes. AccessToken asks for a Vagabond token with read on the
// service's namespace; AccessPublic asks nothing.
const (
	AccessToken  Access = "token"
	AccessPublic Access = "public"
)

var accessModes = []Access{AccessToken, AccessPublic}

// AccessModes returns the valid access modes, as a copy.
func AccessModes() []Access {
	return slices.Clone(accessModes)
}

// Valid reports whether a is an access mode Vagabond implements.
func (a Access) Valid() bool {
	return slices.Contains(accessModes, a)
}

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Service is how a service job's task answers requests. Hostnames are names
// the proxy answers for beyond the one it generates for every service.
type Service struct {
	Port         int      `hcl:"port" json:"port"`
	Concurrency  *int     `hcl:"concurrency,optional" json:"concurrency,omitempty"`
	MaxInstances *int     `hcl:"max_instances,optional" json:"max_instances,omitempty"`
	Access       *Access  `hcl:"access,optional" json:"access,omitempty"`
	Hostnames    []string `hcl:"hostnames,optional" json:"hostnames,omitempty"`
	Check        *Check   `hcl:"check,block" json:"check,omitempty"`
}

// Check is what an instance must answer before it takes traffic: a status
// below 400 on Path. A service with none is ready once its port accepts a
// connection.
type Check struct {
	Path string `hcl:"path" json:"path"`
}

// -------------------------------------------------------------------------
// DEFAULTS
// -------------------------------------------------------------------------

// PerInstance is how many requests one instance takes at once, the default
// when the block sets none.
func (s *Service) PerInstance() int {
	return ptr.DerefOr(s.Concurrency, DefaultConcurrency)
}

// InstanceLimit is the most instances one provider runs, the default when the
// block sets none.
func (s *Service) InstanceLimit() int {
	return ptr.DerefOr(s.MaxInstances, DefaultMaxInstances)
}

// Caller is who may call the service, a token holder when the block says
// nothing.
func (s *Service) Caller() Access {
	return ptr.DerefOr(s.Access, AccessToken)
}

// CheckPath is the path an instance answers before it takes traffic, empty
// when a connection to the port is enough.
func (s *Service) CheckPath() string {
	if s.Check == nil {
		return ""
	}

	return s.Check.Path
}
