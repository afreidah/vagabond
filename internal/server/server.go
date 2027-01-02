// -------------------------------------------------------------------------------
// Vagabond Server
//
// Author: Alex Freidah
//
// The server's dependencies, construction, route table, and lifecycle. Routes
// live in their own files by resource; this file wires them together.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/cache"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/dispatch"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/render"
	"github.com/afreidah/vagabond/internal/serving"
	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/submission"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/vault"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// shutdownTimeout is how long requests under way get to finish once the
// server stops.
const shutdownTimeout = 10 * time.Second

// -------------------------------------------------------------------------
// INTERFACE
// -------------------------------------------------------------------------

// serverRegistry is the part of the provider registry the server reads:
// admission inputs, plugins by name, which namespaces exist, refreshing what
// providers can do, and which providers and nodes operators disabled through
// the API.
type serverRegistry interface {
	dispatch.Registry
	HasNamespace(namespace string) bool
	Refresh(ctx context.Context) error
	SetDisabled(disabled map[state.Ref]state.Disabled)
	NodeDisabled(name string) *state.Disabled
}

// serverLedger is the account dispatch charges, and when its usage snapshot
// was last read, which health reports.
type serverLedger interface {
	dispatch.Ledger
	Refreshed() time.Time
}

// serverExecutions is where runs and attempts are recorded, read back and
// listed, where dispatches a dead owner left are claimed and cancels are
// requested, where stored output is read, as dispatch reads it too, where what
// runs leave behind is collected, and whose reachability health reports. A
// schedule that prohibits overlap asks it whether a job still has a dispatch
// running.
type serverExecutions interface {
	dispatch.Executions
	GetDispatch(ctx context.Context, id execution.ID) (*execution.Dispatch, error)
	RunningDispatch(ctx context.Context, namespace, job string) (bool, error)
	ListDispatches(ctx context.Context, f execution.DispatchFilter) ([]*execution.Dispatch, error)
	ListExecutions(ctx context.Context, f execution.Filter) ([]*execution.Record, error)
	ClaimDispatches(
		ctx context.Context, owner string, now, until time.Time, skip []execution.ID,
	) ([]*execution.Dispatch, error)
	RequestCancel(ctx context.Context, id execution.ID, at time.Time) error
	Collect(ctx context.Context, now time.Time, keep execution.Retention) (execution.Collected, error)
	Ping(ctx context.Context) error
}

// serverJobs is where registered jobs live: storing versions and reading them
// back, listing the jobs that launch on a schedule and the services to deploy,
// and claiming each scheduled launch so only one server makes it.
type serverJobs interface {
	jobs.Reader
	Register(
		ctx context.Context, namespace, name string, source []byte, patches []jobs.Patch, spec *job.Job, now time.Time,
	) (int64, bool, error)
	Jobs(ctx context.Context, namespace string) ([]*jobs.Job, error)
	Versions(ctx context.Context, namespace, name string) ([]*jobs.Version, error)
	Stop(ctx context.Context, namespace, name string, now time.Time) error
	Purge(ctx context.Context, namespace, name string) error
	PeriodicJobs(ctx context.Context) ([]*jobs.Job, error)
	ServiceJobs(ctx context.Context) ([]*jobs.Job, error)
	ClaimLaunch(ctx context.Context, j *jobs.Job, now time.Time) (bool, error)
}

// serverDisabled is where providers and nodes turned off through the API are
// kept, so every server sharing the store refuses them and a restart keeps
// them off.
type serverDisabled interface {
	Disable(ctx context.Context, ref state.Ref, d state.Disabled) error
	Enable(ctx context.Context, ref state.Ref) error
	Disabled(ctx context.Context) (map[state.Ref]state.Disabled, error)
}

// serverDeployments is where deployments of service jobs are recorded, so
// every server sharing the store works the same ones.
type serverDeployments interface {
	CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error)
	ChangeDeployment(ctx context.Context, id execution.ID, c *deployment.Change) error
	Deployments(ctx context.Context) ([]*deployment.Record, error)
	DeleteDeployment(ctx context.Context, id execution.ID) error
}

// serverEvents is where the events the other stores write beside their
// changes are read back, in the order they were written. Its broker tells the
// server when a new one is written, and carries events to and from the other
// servers.
type serverEvents interface {
	Events(ctx context.Context, f events.Filter) (events.Page, error)
	Wake(ctx context.Context, pick func(*events.Event) bool) <-chan struct{}
	nodes.Events
}

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Stores is where a server keeps its state. One store may fill every field,
// as the Postgres one does.
type Stores struct {
	Executions  serverExecutions
	Jobs        serverJobs
	Disabled    serverDisabled
	Deployments serverDeployments
	Events      serverEvents
	SigningKeys identity.Store
}

// Server serves the API over one set of stores. running holds the cancel
// function of every dispatch this process is running, started or resumed, and
// nodeConns every client node connected to it, by name.
type Server struct {
	registry    serverRegistry
	ledger      serverLedger
	executions  serverExecutions
	jobs        serverJobs
	disabled    serverDisabled
	deployments serverDeployments
	events      serverEvents
	dispatcher  *dispatch.Dispatcher
	owner       string        // who this server's dispatches are leased to
	leaseTTL    time.Duration // how long a claimed lease runs unrenewed
	leaseRenew  time.Duration // how often held leases are renewed
	claimEvery  time.Duration // how often lapsed leases are claimed
	tel         *telemetry.Telemetry
	rootTel     *telemetry.Telemetry // unnamed, for the packages the server starts to name their own
	auditor     *telemetry.Telemetry // writes the audit log, under component=audit
	now         func() time.Time
	tiers       job.TierMode // the deployment's tier mode; empty is the default

	maxLogBytes   int64               // how much of an execution's output is kept
	retain        execution.Retention // how long output and records are kept once a run is over
	maxDispatches int                 // how many dispatches run at once before submissions are refused; 0 is no limit

	followPoll time.Duration
	heartbeat  time.Duration // how long an event stream is quiet before it sends an empty line
	stopping   chan struct{} // closed when shutdown begins, ending every followed output and event stream
	stopOnce   sync.Once

	mu      sync.Mutex
	running map[execution.ID]context.CancelFunc

	nodeConns *nodes.Conns

	tokens []token // the API tokens a request must carry one of; none leaves the API open

	vault    *vault.Client     // where tasks log in to read secrets, nil on a server without Vault
	issuer   string            // the issuer tokens name and discovery answers for, empty for none
	keys     *identity.Keyring // the keys tasks' identities are signed with
	renderer *render.Renderer  // fetches tasks' secrets and renders their templates and identities at submit and at each service instance's start

	plugins *submission.Plugins // the job plugins a submitted job passes through and plugin secrets are fetched from; nil for none
	caches  *cache.Bucket       // where tasks' caches are kept, nil on a server without a cache block
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// Option configures a Server.
type Option func(*Server)

// WithOwner names who this server's dispatches are leased to, in place of
// dispatch.ProcessOwner("server"). Two servers in one process need different
// owners to tell their leases apart.
func WithOwner(owner string) Option {
	return func(s *Server) { s.owner = owner }
}

// WithLeases replaces how long leases run, how often they are renewed, and how
// often lapsed ones are claimed. For tests that cannot wait a minute for a
// lease to lapse.
func WithLeases(ttl, renew, claim time.Duration) Option {
	return func(s *Server) { s.leaseTTL, s.leaseRenew, s.claimEvery = ttl, renew, claim }
}

// WithNodes shares conns, the agent nodes the server tracks, with whatever else
// reads them: containerd providers, built before the server.
func WithNodes(conns *nodes.Conns) Option {
	return func(s *Server) { s.nodeConns = conns }
}

// WithTierMode sets how provider tiers order candidates, in plans and
// dispatches, for a job that does not say.
func WithTierMode(mode job.TierMode) Option {
	return func(s *Server) { s.tiers = mode }
}

// WithMaxLogBytes sets how much of each execution's output is kept, the end
// of it, in place of execution.DefaultMaxLogBytes.
func WithMaxLogBytes(n int64) Option {
	return func(s *Server) { s.maxLogBytes = n }
}

// WithMaxDispatches refuses a submitted run while n dispatches already run in
// this process. Without it, or with zero, there is no limit.
func WithMaxDispatches(n int) Option {
	return func(s *Server) { s.maxDispatches = n }
}

// WithRetention sets how long output and the records of done dispatches are
// kept, in place of execution.DefaultRetention.
func WithRetention(keep execution.Retention) Option {
	return func(s *Server) { s.retain = keep }
}

// WithTokens makes every route but health, the signing keys and discovery
// require one of tokens. Without it, the API answers any client that can
// reach it.
func WithTokens(tokens ...Token) Option {
	return func(s *Server) {
		for _, t := range tokens {
			s.tokens = append(s.tokens, token{Token: t, digest: sha256.Sum256([]byte(t.Secret))})
		}
	}
}

// WithVault has tasks with a vault block log in to client. Without it, or with
// nil, templates render without reading Vault.
func WithVault(client *vault.Client) Option {
	return func(s *Server) { s.vault = client }
}

// WithCaches keeps tasks' caches in bucket, resolved at each submission to a
// provider that keeps caches and pruned with each collection. Without it, or
// with nil, every task runs without its cache.
func WithCaches(bucket *cache.Bucket) Option {
	return func(s *Server) { s.caches = bucket }
}

// WithIssuer has every token name issuer, and answers OpenID Connect discovery
// for it. Without it, tokens name no issuer and discovery is a 404.
func WithIssuer(issuer string) Option {
	return func(s *Server) { s.issuer = issuer }
}

// WithPlugins passes every job registered, dispatched, run or planned through
// plugins first. Without it, jobs pass through none.
func WithPlugins(plugins *submission.Plugins) Option {
	return func(s *Server) { s.plugins = plugins }
}

// New builds a server over its stores, with a dispatcher that records to the
// executions store and charges ledger. The server, its dispatcher and its agent
// connections each log, trace and count through tel under their own name, or
// keep nothing when it is nil. What the registry, ledger and nodes hold is
// read into tel's gauges whenever they are scraped.
func New(reg serverRegistry, ledger serverLedger, stores *Stores, tel *telemetry.Telemetry, opts ...Option) *Server {
	s := &Server{
		registry:    reg,
		ledger:      ledger,
		executions:  stores.Executions,
		jobs:        stores.Jobs,
		disabled:    stores.Disabled,
		deployments: stores.Deployments,
		events:      stores.Events,
		owner:       dispatch.ProcessOwner("server"),
		leaseTTL:    dispatch.LeaseTTL,
		leaseRenew:  dispatch.LeaseRenew,
		claimEvery:  claimInterval,
		tel:         tel.Named("server"),
		rootTel:     tel,
		auditor:     tel.Named("audit"),
		now:         time.Now,
		maxLogBytes: execution.DefaultMaxLogBytes,
		retain:      execution.DefaultRetention,
		followPoll:  defaultFollowPoll,
		heartbeat:   defaultHeartbeat,
		stopping:    make(chan struct{}),
		running:     make(map[execution.ID]context.CancelFunc),
	}

	for _, opt := range opts {
		opt(s)
	}

	if s.nodeConns == nil {
		s.nodeConns = nodes.New(tel)
	}

	// Keys are read and rotated on a timer once serving starts, and published at /.well-known/jwks.json
	s.keys = identity.New(stores.SigningKeys, s.issuer, s.now)
	s.renderer = render.New(s.vault, s.keys, s.plugins, tel)

	// The streams to other servers carry this server's events out and theirs in
	if stores.Events != nil {
		s.nodeConns.ShareEvents(stores.Events)
	}

	dispatchOpts := []dispatch.Option{
		dispatch.WithOwner(s.owner), dispatch.WithLease(s.leaseTTL, s.leaseRenew), dispatch.WithTierMode(s.tiers),
		dispatch.WithMaxLogBytes(s.maxLogBytes), dispatch.WithTelemetry(tel), dispatch.WithRenderer(s.renderer),
		dispatch.WithWaker(stores.Events),
	}

	// Passed only when set, since a nil bucket in the interface would not read as none
	if s.caches != nil {
		dispatchOpts = append(dispatchOpts, dispatch.WithCaches(s.caches))
	}

	s.dispatcher = dispatch.New(reg, ledger, stores.Executions, dispatchOpts...)

	s.watch()

	return s
}

// Handler returns the route table behind panic recovery, and request tracing,
// metrics and logging.
func (s *Server) Handler() http.Handler {
	return s.observeRequests(s.recoverRequests(s.routes()))
}

// routes is the route table, with the access each route needs. The job routes
// take ?namespace=, defaulting to the default namespace.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /v1/jobs", s.route(Write, s.registerJob))
	mux.HandleFunc("GET /v1/jobs", s.route(Read, s.listJobs))
	mux.HandleFunc("POST /v1/jobs/run", s.route(Write, s.runJob))
	mux.HandleFunc("POST /v1/jobs/plan", s.route(Read, s.planJob))
	mux.HandleFunc("GET /v1/job/{name}", s.route(Read, s.jobStatus))
	mux.HandleFunc("DELETE /v1/job/{name}", s.route(Write, s.stopJob))
	mux.HandleFunc("GET /v1/job/{name}/source", s.route(Read, s.jobSource))
	mux.HandleFunc("POST /v1/job/{name}/dispatch", s.route(Write, s.dispatchJob))
	mux.HandleFunc("GET /v1/dispatches", s.route(Read, s.listDispatches))
	mux.HandleFunc("GET /v1/dispatch/{id}", s.route(Read, s.dispatchStatus))
	mux.HandleFunc("DELETE /v1/dispatch/{id}", s.route(Write, s.cancelDispatch))
	mux.HandleFunc("GET /v1/executions", s.route(Read, s.listExecutions))
	mux.HandleFunc("GET /v1/execution/{id}", s.route(Read, s.executionStatus))
	mux.HandleFunc("GET /v1/execution/{id}/logs", s.authenticate(Read, s.executionLogs))
	mux.HandleFunc("DELETE /v1/execution/{id}", s.route(Write, s.cancelExecution))
	mux.HandleFunc("GET /v1/event/stream", s.authenticate(Read, s.eventStream))
	mux.HandleFunc("GET "+healthPath, s.health)
	mux.HandleFunc("GET "+livePath, live)
	mux.HandleFunc("GET "+jwksPath, s.wrap(s.jwks))
	mux.HandleFunc("GET "+discoveryPath, s.wrap(s.discovery))
	mux.HandleFunc("GET /v1/nodes", s.route(Authenticated, s.listNodes))
	mux.HandleFunc("GET /v1/providers", s.route(Authenticated, s.listProviders))
	mux.HandleFunc("POST /v1/provider/{name}/disable", s.route(Management, s.disableProvider))
	mux.HandleFunc("POST /v1/provider/{name}/enable", s.route(Management, s.enableProvider))
	mux.HandleFunc("POST /v1/node/{name}/disable", s.route(Management, s.disableNode))
	mux.HandleFunc("POST /v1/node/{name}/enable", s.route(Management, s.enableNode))
	mux.HandleFunc("POST /v1/node/{name}/drain", s.route(Management, s.drainNode))
	mux.HandleFunc("POST /v1/system/gc", s.route(Management, s.collectGarbage))

	return mux
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// Serve serves the API on listener until ctx is done. Before serving it reads
// which providers and nodes are disabled and the signing keys, claims
// dispatches a dead owner left, and reaps stale reservations, then upkeep runs
// on its timers until the server stops. A nil tlsConfig serves plain HTTP, and
// one with client CAs requires a verified client certificate on every route
// but health and the signing keys.
func (s *Server) Serve(ctx context.Context, listener net.Listener, tlsConfig *tls.Config) error {
	// Disabled providers, nodes and keys first, so the dispatches claimed next already avoid and sign with them.
	s.tick(ctx, disabledTask, s.refreshDisabled)

	s.tick(ctx, keysTask, s.keys.Refresh)

	s.tick(ctx, claimTask, s.claim)
	s.tick(ctx, reapTask, s.reap)

	upkeepCtx, stopUpkeep := context.WithCancel(ctx)
	upkeep := s.startUpkeep(upkeepCtx)

	defer upkeep.Wait()
	defer stopUpkeep()

	var routes http.Handler = s.routes()
	if tlsConfig != nil && tlsConfig.ClientCAs != nil {
		routes = s.requireCertificate(routes)
	}

	// A live output stream would otherwise hold shutdown open until it timed out
	return s.serve(ctx, listener, s.observeRequests(s.recoverRequests(routes)), tlsConfig, s.endStreams)
}

// serve runs handler on listener until ctx is done, then drains its requests,
// running onShutdown as draining begins. Running dispatches are left alone:
// their leases lapse when the process exits, and the next server resumes them.
func (s *Server) serve(
	ctx context.Context, listener net.Listener, handler http.Handler, tlsConfig *tls.Config, onShutdown func(),
) error {
	httpServer := serving.Server(handler, tlsConfig, s.tel.Logger)
	if onShutdown != nil {
		httpServer.RegisterOnShutdown(onShutdown)
	}

	s.tel.InfoContext(ctx, "serving", "listen_addr", listener.Addr().String(), "tls", tlsConfig != nil)

	if err := serving.HTTP(ctx, listener, httpServer, shutdownTimeout); err != nil {
		return err
	}

	s.tel.InfoContext(ctx, "stopped")

	return nil
}
