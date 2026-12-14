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
	"slices"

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
type Job struct {
	Name          string         `hcl:"name,label"`
	Namespace     *string        `hcl:"namespace,optional"`
	Type          *Type          `hcl:"type,optional"`
	Meta          *RawBlock      `hcl:"meta,block"`
	Parameterized *Parameterized `hcl:"parameterized,block"`
	Periodic      *Periodic      `hcl:"periodic,block"`
	Routing       *Routing       `hcl:"routing,block"`
	Tasks         []Task         `hcl:"task,block"`
}

// Metadata is what every task of the job sees as its metadata: the meta block
// overridden by what was supplied, which parsing gives each task. Nil for a
// job with no tasks.
func (j *Job) Metadata() map[string]string {
	if len(j.Tasks) == 0 {
		return nil
	}

	return j.Tasks[0].Meta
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

// Parameterized declares the metadata a caller supplies at submission, which
// turns one job definition into a template run against many inputs.
//
// A missing MetaRequired key is a submission error caught before any provider
// is contacted. A dispatch supplying a key in neither list is refused.
type Parameterized struct {
	MetaRequired []string `hcl:"meta_required,optional"`
	MetaOptional []string `hcl:"meta_optional,optional"`
}
