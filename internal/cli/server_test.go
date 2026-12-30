// -------------------------------------------------------------------------------
// server Tests
//
// Author: Alex Freidah
//
// What the server command refuses before it listens, and that agent serving
// stopping on its own stops the server. Serving itself is covered by
// internal/server and by every command test here, which runs against one.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// startServer runs the server command with a temporary configuration, from a
// directory where nothing is discovered.
func startServer(t *testing.T, cfg string, extra ...string) (int, string) {
	t.Helper()

	t.Setenv("VAGABOND_CONFIG", "")
	t.Chdir(t.TempDir())

	code, _, stderr := run(append([]string{"server", "-config", writeConfig(t, cfg)}, extra...)...)

	return code, stderr
}

// A server with no configuration names where it looked.
func TestServer_NoConfiguration(t *testing.T) {
	t.Setenv("VAGABOND_CONFIG", "")
	t.Chdir(t.TempDir())

	code, _, stderr := run("server")

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	for _, want := range []string{"no configuration found", "VAGABOND_CONFIG", "vagabond.hcl"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("error is missing %q:\n%s", want, stderr)
		}
	}
}

// A configuration that parses and declares no provider is refused, since there
// is nothing to run on.
func TestServer_NoProviders(t *testing.T) {
	code, stderr := startServer(t, "# nothing here\n", "-dev")

	if code != ExitFailure || !strings.Contains(stderr, "No providers are configured") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// The server and the agent take no arguments, so one is refused rather than
// ending the flags before it and dropping those after.
func TestServer_RefusesAnArgument(t *testing.T) {
	for _, args := range [][]string{
		{"server", "-dev", "extra"},
		{"agent", "-pool", "homelab", "extra", "-firecracker"},
	} {
		code, _, stderr := run(args...)

		if code != ExitFailure || !strings.Contains(stderr, "This command takes no arguments.") {
			t.Errorf("%s = %d, stderr:\n%s\nwant the argument refused", strings.Join(args, " "), code, stderr)
		}
	}
}

// A malformed configuration reports why.
func TestServer_BadConfiguration(t *testing.T) {
	code, stderr := startServer(t, `provider "broken" { type = }`, "-dev")

	if code != ExitFailure || stderr == "" {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// An agent listener reachable beyond this machine needs agent_tls, since an
// agent without a certificate could register as any node.
func TestServer_AgentBindBeyondLoopbackNeedsTLS(t *testing.T) {
	code, stderr := startServer(t, `
provider "fn" { type = "fake-function" }
server { agent_bind = "0.0.0.0:0" }
`, "-dev")

	if code != ExitFailure || !strings.Contains(stderr, "agent_tls") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// An API address already taken stops the server command with why, after it
// opened the agent listener.
func TestServer_APIAddressInUse(t *testing.T) {
	taken := testkit.Loopback(t)

	code, stderr := startServer(t, fmt.Sprintf(`
provider "fn" { type = "fake-function" }

server {
  bind       = %q
  agent_bind = "127.0.0.1:0"
}
`, taken.Addr().String()), "-dev")

	if code != ExitFailure || !strings.Contains(stderr, "listening for API requests on") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// The server stops with whichever part stops first: agent serving that stops
// on its own takes the API down and says why, so the server never answers
// while no agent can connect, and the caller giving up is a clean stop.
func TestRunServer_StopsWithEitherPart(t *testing.T) {
	tests := []struct {
		name string
		stop func(t *testing.T, agents net.Listener, api string, cancel context.CancelFunc)
		want string // in the error; empty for none
	}{
		{"agent listener closed", func(_ *testing.T, agents net.Listener, _ string, _ context.CancelFunc) {
			_ = agents.Close()
		}, "serving agents"},
		{"caller gives up", func(t *testing.T, _ net.Listener, api string, cancel context.CancelFunc) {
			accepting(t, api)
			cancel()
		}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := devFixture(t, `provider "fn" { type = "fake-function" }`)
			agents := testkit.Loopback(t)
			api := testkit.FreeAddress(t)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)

			beside := map[string]func(context.Context) error{
				"serving agents": func(ctx context.Context) error { return srv.ServeAgents(ctx, agents) },
			}

			go func() { done <- runServer(ctx, srv, telemetry.Discard(), api, nil, beside) }()

			tt.stop(t, agents, api, cancel)

			select {
			case err := <-done:
				if (tt.want == "") != (err == nil) || !strings.Contains(fmt.Sprint(err), tt.want) {
					t.Errorf("runServer() = %v, want an error naming %q", err, tt.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("runServer() kept running")
			}
		})
	}
}

// accepting waits until addr accepts connections, failing the test after
// five seconds.
func accepting(t *testing.T, addr string) {
	t.Helper()

	var d net.Dialer

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if conn, err := d.DialContext(t.Context(), "tcp", addr); err == nil {
			_ = conn.Close()

			return
		}
	}

	t.Fatalf("%s never accepted a connection", addr)
}

// A provider's warnings are shown as the server starts, not only beside an
// error.
func TestServer_ShowsProviderWarnings(t *testing.T) {
	t.Setenv("VAGABOND_TEST_IBM_KEY", "an-api-key")

	_, stderr := startServer(t, `
provider "ibm" {
  type = "code-engine"

  config {
    region     = "us-sooth"
    project_id = "00000000-0000-0000-0000-000000000000"
  }

  credentials {
    env = "VAGABOND_TEST_IBM_KEY"
  }
}
`)

	if !strings.Contains(stderr, "Unknown Code Engine region") {
		t.Errorf("stderr:\n%s\nwant the region warning", stderr)
	}
}

// Without -dev the server keeps everything in the store, so it needs one.
func TestServer_NeedsAStore(t *testing.T) {
	code, stderr := startServer(t, `provider "fn" { type = "fake-function" }`)

	if code != ExitFailure || !strings.Contains(stderr, "store block, or -dev") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// No cache block is no bucket, a secret key that cannot be read is an error
// naming the cache's credentials, and one that can builds the bucket.
func TestCacheBucket(t *testing.T) {
	if bucket, err := cacheBucket(t.Context(), nil, telemetry.Discard()); bucket != nil || err != nil {
		t.Errorf("cacheBucket(nil) = %v, %v; want neither", bucket, err)
	}

	cfg := &config.CacheBlock{
		Endpoint: "http://s3.example.com", Bucket: "caches", AccessKeyID: "vagabond",
		Credentials: &config.CredentialsBlock{Env: new("VAGABOND_TEST_CACHE_SECRET")},
	}

	t.Setenv("VAGABOND_TEST_CACHE_SECRET", "")
	_ = os.Unsetenv("VAGABOND_TEST_CACHE_SECRET")

	if _, err := cacheBucket(t.Context(), cfg, telemetry.Discard()); err == nil || !strings.Contains(err.Error(), "cache credentials") {
		t.Errorf("cacheBucket() without its secret = %v, want the credentials named", err)
	}

	t.Setenv("VAGABOND_TEST_CACHE_SECRET", "secret")

	if bucket, err := cacheBucket(t.Context(), cfg, telemetry.Discard()); bucket == nil || err != nil {
		t.Errorf("cacheBucket() = %v, %v; want the bucket", bucket, err)
	}
}
