// -------------------------------------------------------------------------------
// Test Server
//
// Author: Alex Freidah
//
// Every command but job validate talks to a server, so these tests start one
// in-process: the configured fake providers over memory stores, as server -dev
// runs them, behind httptest or on a loopback TLS listener, requiring the API
// tokens the configuration declares, with agents joined on a loopback port when
// a test needs a node. No provider has credentials, and nothing contacts
// anything outside the process.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"crypto/tls"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/testkit"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	"github.com/afreidah/vagabond/internal/tlsconfig/tlstest"
)

// testServer is a running server and the registry behind it, so a test can
// change how a fake provider answers.
type testServer struct {
	address  string
	registry *registry.Registry
	srv      *server.Server
}

// serve starts a server over the providers cfg configures, with every store in
// memory and opts besides, and stops it when the test ends.
func serve(t *testing.T, cfg string, opts ...server.Option) *testServer {
	t.Helper()

	srv, reg := devFixture(t, cfg, opts...)

	httpServer := httptest.NewServer(srv.Handler())
	t.Cleanup(httpServer.Close)

	return &testServer{address: httpServer.URL, registry: reg, srv: srv}
}

// join connects an agent named name, running workloads on a fake executor, to
// a server serve started, and returns once the server lists it. The agent and
// the listener it dialled stop when the test ends.
func (s *testServer) join(t *testing.T, name string) {
	t.Helper()

	listener := testkit.Loopback(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		_ = s.srv.ServeAgents(ctx, listener)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	agenttest.Run(t, &agent.Config{Servers: []string{listener.Addr().String()}, Pool: "homelab", Name: name},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192}, &executortest.Fake{})

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	testkit.Eventually(t, 5*time.Second, "node "+name, func() bool {
		nodes, err := client.Nodes(t.Context())

		return err == nil && slices.ContainsFunc(nodes, func(n api.NodeListStub) bool { return n.Name == name })
	})
}

// serveTLS starts the same server over TLS with a certificate from ca,
// requiring client certificates ca signed.
func serveTLS(t *testing.T, cfg string, ca *tlstest.CA) *testServer {
	t.Helper()

	srv, reg := devFixture(t, cfg)
	certFile, keyFile := ca.Server(t)

	tlsConfig, _, err := tlsconfig.Server(certFile, keyFile, ca.File, tls.VerifyClientCertIfGiven)
	if err != nil {
		t.Fatalf("Server() = %v", err)
	}

	address, _ := listen(t, srv, tlsConfig)

	return &testServer{address: "https://" + address, registry: reg, srv: srv}
}

// listen serves srv on a loopback port, over TLS when tlsConfig is set, and
// returns its address and a stop that shuts it down and waits, which also
// runs when the test ends.
func listen(t *testing.T, srv *server.Server, tlsConfig *tls.Config) (string, func()) {
	t.Helper()

	listener := testkit.Loopback(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- srv.ServeListener(ctx, listener, tlsConfig) }()

	stop := sync.OnceFunc(func() {
		cancel()
		<-done
	})
	t.Cleanup(stop)

	return listener.Addr().String(), stop
}

// devFixture builds the providers cfg configures and a server over them with
// every store in memory, as server -dev does, with extra options besides, and
// clears the environment the client commands read so a developer's own
// settings cannot leak in.
func devFixture(t *testing.T, cfg string, extra ...server.Option) (*server.Server, *registry.Registry) {
	t.Helper()

	ctx := context.Background()

	file, diags := config.Load("test.hcl", []byte(cfg))
	if diags.HasErrors() {
		t.Fatalf("config: %s", diags.Error())
	}

	conns := nodes.New(nil)

	reg, diags := registry.New(ctx, file, registry.WithNodes(conns))
	if diags.HasErrors() {
		t.Fatalf("registry: %s", diags.Error())
	}

	if err := reg.Refresh(ctx); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	opts, vaultClient, err := serverOptions(ctx, file, conns, nil)
	if err != nil {
		t.Fatalf("serverOptions() = %v", err)
	}

	srv, err := devServer(ctx, reg, vaultClient, nil, append(opts, extra...)...)
	if err != nil {
		t.Fatalf("devServer() = %v", err)
	}

	clearClientEnv(t)

	return srv, reg
}

// clearClientEnv empties every variable the client commands read.
func clearClientEnv(t *testing.T) {
	t.Helper()

	for _, name := range []string{addressEnv, namespaceEnv, tokenEnv, tlsCAEnv, tlsCertEnv, tlsKeyEnv, tlsServerNameEnv} {
		t.Setenv(name, "")
	}
}

// at runs a command against the server, with -address placed after the
// command's own words.
func (s *testServer) at(words []string, args ...string) (int, string, string) {
	full := append(append(append([]string{}, words...), "-address", s.address), args...)

	return run(full...)
}

// writeConfig puts configuration in a temporary file.
func writeConfig(t *testing.T, src string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "vagabond.hcl")

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("writing the configuration: %v", err)
	}

	return path
}
