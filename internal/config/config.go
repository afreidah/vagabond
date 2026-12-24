// -------------------------------------------------------------------------------
// Daemon Configuration
//
// Author: Alex Freidah
//
// The providers a deployment can dispatch to, and what an operator wants to say
// about each. Decoded with the same machinery job files use, so every problem
// in a file is reported in one run, and a syntax error with its line and column.
// -------------------------------------------------------------------------------

package config

import (
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/quota"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// File is the decoded contents of one configuration file, or of a directory's
// merged. sources holds each parsed file by name, for a diagnostic to quote.
type File struct {
	Server     *ServerBlock     `hcl:"server,block"`
	Store      *StoreBlock      `hcl:"store,block"`
	Scheduling *SchedulingBlock `hcl:"scheduling,block"`
	Providers  []Provider       `hcl:"provider,block"`
	Namespaces []Namespace      `hcl:"namespace,block"`
	Tokens     []Token          `hcl:"token,block"`
	JobPlugins []JobPluginBlock `hcl:"job_plugin,block"`
	sources    map[string]*hcl.File
}

// Files returns each parsed file by name, so a diagnostic can show the line it
// points at. Nil for a nil file.
func (f *File) Files() map[string]*hcl.File {
	if f == nil {
		return nil
	}

	return f.sources
}

// SchedulingBlock sets how the server orders the providers admission passed.
// Absent means the defaults.
type SchedulingBlock struct {
	Tiers *job.TierMode `hcl:"tiers,optional"` // a job's routing.tiers overrides it
}

// TierMode returns how provider tiers order candidates when a job does not
// say. A nil block is the default.
func (s *SchedulingBlock) TierMode() job.TierMode {
	if s == nil || s.Tiers == nil {
		return job.DefaultTierMode
	}

	return *s.Tiers
}

// Where the server listens for API clients and for agents when nothing says
// otherwise: localhost only, since without a CA to verify clients against the
// API accepts anyone who can reach it. The proxy listens everywhere, since
// it serves requests from anywhere, and a token service checks its callers.
const (
	DefaultBind      = "127.0.0.1:4747"
	DefaultAgentBind = "127.0.0.1:4748"
	DefaultProxyBind = "0.0.0.0:4750"
)

// DefaultMaxDispatches is how many dispatches one server runs at once when
// max_dispatches is unset. At about a MiB of heap each it fits a server
// limited to 192 MiB with room to spare.
const DefaultMaxDispatches = 128

// ServerBlock configures vagabond server. Absent means the defaults. TLS
// covers the API; AgentTLS covers the agent listener at AgentBind. MaxLogMiB
// is how much of an execution's output is kept, the end of it, LogRetention
// how long it is kept after the execution ends, ExecutionRetention how long a
// done dispatch and its executions are kept, and EventRetention how long an
// event is kept for a stream to resume from. Vault is where tasks that read
// secrets log in. Proxy serves services' requests; without it the server
// serves none. PeerBind is where other servers connect to this one, and Join
// lists the other servers to connect to, as host:port. PeerTLS covers both
// directions. Without PeerBind the server works alone. MaxDispatches is how
// many dispatches the server runs at once before it refuses new runs; zero
// is no limit.
type ServerBlock struct {
	Bind               *string       `hcl:"bind,optional"`
	AgentBind          *string       `hcl:"agent_bind,optional"`
	PeerBind           *string       `hcl:"peer_bind,optional"`
	Join               []string      `hcl:"join,optional"`
	MaxDispatches      *int          `hcl:"max_dispatches,optional"`
	MaxLogMiB          *int          `hcl:"max_log_mib,optional"`
	LogRetention       *job.Duration `hcl:"log_retention,optional"`
	ExecutionRetention *job.Duration `hcl:"execution_retention,optional"`
	EventRetention     *job.Duration `hcl:"event_retention,optional"`
	OIDCIssuer         *string       `hcl:"oidc_issuer,optional"`
	TLS                *TLSBlock     `hcl:"tls,block"`
	AgentTLS           *TLSBlock     `hcl:"agent_tls,block"`
	PeerTLS            *TLSBlock     `hcl:"peer_tls,block"`
	Vault              *VaultBlock   `hcl:"vault,block"`
	Proxy              *ProxyBlock   `hcl:"proxy,block"`
}

// ProxyBlock is where the server takes services' requests. Bind is where it
// listens, and Domain names every service <job>.<namespace>.<domain>, beside
// the hostnames it declares. TLS is the certificate it presents; without it
// the proxy serves plain HTTP, for a load balancer in front to end TLS.
type ProxyBlock struct {
	Bind   *string   `hcl:"bind,optional"`
	Domain string    `hcl:"domain,optional"`
	TLS    *TLSBlock `hcl:"tls,block"`
}

// Address returns where the proxy listens. An unset bind is the default.
func (p *ProxyBlock) Address() string {
	if p.Bind == nil {
		return DefaultProxyBind
	}

	return *p.Bind
}

// TLSBlock is the certificate and key the server presents, and the CA the
// other side's certificate must chain to: a listener's clients, or a job
// plugin it calls. The API verifies clients only when CA is set; the agent
// listener always does, so agent_tls needs one.
type TLSBlock struct {
	Cert string `hcl:"cert"`
	Key  string `hcl:"key"`
	CA   string `hcl:"ca,optional"`
}

// Address returns where the server listens. A nil block is the default.
func (s *ServerBlock) Address() string {
	if s == nil || s.Bind == nil {
		return DefaultBind
	}

	return *s.Bind
}

// AgentAddress returns where the server listens for agents. A nil block is the
// default.
func (s *ServerBlock) AgentAddress() string {
	if s == nil || s.AgentBind == nil {
		return DefaultAgentBind
	}

	return *s.AgentBind
}

// DispatchLimit returns how many dispatches the server runs at once, zero for
// no limit. A nil block or an unset one is DefaultMaxDispatches.
func (s *ServerBlock) DispatchLimit() int {
	if s == nil {
		return DefaultMaxDispatches
	}

	return ptr.DerefOr(s.MaxDispatches, DefaultMaxDispatches)
}

// MaxLogBytes returns how much of an execution's output is kept. A nil block or
// an unset one is the default.
func (s *ServerBlock) MaxLogBytes() int64 {
	if s == nil || s.MaxLogMiB == nil {
		return execution.DefaultMaxLogBytes
	}

	return int64(*s.MaxLogMiB) << 20
}

// Retention returns how long output, the records of done dispatches and
// events are kept. A nil block or an unset setting is the default; validation
// has proved a set one parses.
func (s *ServerBlock) Retention() execution.Retention {
	if s == nil {
		return execution.DefaultRetention
	}

	return execution.Retention{
		Logs:       s.LogRetention.StdOr(execution.DefaultRetention.Logs),
		Executions: s.ExecutionRetention.StdOr(execution.DefaultRetention.Executions),
		Events:     s.EventRetention.StdOr(execution.DefaultRetention.Events),
	}
}

// Namespace is an owner of jobs and, optionally, of its own share of each
// provider's allowance. The default namespace exists without being declared.
//
// A namespace's pools sit inside the provider's, never beside them: an
// execution charges both and needs room in both, so the shares cannot add up
// past what the provider offers.
type Namespace struct {
	Name   string           `hcl:"name,label"`
	Quotas []NamespaceQuota `hcl:"quota,block"`
}

// NamespaceQuota is a namespace's share of one provider, labelled with the
// provider's name.
type NamespaceQuota struct {
	Provider string      `hcl:"provider,label"`
	Pools    []PoolBlock `hcl:"pool,block"`
}

// StoreBlock is where the usage ledger persists. Absent means the ledger lives
// in memory and starts empty every run.
//
// DSN is anything pgx accepts. A password can stay out of it: pgx reads
// PGPASSWORD and ~/.pgpass as libpq does.
type StoreBlock struct {
	DSN string `hcl:"dsn"`
}

// Provider is one backend a deployment can dispatch to.
//
// Name is the routing identifier a job refers to and Type is the plugin that
// implements it, so one plugin can be registered twice against two accounts.
// Enabled is a pointer so an omitted value means enabled, not false. Config is
// undecoded because its shape belongs to the plugin, which decodes and reports
// on its own block. Vault lets the provider take tasks that read secrets from
// Vault; which platforms keep a task's environment is the operator's call.
// Meta is the operator's own key/value pairs, reaching admission as provider.meta.*
// attributes Vagabond never interprets.
type Provider struct {
	Name    string `hcl:"name,label"`
	Type    string `hcl:"type"`
	Enabled *bool  `hcl:"enabled,optional"`
	Tier    *int   `hcl:"tier,optional"` // lower is tried first; 0 when unset
	Vault   bool   `hcl:"vault,optional"`

	Config      *job.RawBlock     `hcl:"config,block"`
	Credentials *CredentialsBlock `hcl:"credentials,block"`
	Meta        *job.RawBlock     `hcl:"meta,block"`
	Pools       []PoolBlock       `hcl:"pool,block"`
}

// PoolBlock is one usage budget an operator declares for a provider, in the
// unit that provider itself meters.
//
// Nothing ships a default, since the limit encodes how much an operator is
// willing to use. A provider with no pools enforces nothing. Block is where
// it was written, for a diagnostic to point at.
type PoolBlock struct {
	Name   string    `hcl:"name,label"`
	Meter  string    `hcl:"meter"`
	Limit  int64     `hcl:"limit"`
	Period string    `hcl:"period"`
	Block  hcl.Range `hcl:",def_range"`
}

// -------------------------------------------------------------------------
// LOADING
// -------------------------------------------------------------------------

// LoadPath reads configuration from a file, or from every .hcl file in a
// directory merged in name order, so each provider can live in its own file.
func LoadPath(path string) (*File, hcl.Diagnostics) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Cannot read configuration",
			Detail:   fmt.Sprintf("Reading %s: %s.", path, err),
		}}
	}

	if !info.IsDir() {
		return LoadFile(path)
	}

	return loadDir(path)
}

// loadDir merges every .hcl file in a directory.
func loadDir(dir string) (*File, hcl.Diagnostics) {
	// Sorted so a conflict between files is reported the same way every run
	names, err := filepath.Glob(filepath.Join(dir, "*"+Extension))
	if err != nil {
		return nil, hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Cannot read configuration directory",
			Detail:   fmt.Sprintf("Listing %s: %s.", dir, err),
		}}
	}

	slices.Sort(names)

	if len(names) == 0 {
		return nil, hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Empty configuration directory",
			Detail: fmt.Sprintf("%s holds no %s files, so no provider is "+
				"configured.", dir, Extension),
		}}
	}

	var diags hcl.Diagnostics

	merged := File{sources: make(map[string]*hcl.File, len(names))}

	for _, name := range names {
		// Unvalidated, so a cross-file duplicate is reported once below
		file, fileDiags := decode(name)
		diags = append(diags, fileDiags...)

		if file == nil {
			continue
		}

		maps.Copy(merged.sources, file.sources)
		merged.Providers = append(merged.Providers, file.Providers...)
		merged.Namespaces = append(merged.Namespaces, file.Namespaces...)
		merged.Tokens = append(merged.Tokens, file.Tokens...)
		merged.JobPlugins = append(merged.JobPlugins, file.JobPlugins...)

		// A second singleton block is refused rather than chosen by file order
		switch {
		case file.Store != nil && merged.Store != nil:
			diags = append(diags, duplicate(name, "store", "A deployment has one ledger."))
		case file.Store != nil:
			merged.Store = file.Store
		}

		switch {
		case file.Server != nil && merged.Server != nil:
			diags = append(diags, duplicate(name, "server", "A deployment has one server."))
		case file.Server != nil:
			merged.Server = file.Server
		}

		switch {
		case file.Scheduling != nil && merged.Scheduling != nil:
			diags = append(diags, duplicate(name, "scheduling", "A deployment orders providers one way."))
		case file.Scheduling != nil:
			merged.Scheduling = file.Scheduling
		}
	}

	return &merged, append(diags, merged.validate()...)
}

// duplicate reports a block that may appear once, declared again in file.
func duplicate(file, block, why string) *hcl.Diagnostic {
	return hclx.Error(fmt.Sprintf("Duplicate %s", block), fmt.Sprintf("%s declares a %s block, "+
		"but one is already declared in an earlier file. %s", file, block, why))
}

// LoadFile reads, decodes and validates the named configuration file,
// returning what decoded alongside its diagnostics.
func LoadFile(path string) (*File, hcl.Diagnostics) {
	file, diags := decode(path)
	if file == nil {
		return nil, diags
	}

	return file, append(diags, file.validate()...)
}

// Load decodes configuration from source, returning what decoded alongside its
// diagnostics so one bad provider does not hide the rest.
func Load(filename string, src []byte) (*File, hcl.Diagnostics) {
	file, diags := decodeSource(filename, src)
	if file == nil {
		return nil, diags
	}

	return file, append(diags, file.validate()...)
}

// decode reads and decodes one file without validating it, so a directory can
// validate the merged result instead.
func decode(path string) (*File, hcl.Diagnostics) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, hcl.Diagnostics{hclx.Error("Cannot read configuration", fmt.Sprintf("Reading %s: %s.", path, err))}
	}

	return decodeSource(path, src)
}

// decodeSource parses and decodes, leaving validation to the caller.
func decodeSource(filename string, src []byte) (*File, hcl.Diagnostics) {
	f, diags := hclsyntax.ParseConfig(src, filename, hcl.InitialPos)
	if f == nil {
		return nil, diags
	}

	file := File{sources: map[string]*hcl.File{filename: f}}

	return &file, append(diags, gohcl.DecodeBody(f.Body, nil, &file)...)
}

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// validate reports configuration that decoded but means nothing.
func (f *File) validate() hcl.Diagnostics {
	var diags hcl.Diagnostics

	if f.Store != nil && f.Store.DSN == "" {
		diags = append(diags, hclx.Error("Empty store DSN", "The store block names no database. "+
			"Set dsn to a Postgres or CockroachDB connection string, or run the server with -dev "+
			"to keep everything in memory."))
	}

	diags = append(diags, f.Server.validate()...)

	if mode := f.Scheduling.TierMode(); !mode.Valid() {
		diags = append(diags, hclx.Error("Unknown tier mode", fmt.Sprintf("The scheduling block "+
			"sets tiers to %q. Valid modes are %s.", mode, hclx.Join(job.TierModes()))))
	}

	diags = append(diags, duplicates(f.Providers, func(p *Provider) string { return p.Name }, "Duplicate provider",
		"Two providers are named %q. The name is what a job's provider list refers to, so it must identify one.")...)

	providers := make(map[string]bool, len(f.Providers))

	for i := range f.Providers {
		p := &f.Providers[i]
		providers[p.Name] = true

		diags = append(diags, p.validate()...)

		if p.Vault && f.Server.VaultConfig() == nil {
			diags = append(diags, hclx.Error("Provider takes Vault secrets with no vault block", fmt.Sprintf(
				"Provider %q sets vault = true, but the server block has no vault block, so nothing "+
					"can log in to Vault for its tasks.", p.Name)))
		}
	}

	diags = append(diags, f.validateNamespaces(providers)...)
	diags = append(diags, f.validateJobPlugins()...)

	return append(diags, f.validateTokens()...)
}

// validate reports server settings that cannot be applied: an agent listener
// that could not verify agents, a proxy told to verify callers it never asks
// for a certificate, a negative dispatch limit, a ceiling that keeps no
// output, retentions that do not parse or keep nothing, and a vault block it
// cannot log in with.
func (s *ServerBlock) validate() hcl.Diagnostics {
	var diags hcl.Diagnostics

	if s == nil {
		return nil
	}

	if s.AgentTLS != nil && s.AgentTLS.CA == "" {
		diags = append(diags, hclx.Error("Missing agent CA", "The agent_tls block names no ca. "+
			"An agent registers under its certificate's common name, so every agent certificate "+
			"must be verified against a CA."))
	}

	diags = append(diags, s.validatePeers()...)

	if s.Proxy != nil && s.Proxy.TLS != nil && s.Proxy.TLS.CA != "" {
		diags = append(diags, hclx.Error("Unused proxy CA", "The proxy's tls block names a ca, but the "+
			"proxy asks callers for no certificate: a token service checks a token instead. Remove the ca."))
	}

	if s.MaxDispatches != nil && *s.MaxDispatches < 0 {
		diags = append(diags, hclx.Error("Invalid max_dispatches", fmt.Sprintf("The server block sets "+
			"max_dispatches to %d. It is how many dispatches the server runs at once, or 0 for no "+
			"limit, so it cannot be negative.", *s.MaxDispatches)))
	}

	if s.MaxLogMiB != nil && *s.MaxLogMiB < 1 {
		diags = append(diags, hclx.Error("Invalid max_log_mib", fmt.Sprintf("The server block sets "+
			"max_log_mib to %d. It is how many MiB of each execution's output are kept, so it "+
			"must be at least 1.", *s.MaxLogMiB)))
	}

	const owner = "The server block"

	diags = append(diags, positiveDuration(owner, "log_retention", s.LogRetention,
		"how long output is kept after its execution ends")...)
	diags = append(diags, positiveDuration(owner, "execution_retention", s.ExecutionRetention,
		"how long a done dispatch and its executions are kept")...)
	diags = append(diags, positiveDuration(owner, "event_retention", s.EventRetention,
		"how long an event is kept for a stream to resume from")...)
	diags = append(diags, s.validateIssuer()...)

	return append(diags, s.Vault.validate()...)
}

// validatePeers reports peer settings that can't work. A server that joins
// others must listen for them too, since each server dials every other one.
// Each join entry must be host:port, and peer_tls must name a CA to check the
// other servers' certificates against.
func (s *ServerBlock) validatePeers() hcl.Diagnostics {
	var diags hcl.Diagnostics

	if len(s.Join) > 0 && s.PeerBind == nil {
		diags = append(diags, hclx.Error("Missing peer_bind", "The server block sets join but not "+
			"peer_bind. The servers it joins connect back to it there, so set peer_bind too."))
	}

	for _, entry := range s.Join {
		if _, _, err := net.SplitHostPort(entry); err != nil {
			diags = append(diags, hclx.Error("Invalid join address", fmt.Sprintf("The server block's join "+
				"lists %q. Each entry is a peer_bind address as host:port, such as \"10.0.0.2:4752\".", entry)))
		}
	}

	if s.PeerTLS != nil && s.PeerTLS.CA == "" {
		diags = append(diags, hclx.Error("Missing peer CA", "The peer_tls block names no ca. Servers "+
			"check each other's certificates against it, in both directions."))
	}

	return diags
}

// positiveDuration reports the setting key of owner when it is set to d and d
// does not parse or is not above zero, saying it is what means.
func positiveDuration(owner, key string, d *job.Duration, means string) hcl.Diagnostics {
	if d == nil {
		return nil
	}

	if v, err := d.Std(); err == nil && v > 0 {
		return nil
	}

	return hcl.Diagnostics{hclx.Error("Invalid "+key, fmt.Sprintf("%s sets %s to %q. "+
		"It is %s, a duration above zero such as \"30s\" or \"168h\".", owner, key, *d, means))}
}

// duplicates reports each of blocks named as an earlier one is, as summary
// with detail formatted around the name, for blocks whose name must be unique.
func duplicates[T any](blocks []T, name func(*T) string, summary, detail string) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(blocks))

	for i := range blocks {
		n := name(&blocks[i])
		if seen[n] {
			diags = append(diags, hclx.Error(summary, fmt.Sprintf(detail, n)))
		}

		seen[n] = true
	}

	return diags
}

// validateNamespaces reports namespaces declared twice, and shares of
// providers that do not exist or are declared twice.
func (f *File) validateNamespaces(providers map[string]bool) hcl.Diagnostics {
	diags := duplicates(f.Namespaces, func(ns *Namespace) string { return ns.Name },
		"Duplicate namespace", "Two namespaces are named %q.")

	for i := range f.Namespaces {
		ns := &f.Namespaces[i]
		shares := make(map[string]bool, len(ns.Quotas))

		for j := range ns.Quotas {
			q := &ns.Quotas[j]
			owner := fmt.Sprintf("Namespace %q quota for provider %q", ns.Name, q.Provider)

			switch {
			case !providers[q.Provider]:
				diags = append(diags, hclx.Error("Unknown provider in namespace quota",
					owner+" names a provider that is not configured."))
			case shares[q.Provider]:
				diags = append(diags, hclx.Error("Duplicate namespace quota", fmt.Sprintf(
					"Namespace %q declares two quotas for provider %q.", ns.Name, q.Provider)))
			}

			shares[q.Provider] = true

			diags = append(diags, validatePools(owner, q.Pools)...)
		}
	}

	return diags
}

// validate reports one provider that means nothing.
func (p *Provider) validate() hcl.Diagnostics {
	var diags hcl.Diagnostics

	if p.Type == "" {
		diags = append(diags, hclx.Error("Missing provider type", fmt.Sprintf("Provider %q does "+
			"not say what kind it is, so nothing can be constructed for it.", p.Name)))
	}

	if p.TierOf() < 0 {
		diags = append(diags, hclx.Error("Invalid provider tier", fmt.Sprintf("Provider %q has "+
			"tier %d. Tiers start at 0, the most preferred.", p.Name, p.TierOf())))
	}

	diags = append(diags, p.Credentials.validate(fmt.Sprintf("Provider %q", p.Name))...)
	diags = append(diags, validatePools(fmt.Sprintf("Provider %q", p.Name), p.Pools)...)

	return diags
}

// validatePools reports budgets that cannot be enforced, each at its own
// block, owner naming whose they are. The rules are quota's own.
func validatePools(owner string, pools []PoolBlock) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i, err := range quota.Check(poolSpecs(pools)) {
		if err != nil {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid quota pool",
				Detail:   fmt.Sprintf("%s %s.", owner, err),
				Subject:  pools[i].Block.Ptr(),
			})
		}
	}

	return diags
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// IsEnabled reports whether the provider should be considered. It defaults to
// true, so turning a declared provider off is the deliberate act.
func (p *Provider) IsEnabled() bool {
	return ptr.DerefOr(p.Enabled, true)
}

// TierOf returns the provider's tier, 0 when unset, the most preferred.
func (p *Provider) TierOf() int {
	return ptr.Deref(p.Tier)
}

// ConfigBody returns the provider's own configuration block, undecoded, or nil
// when none was declared; a plugin that needs one reports that itself.
func (p *Provider) ConfigBody() hcl.Body {
	if p.Config == nil {
		return nil
	}

	return p.Config.Body
}

// PoolSpecs returns the declared budgets in the form quota compiles. It maps
// fields only; validate checks the meters and periods.
func (p *Provider) PoolSpecs() []quota.PoolSpec {
	return poolSpecs(p.Pools)
}

// PoolSpecs returns a namespace's share of one provider in the form quota
// compiles.
func (q *NamespaceQuota) PoolSpecs() []quota.PoolSpec {
	return poolSpecs(q.Pools)
}

// poolSpecs maps pool blocks to specs. Nil for none.
func poolSpecs(pools []PoolBlock) []quota.PoolSpec {
	if len(pools) == 0 {
		return nil
	}

	specs := make([]quota.PoolSpec, 0, len(pools))

	for _, pool := range pools {
		specs = append(specs, quota.PoolSpec{
			Name:   pool.Name,
			Meter:  quota.Meter(pool.Meter),
			Limit:  pool.Limit,
			Period: quota.Period(pool.Period),
		})
	}

	return specs
}

// Loopback reports whether addr, a host and port, only reaches this machine,
// for a listener or a plugin that may go without TLS. An empty host is every
// interface.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}

	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
