// -------------------------------------------------------------------------------
// Job - the top level of a Vagabond specification
//
// Author: Alex Freidah
//
// A job is a named collection of tasks plus the routing policy that applies to
// them, and the unit a client submits and admission reasons about. File holds
// more than one so the parser can report a second job in a file as a schema
// error rather than silently discarding it.
// -------------------------------------------------------------------------------

package job

import (
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// DefaultNamespace is where a job naming no namespace runs. It exists without
// being declared.
const DefaultNamespace = "default"

// -------------------------------------------------------------------------
// FILE
// -------------------------------------------------------------------------

// File is the decoded contents of one .vagabond.hcl file.
type File struct {
	Jobs []Job `hcl:"job,block"`
}

// -------------------------------------------------------------------------
// JOB
// -------------------------------------------------------------------------

// Job is a named collection of tasks and the routing policy applied to them.
//
// A job with no routing block is admissible everywhere, as is one whose
// routing names no providers.
//
// Namespace is nil when the job names none; the caller's -namespace or the
// default namespace applies. Periodic is nil for a job launched only by hand.
//
// ParameterizedBlock is left undecoded, since its keys are read before
// anything is evaluated; the parser sets Parameterized from them, nil for a
// job with no such block.
//
// The JSON tags give each field its HCL name. Meta and Tasks hold raw blocks,
// so a job's JSON form is jobs.Document, which supplies them evaluated.
type Job struct {
	Name               string    `hcl:"name,label" json:"name"`
	Namespace          *string   `hcl:"namespace,optional" json:"namespace,omitempty"`
	Type               *Type     `hcl:"type,optional" json:"type,omitempty"`
	Meta               *RawBlock `hcl:"meta,block" json:"-"`
	ParameterizedBlock *RawBlock `hcl:"parameterized,block" json:"-"`
	Periodic           *Periodic `hcl:"periodic,block" json:"periodic,omitempty"`
	Routing            *Routing  `hcl:"routing,block" json:"routing,omitempty"`
	Tasks              []Task    `hcl:"task,block" json:"-"`

	Parameterized *Parameterized `json:"parameterized,omitempty"`
}

// Metadata is the job's metadata as a record of its run keeps it: what every
// task sees, with each secret key's value replaced by Redacted. Nil for a job
// with no tasks.
func (j *Job) Metadata() map[string]string {
	if len(j.Tasks) == 0 {
		return nil
	}

	t := &j.Tasks[0]
	kept := maps.Clone(t.Meta)

	for _, key := range t.SecretMeta {
		if _, ok := kept[key]; ok {
			kept[key] = Redacted
		}
	}

	return kept
}

// MissingPayload reports whether the job requires a payload and its tasks
// were given none, which a run refuses before it starts.
func (j *Job) MissingPayload() bool {
	return j.Parameterized.RequiresPayload() && len(j.Tasks) > 0 && len(j.Tasks[0].Payload) == 0
}

// -------------------------------------------------------------------------
// JOB TYPE
// -------------------------------------------------------------------------

// Type is the scheduling model a job follows.
type Type string

// The job types Vagabond implements. TypeBatch runs each task to completion;
// TypeService deploys its one task to every admitted provider, where it
// answers requests through the proxy until the job stops.
const (
	TypeBatch   Type = "batch"
	TypeService Type = "service"
)

var typeNames = []Type{TypeBatch, TypeService}

// Kind is the job's type, batch when the job names none.
func (j *Job) Kind() Type {
	return ptr.DerefOr(j.Type, TypeBatch)
}

// IsService reports whether the job deploys a service rather than running its
// tasks to completion.
func (j *Job) IsService() bool {
	return j.Kind() == TypeService
}

// Types returns the valid job types in declaration order, as a copy.
func Types() []Type {
	return slices.Clone(typeNames)
}

// Valid reports whether t is a job type Vagabond implements.
func (t Type) Valid() bool {
	return slices.Contains(typeNames, t)
}

// String returns the job type as written in a job file.
func (t Type) String() string {
	return string(t)
}

// -------------------------------------------------------------------------
// PARAMETERIZED JOBS
// -------------------------------------------------------------------------

// The settings of a parameterized block's payload. An optional payload may be
// sent or not, a required one is refused missing when a run starts, and a
// forbidden one is refused whenever it is sent. A block setting none takes an
// optional payload.
const (
	PayloadOptional  = "optional"
	PayloadRequired  = "required"
	PayloadForbidden = "forbidden"
)

// MaxPayload bounds a payload in bytes. It travels inside a request and a
// workload's files, so it is sized for a config or a patch, not an artifact.
const MaxPayload = 256 << 10

// Parameterized declares what a caller supplies at submission, which turns one
// job definition into a template run against many inputs: metadata keys, and
// a payload its templates read, as Payload allows. A dispatch supplying a key
// it does not declare is refused.
type Parameterized struct {
	Payload *string   `hcl:"payload,optional" json:"payload,omitempty"`
	Meta    []MetaKey `hcl:"meta,block" json:"meta,omitempty"`
}

// TakesPayload reports whether a run may be sent a payload: any parameterized
// job's, unless its payload is forbidden.
func (p *Parameterized) TakesPayload() bool {
	return p != nil && ptr.DerefOr(p.Payload, PayloadOptional) != PayloadForbidden
}

// RequiresPayload reports whether a run must be sent a payload, false for a
// job that is not parameterized.
func (p *Parameterized) RequiresPayload() bool {
	return p != nil && ptr.Deref(p.Payload) == PayloadRequired
}

// MetaKey is one key a submission may supply. A key is required unless
// Optional, and a missing required key is a submission error caught before
// any provider is contacted. A Secret key's value reaches the tasks but no
// record or response. Range is the declaration, where a message about the key
// points.
type MetaKey struct {
	Name     string    `hcl:"name,label" json:"name"`
	Optional bool      `hcl:"optional,optional" json:"optional,omitempty"`
	Secret   bool      `hcl:"secret,optional" json:"secret,omitempty"`
	Range    hcl.Range `hcl:",def_range" json:"-"`
}

// Required returns the keys every submission must supply, in the order the
// file declares them.
func (p *Parameterized) Required() []MetaKey {
	var required []MetaKey

	for _, key := range p.Meta {
		if !key.Optional {
			required = append(required, key)
		}
	}

	return required
}

// Declares reports whether the block declares name, required or optional,
// which is what a dispatch may supply.
func (p *Parameterized) Declares(name string) bool {
	return slices.ContainsFunc(p.Meta, func(key MetaKey) bool { return key.Name == name })
}

// Secrets returns the names of the secret keys, which a record of a run keeps
// without their values.
func (p *Parameterized) Secrets() []string {
	var names []string

	for _, key := range p.Meta {
		if key.Secret {
			names = append(names, key.Name)
		}
	}

	return names
}
