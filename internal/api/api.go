// -------------------------------------------------------------------------------
// API Types
//
// Author: Alex Freidah
//
// Request and response bodies of every /v1 route. Field names are the JSON
// keys, untagged, and durations are nanoseconds.
// -------------------------------------------------------------------------------

package api

import "time"

// -------------------------------------------------------------------------
// JOBS
// -------------------------------------------------------------------------

// RegisterRequest is the body of POST /v1/jobs: a job file's source.
type RegisterRequest struct {
	Source string
}

// RegisterResponse reports the job's version after registering and whether
// it changed, for a periodic job when it next launches, and what the job
// plugins warned of.
type RegisterResponse struct {
	Namespace  string
	Name       string
	Version    int64
	Changed    bool
	NextLaunch *time.Time `json:",omitempty"`
	Warnings   []string   `json:",omitempty"`
}

// Job is a registered job's standing. Periodic and NextLaunch are set for a
// job that launches on a schedule and is not stopped, and Service for a
// service.
type Job struct {
	Namespace  string
	Name       string
	Version    int64
	Stopped    bool
	Updated    time.Time
	Periodic   *Periodic  `json:",omitempty"`
	NextLaunch *time.Time `json:",omitempty"`
	Service    bool       `json:",omitempty"`
}

// Periodic is the schedule a registered job launches by, with its time zone
// and overlap rule filled in when the job file left them out.
type Periodic struct {
	Crons           []string
	TimeZone        string
	ProhibitOverlap bool
}

// JobVersion is one registered version, with its source only where
// GET /v1/job/{name}/source answers with it.
type JobVersion struct {
	Version    int64
	Registered time.Time
	Source     string `json:",omitempty"`
}

// JobStatus is GET /v1/job/{name}: the job, its versions newest first, its
// most recent dispatches and executions, the dispatches as a listing has them,
// and a service's deployments.
type JobStatus struct {
	Job
	Versions    []JobVersion
	Dispatches  []Dispatch
	Executions  []Execution
	Deployments []Deployment `json:",omitempty"`
}

// Deployment is one version of a service on one provider: deploying, ready,
// failed or being removed, with why it failed, where the platform serves it,
// and on a pool, how many instances run.
type Deployment struct {
	ID        string
	Provider  string
	Version   int64
	State     string
	Endpoint  string `json:",omitempty"`
	Detail    string `json:",omitempty"`
	Instances int
	Updated   time.Time
}

// -------------------------------------------------------------------------
// DISPATCH
// -------------------------------------------------------------------------

// Input is what a run is started with: metadata values, and a payload its
// templates read, base64 in JSON and at most 256 KiB.
type Input struct {
	Meta    map[string]string
	Payload []byte `json:",omitempty"`
}

// DispatchRequest is the body of POST /v1/job/{name}/dispatch.
type DispatchRequest struct {
	Input
}

// RunRequest is the body of POST /v1/jobs/run: a job file run once, not
// registered.
type RunRequest struct {
	Source string
	Input
}

// DispatchResponse identifies a run that has started, with what the job
// plugins warned of. Its executions are read from GET /v1/dispatch/{id} as
// they are created.
type DispatchResponse struct {
	Namespace  string
	Job        string
	JobVersion int64
	DispatchID string
	Warnings   []string `json:",omitempty"`
}

// Dispatch is GET /v1/dispatch/{id}: one run, the metadata it was given, and
// every execution it created, oldest first. State is running, succeeded,
// failed, or unanswered, and Error says why an unanswered run got no answer.
// In GET /v1/dispatches an entry has no executions, and its metadata only
// when the listing asks for it.
type Dispatch struct {
	DispatchID string
	Namespace  string
	Job        string
	JobVersion int64
	Meta       map[string]string
	State      string
	Error      string
	Created    time.Time
	Ended      *time.Time
	Executions []Execution
}

// -------------------------------------------------------------------------
// PLANS
// -------------------------------------------------------------------------

// PlanRequest is the body of POST /v1/jobs/plan: a job file's Source, or a
// registered job's Name, never both.
type PlanRequest struct {
	Source string
	Name   string
	Meta   map[string]string
}

// Plan is where every task would run, and what the job plugins warned of.
// NextLaunch is set for a periodic job file: when it would first launch if it
// were registered now.
type Plan struct {
	Tasks      []TaskPlan
	NextLaunch *time.Time `json:",omitempty"`
	Warnings   []string   `json:",omitempty"`
}

// TaskPlan is one task's admission and ranking. Selected is empty when nothing
// can run it, and Retryable then says whether that may change on its own.
// Deploys is set for a service: every provider it would be deployed to.
type TaskPlan struct {
	Job           string
	Task          string
	Driver        string
	Candidates    []Candidate
	Rejections    []Rejection
	Selected      string
	EstimatedCost int64
	Retryable     bool
	Tiers         string   // the tier mode the candidates were ordered under
	Deploys       []string `json:",omitempty"`
}

// Candidate is an admitted provider, or one of its nodes, and why it ranked
// where it did. Score is the percentage a plan prints.
type Candidate struct {
	Provider string
	Node     string // empty for a provider not made of nodes
	Tier     int
	Score    int
	Scores   []Score
	Observed time.Time
}

// Score is one scorer's contribution, in [0,1].
type Score struct {
	Name  string
	Value float64
}

// Rejection is a provider that cannot run the task, the first rule it failed,
// and any others.
type Rejection struct {
	Provider string
	Reason   string
	Detail   string
	Also     []string
}

// -------------------------------------------------------------------------
// EXECUTIONS
// -------------------------------------------------------------------------

// Execution is one attempt of one task. The result fields are zero until the
// execution ends with one; its output is read from /logs. LogsStart is the
// first byte of output still stored, above zero once the front was dropped
// past the server's ceiling; LogsTruncated means the provider gave less than
// the task printed.
type Execution struct {
	ID         string
	Namespace  string
	Job        string
	JobVersion int64
	DispatchID string
	Task       string
	Provider   string
	Node       string // empty for a provider not made of nodes
	Attempt    int
	PreviousID string
	State      string
	ProviderID string
	Failure    string

	Created time.Time
	Started *time.Time
	Ended   *time.Time
	Updated time.Time

	HasResult     bool
	ExitCode      *int
	Duration      time.Duration
	Billed        *Billed
	Reason        string // why the platform ended the workload; empty when it did not say
	LogsStart     int64
	LogsTruncated bool
}

// LogsStartHeader is the header of a /logs response saying where in the output
// its body begins: the offset asked for, or past it when the output there was
// dropped past the server's ceiling.
const LogsStartHeader = "Vagabond-Logs-Start"

// TokenHeader is the request header carrying an API token's secret. The server
// also takes one as a bearer token in Authorization.
const TokenHeader = "X-Vagabond-Token"

// ExecutionFilter is what GET /v1/executions narrows a listing by: each of
// Job, State and Provider that is set, and at most Limit, the server's default
// when 0.
type ExecutionFilter struct {
	Job      string
	State    string
	Provider string
	Limit    int
}

// DispatchFilter is what GET /v1/dispatches narrows a listing by: each of Job
// and State that is set, and at most Limit, the server's default when 0. Meta
// asks for each entry's metadata.
type DispatchFilter struct {
	Job   string
	State string
	Limit int
	Meta  bool
}

// Billed is what the platform reported it charged.
type Billed struct {
	CPU      int
	Memory   int
	Duration time.Duration
}

// -------------------------------------------------------------------------
// NODES
// -------------------------------------------------------------------------

// NodeListStub is one connected node as GET /v1/nodes lists it. Server names
// the server the agent is connected to. CPU is millicores and Memory MiB,
// what the agent may use; UsedCPU and UsedMemory are what its running
// workloads take, and Executions how many there are, as the agent last
// reported. Executors names what it runs workloads with, and Unavailable
// those of them the agent cannot reach, with why, which take no new work.
// Disabled is set when an operator turned it off through the API.
type NodeListStub struct {
	Name         string
	Pool         string
	Server       string
	Address      string
	Labels       map[string]string
	Architecture string
	CPU          int64
	Memory       int64
	UsedCPU      int64
	UsedMemory   int64
	Executors    []string
	Unavailable  map[string]string `json:",omitempty"`
	Version      string
	Executions   int
	Connected    time.Time
	Disabled     *Disabled `json:",omitempty"`
}

// DefaultDrainDeadline is how long a drain leaves a node's workloads to
// finish when it names no deadline.
const DefaultDrainDeadline = time.Hour

// -------------------------------------------------------------------------
// PROVIDERS
// -------------------------------------------------------------------------

// ProviderList is the body of GET /v1/providers: every configured provider, and
// when the usage shown was last read. POST /v1/provider/{name}/disable and
// /enable answer with the one provider's ProviderListStub.
type ProviderList struct {
	Refreshed time.Time
	Providers []ProviderListStub
}

// ProviderListStub is one provider's standing. Enabled is false when either
// its configuration or an operator through the API turned it off, and
// Disabled is set for the second. Meta is its meta block, which constraints
// match as provider.meta.*. Pools is empty for a provider with no declared
// budgets.
type ProviderListStub struct {
	Name     string
	Tier     int
	Enabled  bool
	Disabled *Disabled `json:",omitempty"`
	Healthy  bool
	Meta     map[string]string `json:",omitempty"`
	Pools    []ProviderPool
}

// Disabled is when an operator turned a provider or a node off through the
// API, and who: the name of their token or, on a server without tokens, the
// common name on their client certificate, empty when they presented neither.
// Deadline is set on a drained node: workloads still running on it then are
// stopped.
type Disabled struct {
	At       time.Time
	By       string
	Deadline *time.Time `json:",omitempty"`
}

// ProviderPool is one budget, with Used and Limit in Unit, the unit its meter
// is written in. They are for display; the ledger's counters stay whole
// numbers.
type ProviderPool struct {
	Name        string
	Meter       string
	Unit        string
	Period      string
	Used        float64
	Limit       float64
	FreePercent int
}

// -------------------------------------------------------------------------
// HEALTH
// -------------------------------------------------------------------------

// Health is GET /v1/health. Store is "ok" or "unreachable", with StoreError
// saying why. UsageRefreshed is when plans' usage was last read, which ages
// while the store is unreachable. Running counts dispatches in this server.
type Health struct {
	Store          string
	StoreError     string `json:",omitempty"`
	UsageRefreshed time.Time
	Running        int
}

// -------------------------------------------------------------------------
// EVENTS
// -------------------------------------------------------------------------

// Event is one line of GET /v1/event/stream: a job, dispatch, execution or
// deployment reaching State. Key is the dispatch, execution or deployment ID,
// or the job's name. Task, Node and DispatchID are an execution's; Meta is a
// dispatch's, on its running event only. A line with Index 0 keeps an idle
// stream open and carries nothing.
type Event struct {
	Index      int64
	Time       time.Time
	Topic      string
	Namespace  string
	Job        string
	JobVersion int64
	Key        string
	Task       string            `json:",omitempty"`
	Provider   string            `json:",omitempty"`
	Node       string            `json:",omitempty"`
	DispatchID string            `json:",omitempty"`
	Meta       map[string]string `json:",omitempty"`
	State      string
	Detail     string `json:",omitempty"`
}

// EventFilter picks the events a stream sends: of Topics when any are named
// and of Job when it is set, after Index, or from the head when Index is
// below 0.
type EventFilter struct {
	Topics []string
	Job    string
	Index  int64
}

// -------------------------------------------------------------------------
// SYSTEM
// -------------------------------------------------------------------------

// Collected is POST /v1/system/gc: how many executions lost their output, how
// many done dispatches were deleted with how many executions, and how many
// events and caches were deleted.
type Collected struct {
	Logs       int
	Dispatches int
	Executions int
	Events     int
	Caches     int
}

// -------------------------------------------------------------------------
// ERRORS
// -------------------------------------------------------------------------

// Error is every non-2xx body. Diagnostics carry a job file's parse and
// validation problems, each against its line.
type Error struct {
	Error       string
	Diagnostics []Diagnostic `json:",omitempty"`
}

// Diagnostic is one problem with a job file.
type Diagnostic struct {
	Severity string
	Summary  string
	Detail   string
	Range    string `json:",omitempty"`
}
