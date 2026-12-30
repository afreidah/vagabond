//go:build integration

// -------------------------------------------------------------------------------
// Cache Bucket Against MinIO
//
// Author: Alex Freidah
//
// A real MinIO: a key not saved yet gets a save URL and restores the newest
// cache under its first matching restore key, one saved is only restored,
// namespaces never see each other's caches, and pruning deletes what is past
// the bucket's max age.
// -------------------------------------------------------------------------------

package cache

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// minioImage is a mirror of a pinned MinIO release, since neither Docker Hub
// nor quay.io serves MinIO to anonymous pulls.
const minioImage = "ghcr.io/afreidah/minio:RELEASE.2025-04-22T22-12-26Z"

// The MinIO root user the bucket signs as.
const (
	accessKey = "vagabond"
	secretKey = "vagabond-secret"
)

// startBucket runs a MinIO for the test and returns a Bucket on it, with its
// bucket created unless missing is set.
func startBucket(t *testing.T, missing bool) *Bucket {
	t.Helper()

	container, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        minioImage,
			ExposedPorts: []string{"9000/tcp"},
			Cmd:          []string{"server", "/data"},
			Env:          map[string]string{"MINIO_ROOT_USER": accessKey, "MINIO_ROOT_PASSWORD": secretKey},
			WaitingFor:   wait.ForHTTP("/minio/health/live").WithPort("9000/tcp").WithStartupTimeout(time.Minute),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("starting MinIO: %v", err)
	}

	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, _ := container.Host(t.Context())
	port, _ := container.MappedPort(t.Context(), "9000/tcp")

	cfg := &config.CacheBlock{
		Endpoint: fmt.Sprintf("http://%s:%s", host, port.Port()), Bucket: "caches", AccessKeyID: accessKey,
	}

	b, err := New(cfg, secretKey, telemetry.Discard())
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if !missing {
		if err := b.client.MakeBucket(t.Context(), cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
			t.Fatalf("creating the bucket: %v", err)
		}
	}

	return b
}

// resolve resolves cache c in namespace, failing the test on an error.
func resolve(t *testing.T, b *Bucket, namespace string, c *job.Cache) *job.CacheTransfer {
	t.Helper()

	out, err := b.Resolve(t.Context(), namespace, c, 10*time.Minute)
	if err != nil {
		t.Fatalf("Resolve(%q) = %v", c.Key, err)
	}

	return out
}

// save uploads body through a resolved save URL, as an agent does.
func save(t *testing.T, out *job.CacheTransfer, body string) {
	t.Helper()

	if out.SaveURL == "" {
		t.Fatalf("Resolve(%q) gave no save URL", out.Key)
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, out.SaveURL, strings.NewReader(body))

	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("saving %q: %v %v", out.Key, resp, err)
	}

	_ = resp.Body.Close()
}

// restored reads what a resolved restore URL serves.
func restored(t *testing.T, out *job.CacheTransfer) string {
	t.Helper()

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, out.RestoreURL, nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("restoring %q: %v %v", out.Restored, resp, err)
	}

	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)

	return string(body)
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// A first run restores nothing and saves its key; once saved the key is only
// restored; a new key restores the newest under its first matching restore
// key; and another namespace sees none of it.
func TestResolve(t *testing.T) {
	b := startBucket(t, false)
	paths := []string{"/go/pkg/mod"}

	// Nothing saved yet
	first := resolve(t, b, "ci", &job.Cache{Key: "go-a", RestoreKeys: []string{"go-"}, Paths: paths})
	if first.Restored != "" || first.RestoreURL != "" || first.Key != "go-a" || first.Paths[0] != paths[0] {
		t.Fatalf("first Resolve() = %+v, want only a save", first)
	}

	save(t, first, "a")

	// Saved keys are restored and never written again
	again := resolve(t, b, "ci", &job.Cache{Key: "go-a", Paths: paths})
	if again.Restored != "go-a" || again.SaveURL != "" || restored(t, again) != "a" {
		t.Fatalf("saved Resolve() = %+v, want go-a restored and no save", again)
	}

	// A new key falls back to the newest under a restore key, which LastModified orders to the second
	time.Sleep(time.Second)

	second := resolve(t, b, "ci", &job.Cache{Key: "go-b x/y", RestoreKeys: []string{"go-"}, Paths: paths})
	if second.Restored != "go-a" || restored(t, second) != "a" {
		t.Fatalf("fallback Resolve() = %+v, want go-a restored", second)
	}

	save(t, second, "b")

	third := resolve(t, b, "ci", &job.Cache{Key: "go-c", RestoreKeys: []string{"none-", "go-b", "go-"}, Paths: paths})
	if third.Restored != "go-b x/y" || restored(t, third) != "b" || third.SaveURL == "" {
		t.Errorf("newest Resolve() = %+v, want go-b x/y restored and a save", third)
	}

	// Nothing under any restore key
	none := resolve(t, b, "ci", &job.Cache{Key: "node-a", RestoreKeys: []string{"node-"}, Paths: paths})
	if none.Restored != "" || none.SaveURL == "" {
		t.Errorf("unmatched Resolve() = %+v, want only a save", none)
	}

	// Another namespace's caches are not seen
	other := resolve(t, b, "other", &job.Cache{Key: "go-a", RestoreKeys: []string{"go-"}, Paths: paths})
	if other.Restored != "" || other.SaveURL == "" {
		t.Errorf("other namespace Resolve() = %+v, want only a save", other)
	}
}

// Pruning keeps what is younger than the max age and deletes the rest.
func TestPrune(t *testing.T) {
	b := startBucket(t, false)

	for _, key := range []string{"a", "b"} {
		save(t, resolve(t, b, "ci", &job.Cache{Key: key, Paths: []string{"/x"}}), key)
	}

	if n, err := b.Prune(t.Context(), time.Now()); n != 0 || err != nil {
		t.Errorf("Prune(now) = %d, %v; want nothing deleted", n, err)
	}

	if n, err := b.Prune(t.Context(), time.Now().Add(b.maxAge+time.Hour)); n != 2 || err != nil {
		t.Errorf("Prune(past max age) = %d, %v; want 2 deleted", n, err)
	}

	if out := resolve(t, b, "ci", &job.Cache{Key: "a", Paths: []string{"/x"}}); out.Restored != "" {
		t.Errorf("Resolve() after prune = %+v, want nothing restored", out)
	}
}

// A bucket that does not exist fails resolving, listing restore keys and
// pruning with errors naming what was being done.
func TestMissingBucket(t *testing.T) {
	b := startBucket(t, true)

	if _, err := b.Resolve(t.Context(), "ci", &job.Cache{Key: "a", Paths: []string{"/x"}}, 0); err == nil ||
		!strings.Contains(err.Error(), `looking up cache "a"`) {
		t.Errorf("Resolve() = %v, want the lookup refused", err)
	}

	if _, err := b.newest(t.Context(), "ci", []string{"a"}); err == nil || !strings.Contains(err.Error(), "listing caches") {
		t.Errorf("newest() = %v, want the listing refused", err)
	}

	if _, err := b.Prune(t.Context(), time.Now()); err == nil || !strings.Contains(err.Error(), "listing caches") {
		t.Errorf("Prune() = %v, want the listing refused", err)
	}
}
