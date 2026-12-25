//go:build integration

// -------------------------------------------------------------------------------
// End-to-End Harness
//
// Author: Alex Freidah
//
// A server as `vagabond server` runs one, on the shared Postgres container and
// the fake providers a test configures. Usage and abandoned dispatches are
// seeded into the store before the server starts, since it reads both at
// startup. Tests drive it through the API client and the CLI.
// -------------------------------------------------------------------------------

package integration

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/cli"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/ledger"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Seconds-metered pools count milliseconds.
const second = 1000

// runTimeout bounds waiting for a run to end.
const runTimeout = 30 * time.Second

// proxyDomain is what the proxy names services under.
const proxyDomain = "svc.test"

// -------------------------------------------------------------------------
// SUITE
// -------------------------------------------------------------------------

// TestMain starts Postgres once for the package and stops it after.
func TestMain(m *testing.M) {
	pgtest.Main(m)
}

// -------------------------------------------------------------------------
// HARNESS
// -------------------------------------------------------------------------

// harness is the providers a test configured and the store they charge. Servers
// started from it share both, serve agents on agents when it is set, and
// services through the proxy on proxy when that is. When peers is set, they
// also answer other servers there and join the servers in cluster. stop stops
// the server started last.
type harness struct {
	t        *testing.T
	registry *registry.Registry
	store    *postgres.Store
	agents   net.Listener
	proxy    net.Listener
	peers    net.Listener
	cluster  []string
	stop     context.CancelFunc
}

// newHarness builds the providers cfg declares, refreshed, and an empty store.
func newHarness(t *testing.T, cfg string) *harness {
	t.Helper()

	return &harness{t: t, registry: providers(t, cfg), store: pgtest.Open(t, pgtest.Postgres())}
}

// providers builds the providers cfg declares and refreshes them.
func providers(t *testing.T, cfg string, opts ...registry.Option) *registry.Registry {
	t.Helper()

	ctx := context.Background()

	file, diags := config.Load("test.hcl", []byte(cfg))
	if diags.HasErrors() {
		t.Fatalf("config: %s", diags.Error())
	}

	reg, diags := registry.New(ctx, file, opts...)
	if diags.HasErrors() {
		t.Fatalf("registry: %s", diags.Error())
	}

	if err := reg.Refresh(ctx); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	return reg
}

// serve starts a server on the harness's providers and store, points the CLI
// at it, and returns a client for it. It stops when the test ends.
func (h *harness) serve(opts ...server.Option) *api.Client {
	h.t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	led, err := ledger.New(ctx, h.registry.Budgets(), h.store)
	if err != nil {
		h.t.Fatalf("ledger: %v", err)
	}

	listener := testkit.Loopback(h.t)
	stores := &server.Stores{
		Executions: h.store, Jobs: h.store, Disabled: h.store, Deployments: h.store, Events: h.store, SigningKeys: h.store,
	}
	srv := server.New(h.registry, led, stores, nil, opts...)
	done := make(chan error, 1)

	go func() { done <- srv.Serve(ctx, listener, nil) }()

	if h.agents != nil {
		go func() { _ = srv.ServeAgents(ctx, h.agents) }()
	}

	if h.peers != nil {
		go func() { _ = srv.ServePeers(ctx, h.peers) }()
		go func() { _ = srv.Join(ctx, h.cluster, nil) }()
	}

	h.stop = cancel

	proxied := make(chan struct{})

	go func() {
		defer close(proxied)

		if h.proxy != nil {
			_ = srv.ServeProxy(ctx, h.proxy, proxyDomain, nil)
		}
	}()

	h.t.Cleanup(func() {
		cancel()
		<-done
		<-proxied
	})

	address := "http://" + listener.Addr().String()
	h.t.Setenv("VAGABOND_ADDR", address)

	// Whatever the shell running the tests points its own commands at stays out of these
	for _, name := range []string{
		"VAGABOND_NAMESPACE", "VAGABOND_TOKEN",
		"VAGABOND_TLS_CA", "VAGABOND_TLS_CERT", "VAGABOND_TLS_KEY", "VAGABOND_TLS_SERVER_NAME",
	} {
		h.t.Setenv(name, "")
	}

	client, err := api.NewClient(address, nil, "")
	if err != nil {
		h.t.Fatalf("client: %v", err)
	}

	return client
}

// -------------------------------------------------------------------------
// SEEDING
// -------------------------------------------------------------------------

// spend reserves amount of provider's pool this period, as standing usage the
// server reads at startup.
func (h *harness) spend(provider, pool string, amount, limit int64) {
	h.t.Helper()

	id := testkit.NewID(h.t)
	period := quota.PeriodMonthly.Key(time.Now())

	fits, _, err := h.store.Reserve(context.Background(), &ledger.Reservation{
		ID: id, Provider: provider, Created: time.Now(),
		Charges: []ledger.Charge{{Pool: pool, Period: period, Amount: amount, Limit: limit}},
	})
	if err != nil || !fits {
		h.t.Fatalf("Reserve() = %t, %v", fits, err)
	}
}

// used reads what provider's pool has charged this period.
func (h *harness) used(provider, pool string) int64 {
	h.t.Helper()

	period := quota.PeriodMonthly.Key(time.Now())

	usage, err := h.store.ReadUsage(context.Background(), []string{period})
	if err != nil {
		h.t.Fatalf("ReadUsage() = %v", err)
	}

	return usage[ledger.Key{Provider: provider, Pool: pool, Period: period}]
}

// done polls the store until dispatch id is done: every execution settled and
// released, which comes after the verdict await returns on. A test reads
// charges and releases only once it is.
func (h *harness) done(id string) *execution.Dispatch {
	h.t.Helper()

	dispatch, err := execution.ParseID(id)
	if err != nil {
		h.t.Fatalf("ParseID(%q) = %v", id, err)
	}

	var d *execution.Dispatch

	testkit.Eventually(h.t, runTimeout, "dispatch "+id+" to be done", func() bool {
		got, err := h.store.GetDispatch(context.Background(), dispatch)
		d = got

		return err == nil && !got.Done.IsZero()
	})

	return d
}

// -------------------------------------------------------------------------
// DRIVING
// -------------------------------------------------------------------------

// run executes the CLI against the most recently started server and returns
// its exit code and what it wrote to each stream.
func run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer

	code := cli.Run(args, strings.NewReader(""), &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// await polls a dispatch until it ends, or fails the test after runTimeout.
func await(t *testing.T, client *api.Client, id string) *api.Dispatch {
	t.Helper()

	var d *api.Dispatch

	testkit.Eventually(t, runTimeout, "dispatch "+id+" to end", func() bool {
		d = dispatchStatus(t, client, id)

		return d.State != string(execution.DispatchRunning)
	})

	return d
}

// dispatchStatus reads a dispatch as it stands, failing the test if the
// server cannot say.
func dispatchStatus(t *testing.T, client *api.Client, id string) *api.Dispatch {
	t.Helper()

	d, err := client.DispatchStatus(context.Background(), id)
	if err != nil {
		t.Fatalf("DispatchStatus() = %v", err)
	}

	return d
}
