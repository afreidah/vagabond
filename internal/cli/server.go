// -------------------------------------------------------------------------------
// vagabond server
//
// Author: Alex Freidah
//
// Runs the server until interrupted. Everything the command does beyond flags
// and configuration is in internal/server, so it can be started and stopped
// from a test. With -dev every store is in memory, so the configured providers
// can be driven with no database.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/ledger"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/render"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/serving"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/submission"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	"github.com/afreidah/vagabond/internal/vault"
)

// maxConnsPerClient is how many connections one client IP may hold open on
// the API, agent and peer listeners. The proxy has no limit, since every
// caller there arrives through the load balancer in front of it.
const maxConnsPerClient = 100

// -------------------------------------------------------------------------
// COMMAND
// -------------------------------------------------------------------------

// ServerCommand implements `vagabond server`.
type ServerCommand struct {
	*Meta

	configPath string
	dev        bool
	telOpts    telemetry.Options
}

// Synopsis returns the one-line description shown in help listings.
func (c *ServerCommand) Synopsis() string {
	return "Run the Vagabond server"
}

// Help returns the full usage text.
func (c *ServerCommand) Help() string {
	text := `
Usage: vagabond server [options]

  Runs the server: the HTTP API under /v1, backed by the configured providers
  and store, until interrupted. Requires a store block unless -dev is given.

  Listens on the server block's bind address, 127.0.0.1:4747 by default, with
  TLS when its tls block names a certificate and key, and requiring a client
  certificate on every route but /v1/health and /.well-known/jwks.json when
  the block also names a ca. Token blocks require an API token on every route
  but those two. Listens for agents on its agent_bind address, 127.0.0.1:4748
  by default. An agent_bind beyond loopback requires an agent_tls block, so
  every agent presents a certificate.

  With a vault block, tasks with a vault block log in to Vault at submit with
  an identity the server signs, and read secrets into their environment
  through their templates. The signing keys are kept in the store, rotated
  every 30 days, and published at /.well-known/jwks.json.

  Stopping the server drains requests and leaves running dispatches to the
  next server, which resumes them once their leases lapse.

Server Options:

  -config <path>
    Configuration file or directory. A directory loads every .hcl file inside
    it.

    Defaults to $VAGABOND_CONFIG, then the first of these that exists:
    ./vagabond.hcl, the user configuration directory, /etc/vagabond.d.

  -dev
    Keep jobs, executions, quota usage, disabled providers and nodes, and
    signing keys in memory, losing them on exit. A store block is ignored.

  -log-level <level>
    debug, info, warn or error. Defaults to info. Requests are logged at
    debug; dispatches at info.

  -log-json
    Write each log line as JSON, for a log collector, in place of text.
` + telemetryHelp

	return strings.TrimSpace(text)
}

// Run starts the server and blocks until an interrupt or SIGTERM, then shuts
// it down.
func (c *ServerCommand) Run(args []string) int {
	if _, ok := c.parse(c.flags(), args, noArgs, c.Help()); !ok {
		return ExitFailure
	}

	ctx, stop := interruptible()
	defer stop()

	tel, flush, err := c.startTelemetry(ctx, c.telOpts, "vagabond-server")
	if err != nil {
		return c.Errorf("%s", err)
	}

	defer flush()

	limitMemory()

	// The server fills this as agents connect, and pool providers read it
	conns := nodes.New(tel)

	reg, cfg, code := c.loadRegistry(ctx, c.configPath, conns)
	if reg == nil {
		return code
	}

	if reg.Len() == 0 {
		return c.Errorf("No providers are configured, so there is nothing to run on.")
	}

	var srv *server.Server

	opts, vaultClient, err := serverOptions(ctx, cfg, conns, tel)
	if err != nil {
		return c.Errorf("%s", err)
	}

	plugins, pluginPairs, err := submission.New(cfg.JobPlugins, tel)
	if err != nil {
		return c.Errorf("%s", err)
	}

	defer func() { _ = plugins.Close() }()

	opts = append(opts, server.WithPlugins(plugins))

	switch {
	case c.dev:
		if cfg.Store != nil {
			c.Ui.Warn("Running with -dev: the store block is ignored and everything is kept in memory.")
		}

		srv, err = devServer(ctx, reg, vaultClient, tel, opts...)

	case cfg.Store == nil:
		return c.Errorf("The server needs a store block, or -dev to keep everything in memory.")

	default:
		var closeStore func()

		srv, closeStore, err = storeServer(ctx, cfg.Store.DSN, reg, vaultClient, tel, opts...)
		if err == nil {
			defer closeStore()
		}
	}

	if err != nil {
		return c.Errorf("%s", err)
	}

	tlsConfig, apiPair, err := apiTLS(cfg.Server)
	if err != nil {
		return c.Errorf("%s", err)
	}

	c.warnOpenAPI(cfg.Server.Address(), tlsConfig, len(cfg.Tokens) > 0)

	beside, besidePairs, err := besideAPI(ctx, srv, cfg.Server, tel)
	if err != nil {
		return c.Errorf("%s", err)
	}

	// A renewed certificate is presented from the next handshake on
	pairs := slices.Concat([]*tlsconfig.Pair{apiPair}, besidePairs, pluginPairs)
	onHangup(ctx, func() { srv.ReloadCertificates(ctx, pairs...) }, pairs...)

	if err := runServer(ctx, srv, tel, cfg.Server.Address(), tlsConfig, beside); err != nil {
		return c.Errorf("%s", err)
	}

	return ExitSuccess
}

// flags registers what Run parses: -config, -dev and the telemetry options.
func (c *ServerCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("server")
	fs.StringVar(&c.configPath, "config", "", "configuration file or directory")
	fs.BoolVar(&c.dev, "dev", false, "keep every store in memory")
	c.telOpts.Register(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *ServerCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses.
func (c *ServerCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}

// runServer serves the API on addr, its connections limited and counted in
// tel, until ctx ends, with what beside serves, the agents and the proxy, each
// under what its error is named, and returns once all have stopped. Any
// stopping on its own stops the rest, so the server never answers while no
// agent can connect.
func runServer(
	ctx context.Context, srv *server.Server, tel *telemetry.Telemetry, addr string, tlsConfig *tls.Config,
	beside map[string]func(context.Context) error,
) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	stopped := make(chan error, len(beside))

	for what, serve := range beside {
		go func() {
			err := serve(ctx)
			if err != nil {
				err = fmt.Errorf("%s: %w", what, err)
			}

			stopped <- err

			stop()
		}()
	}

	api, err := listenLimited(ctx, tel, addr, "bind", "API requests")
	if err == nil {
		err = srv.Serve(ctx, api, tlsConfig)
	}

	stop()

	for range beside {
		err = errors.Join(err, <-stopped)
	}

	return err
}

// limitMemory sets the Go memory limit to nine tenths of the memory the
// server may use, the tightest of the host's and its cgroups' limits, so the
// garbage collector works harder before the kernel would kill the process.
// GOMEMLIMIT in the environment wins, and a host it cannot read is left alone.
// go_gc_gomemlimit_bytes shows the limit.
func limitMemory() {
	if _, set := os.LookupEnv("GOMEMLIMIT"); set {
		return
	}

	if node, err := fingerprint.Take(os.DirFS("/"), fingerprint.Caps{}); err == nil {
		debug.SetMemoryLimit((node.Memory << 20) * 9 / 10)
	}
}

// -------------------------------------------------------------------------
// PROVIDERS AND STORES
// -------------------------------------------------------------------------

// loadRegistry loads configuration and builds and refreshes its providers, with
// pools over conns. A provider that does not answer is a warning, not fatal.
func (m *Meta) loadRegistry(
	ctx context.Context, configPath string, conns *nodes.Conns,
) (*registry.Registry, *config.File, int) {
	path, err := config.Discover(configPath)
	if err != nil {
		return nil, nil, m.Errorf("%s", err)
	}

	cfg, diags := config.LoadPath(path)
	if diags.HasErrors() {
		renderDiagnostics(m.Ui, cfg.Files(), diags, m.color())

		return nil, nil, ExitFailure
	}

	reg, regDiags := registry.New(ctx, cfg, registry.WithNodes(conns))

	// Warnings are shown too, alongside the errors or ahead of the start
	if diags = append(diags, regDiags...); len(diags) > 0 {
		renderDiagnostics(m.Ui, cfg.Files(), diags, m.color())
	}

	if diags.HasErrors() {
		return nil, nil, ExitFailure
	}

	if err := reg.Refresh(ctx); err != nil {
		m.Ui.Warn(fmt.Sprintf("Some providers did not answer: %s", err))
	}

	return reg, cfg, ExitSuccess
}

// serverOptions are the server settings cfg gives, shared by every way a
// server is built: its tokens, its agents, its tier mode and how output is
// kept, and the Vault client its tasks log in through, traced through tel,
// nil without a vault block.
func serverOptions(
	ctx context.Context, cfg *config.File, conns *nodes.Conns, tel *telemetry.Telemetry,
) ([]server.Option, *vault.Client, error) {
	tokens, err := apiTokens(ctx, cfg.Tokens)
	if err != nil {
		return nil, nil, err
	}

	var vaultClient *vault.Client

	if v := cfg.Server.VaultConfig(); v != nil {
		if vaultClient, err = vault.New(v, tel); err != nil {
			return nil, nil, err
		}
	}

	return []server.Option{
		server.WithNodes(conns),
		server.WithTierMode(cfg.Scheduling.TierMode()),
		server.WithMaxLogBytes(cfg.Server.MaxLogBytes()),
		server.WithMaxDispatches(cfg.Server.DispatchLimit()),
		server.WithRetention(cfg.Server.Retention()),
		server.WithTokens(tokens...),
	}, vaultClient, nil
}

// secretOptions render tasks' templates, and with a Vault client sign the
// identities they log in with, using the keys kept in keys.
func secretOptions(vaultClient *vault.Client, keys identity.Store, tel *telemetry.Telemetry) []server.Option {
	if vaultClient == nil {
		return []server.Option{server.WithRenderer(render.New(nil, nil, tel))}
	}

	keyring := identity.New(keys, time.Now)

	return []server.Option{server.WithKeyring(keyring), server.WithRenderer(render.New(vaultClient, keyring, tel))}
}

// devServer builds a server over memory stores, empty at every start, with
// opts, its tasks logging in through vaultClient when there is one.
func devServer(
	ctx context.Context, reg *registry.Registry, vaultClient *vault.Client, tel *telemetry.Telemetry,
	opts ...server.Option,
) (*server.Server, error) {
	led, err := ledger.New(ctx, reg.Budgets(), ledger.NewMemory(nil))
	if err != nil {
		return nil, err
	}

	opts = append(opts, secretOptions(vaultClient, memory.NewSigningKeys(), tel)...)

	mem := memory.NewStores()
	stores := &server.Stores{
		Executions: mem.Executions, Jobs: mem.Jobs, Disabled: mem.Disabled, Deployments: mem.Deployments, Events: mem.Events,
	}

	return server.New(reg, led, stores, tel, opts...), nil
}

// storeServer connects to the store, migrates it, and builds a server over it
// with opts, its tasks logging in through vaultClient when there is one. The
// function returned closes the connection.
func storeServer(
	ctx context.Context, dsn string, reg *registry.Registry, vaultClient *vault.Client, tel *telemetry.Telemetry,
	opts ...server.Option,
) (*server.Server, func(), error) {
	db, err := postgres.Open(ctx, dsn, tel)
	if err != nil {
		return nil, nil, fmt.Errorf("could not open the store: %w", err)
	}

	err = db.Migrate(ctx)
	if err == nil {
		err = db.VerifySchema(ctx)
	}

	if err != nil {
		db.Close()

		return nil, nil, fmt.Errorf("could not prepare the store: %w", err)
	}

	led, err := ledger.New(ctx, reg.Budgets(), db)
	if err != nil {
		db.Close()

		return nil, nil, fmt.Errorf("could not read quota usage: %w", err)
	}

	opts = append(opts, secretOptions(vaultClient, db, tel)...)

	stores := &server.Stores{Executions: db, Jobs: db, Disabled: db, Deployments: db, Events: db}

	return server.New(reg, led, stores, tel, opts...), db.Close, nil
}

// -------------------------------------------------------------------------
// LISTENERS
// -------------------------------------------------------------------------

// besideAPI opens the agent listener, the proxy's when there is a proxy block,
// and the peer listener when peer_bind is set, counting refused connections in
// tel. It returns what runServer serves beside the API, by name, and the Pairs
// that reload their certificates. If one listener fails, the ones already open
// are closed.
func besideAPI(
	ctx context.Context, srv *server.Server, block *config.ServerBlock, tel *telemetry.Telemetry,
) (_ map[string]func(context.Context) error, _ []*tlsconfig.Pair, err error) {
	if block == nil {
		block = &config.ServerBlock{}
	}

	var opened []net.Listener

	defer func() {
		for _, l := range opened {
			if err != nil {
				_ = l.Close()
			}
		}
	}()

	agents, agentPair, err := mutualListener(ctx, tel, block.AgentAddress(), block.AgentTLS,
		"agent_bind", "agent_tls", "agents")
	if err != nil {
		return nil, nil, err
	}

	opened = append(opened, agents)
	pairs := []*tlsconfig.Pair{agentPair}
	beside := map[string]func(context.Context) error{
		"serving agents": func(ctx context.Context) error { return srv.ServeAgents(ctx, agents) },
	}

	services, proxyTLS, proxyPair, err := proxyListener(ctx, block)
	if err != nil {
		return nil, nil, err
	}

	if services != nil {
		opened = append(opened, services)
		pairs = append(pairs, proxyPair)
		beside["serving services"] = func(ctx context.Context) error {
			return srv.ServeProxy(ctx, services, block.Proxy.Domain, proxyTLS)
		}
	}

	if block.PeerBind == nil {
		return beside, pairs, nil
	}

	peers, peerPairs, err := peering(ctx, srv, block, beside, tel)
	if err != nil {
		return nil, nil, err
	}

	opened = append(opened, peers)

	return beside, append(pairs, peerPairs...), nil
}

// peering opens the peer listener at peer_bind, counting refused connections
// in tel, and adds to beside both answering other servers there and joining
// the servers in join. It returns the listener and the Pairs that reload the
// listener's certificate and the one presented when dialling.
func peering(
	ctx context.Context, srv *server.Server, block *config.ServerBlock, beside map[string]func(context.Context) error,
	tel *telemetry.Telemetry,
) (net.Listener, []*tlsconfig.Pair, error) {
	var (
		dialTLS  *tls.Config
		dialPair *tlsconfig.Pair
	)

	if t := block.PeerTLS; t != nil {
		var err error
		if dialTLS, dialPair, err = tlsconfig.Client(t.CA, t.Cert, t.Key, ""); err != nil {
			return nil, nil, err
		}
	}

	peers, peerPair, err := mutualListener(ctx, tel, *block.PeerBind, block.PeerTLS,
		"peer_bind", "peer_tls", "other servers")
	if err != nil {
		return nil, nil, err
	}

	beside["serving peers"] = func(ctx context.Context) error { return srv.ServePeers(ctx, peers) }
	beside["joining peers"] = func(ctx context.Context) error { return srv.Join(ctx, block.Join, dialTLS) }

	return peers, []*tlsconfig.Pair{peerPair, dialPair}, nil
}

// mutualListener listens on addr as listenLimited does. With t it uses mutual
// TLS, so whoever connects must present a certificate signed by t's CA, and
// returns the Pair that reloads the listener's certificate. Without t it
// listens in plain TCP, and only on loopback, since anyone who could connect
// would be trusted. bindKey, tlsKey and who name the settings and the clients
// in errors.
func mutualListener(
	ctx context.Context, tel *telemetry.Telemetry, addr string, t *config.TLSBlock, bindKey, tlsKey, who string,
) (net.Listener, *tlsconfig.Pair, error) {
	var (
		tlsConfig *tls.Config
		pair      *tlsconfig.Pair
	)

	if t != nil {
		var err error
		if tlsConfig, pair, err = tlsconfig.Server(t.Cert, t.Key, t.CA, tls.RequireAndVerifyClientCert); err != nil {
			return nil, nil, err
		}
	} else if !config.Loopback(addr) {
		return nil, nil, fmt.Errorf("%s %s is reachable beyond this machine: add %s "+
			"to the server block so %s must present a certificate, or bind to 127.0.0.1", bindKey, addr, tlsKey, who)
	}

	listener, err := listenLimited(ctx, tel, addr, bindKey, who)
	if err != nil {
		return nil, nil, err
	}

	// Limited beneath TLS, so a connection is refused before its handshake
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}

	return listener, pair, nil
}

// proxyListener listens where the server block's proxy block says, with the
// TLS its tls block gives and the Pair that reloads its certificate; nothing
// at all without a proxy block.
func proxyListener(
	ctx context.Context, block *config.ServerBlock,
) (net.Listener, *tls.Config, *tlsconfig.Pair, error) {
	if block == nil || block.Proxy == nil {
		return nil, nil, nil, nil
	}

	var (
		tlsConfig *tls.Config
		pair      *tlsconfig.Pair
	)

	if t := block.Proxy.TLS; t != nil {
		var err error
		if tlsConfig, pair, err = tlsconfig.Server(t.Cert, t.Key, "", tls.NoClientCert); err != nil {
			return nil, nil, nil, err
		}
	}

	var lc net.ListenConfig

	addr := block.Proxy.Address()

	listener, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("listening for services' requests on %s: %w", addr, err)
	}

	return listener, tlsConfig, pair, nil
}

// listenLimited listens for who on addr, closing each connection from a
// client IP that already holds maxConnsPerClient, counted in tel under key,
// the setting addr comes from.
func listenLimited(ctx context.Context, tel *telemetry.Telemetry, addr, key, who string) (net.Listener, error) {
	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listening for %s on %s: %w", who, addr, err)
	}

	return serving.Limit(listener, maxConnsPerClient, tel.Metrics.ConnectionsRefused.WithLabelValues(key).Inc), nil
}

// apiTLS is the API's TLS from the server block's tls block, with the Pair
// that reloads its certificate, or nil to serve plain HTTP. With a ca, a client
// certificate is verified when one is given, so the health check still
// connects without one.
func apiTLS(block *config.ServerBlock) (*tls.Config, *tlsconfig.Pair, error) {
	if block == nil || block.TLS == nil {
		return nil, nil, nil
	}

	t := block.TLS

	return tlsconfig.Server(t.Cert, t.Key, t.CA, tls.VerifyClientCertIfGiven)
}

// warnOpenAPI warns when the API at addr is reachable beyond this machine and
// checks neither tokens nor client certificates, so anyone who can reach it
// can use it.
func (c *ServerCommand) warnOpenAPI(addr string, tlsConfig *tls.Config, tokens bool) {
	if tokens || (tlsConfig != nil && tlsConfig.ClientCAs != nil) || config.Loopback(addr) {
		return
	}

	c.Ui.Warn(fmt.Sprintf("The API on %s is reachable beyond this machine and accepts any client. "+
		"Declare a token block so requests must carry a token, or name a ca in the server block's "+
		"tls block so clients must present a certificate.", addr))
}

// -------------------------------------------------------------------------
// API TOKENS
// -------------------------------------------------------------------------

// apiTokens reads each token block's secret and turns the blocks into the
// tokens the server checks requests against. Two tokens with one secret are
// refused, since a request carrying it could not say which it is.
func apiTokens(ctx context.Context, blocks []config.Token) ([]server.Token, error) {
	tokens := make([]server.Token, 0, len(blocks))
	owners := make(map[string]string, len(blocks))

	for i := range blocks {
		b := &blocks[i]

		secret, err := b.Secret(ctx)
		if err != nil {
			return nil, err
		}

		if other, ok := owners[secret]; ok {
			return nil, fmt.Errorf("tokens %q and %q have the same secret", other, b.Name)
		}

		owners[secret] = b.Name

		access := make(map[string]server.Access, len(b.Namespaces))

		for _, ns := range b.Namespaces {
			access[ns.Name] = server.Read
			if ns.Policy == config.PolicyWrite {
				access[ns.Name] = server.Write
			}
		}

		tokens = append(tokens, server.Token{Name: b.Name, Secret: secret, Management: b.Management, Namespaces: access})
	}

	return tokens, nil
}
