// -------------------------------------------------------------------------------
// Local Cache Store Tests
//
// Author: Alex Freidah
//
// Covers saving a workload's directories to a presigned URL and restoring them
// from one, against an HTTP server answering GET and PUT as a bucket would:
// the node's local copy serving the next restore, a restore bringing only the
// workload's own paths, refusals leaving empty directories, the oldest copies
// going past the limit, and staging emptied at start.
// -------------------------------------------------------------------------------

package cache

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/go-slug"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// bucket answers GET and PUT for objects by path, refusing with status when
// it is set, and counts the GETs.
type bucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	status  int
	gets    atomic.Int32
}

// ServeHTTP stores a PUT's body under its path, which must carry its length,
// and serves it back to a GET, ignoring the query a presigned URL carries.
func (b *bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.status != 0 {
		http.Error(w, "refused by the test", b.status)

		return
	}

	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if r.ContentLength != int64(len(body)) {
			http.Error(w, "no content length", http.StatusLengthRequired)

			return
		}

		b.objects[r.URL.Path] = body

	case http.MethodGet:
		b.gets.Add(1)

		body, ok := b.objects[r.URL.Path]
		if !ok {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write(body)
	}
}

// newBucket starts a bucket for the test, returning it and its URL.
func newBucket(t *testing.T) (*bucket, string) {
	t.Helper()

	b := &bucket{objects: map[string][]byte{}}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)

	return b, srv.URL
}

// newStore is a store in a fresh directory keeping maxBytes of copies.
func newStore(t *testing.T, maxBytes int64) *Store {
	t.Helper()

	s, err := New(t.TempDir(), maxBytes, telemetry.Discard())
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	return s
}

// tree writes files, each path relative to dir holding its value.
func tree(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// archive packs files into an archive as Save writes one.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()

	src := t.TempDir()
	tree(t, src, files)

	packer, err := slug.NewPacker()
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if _, err := packer.Pack(src, &buf); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// read is the content of the file at path, failing the test when missing.
func read(t *testing.T, path string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	return string(body)
}

// empty reports whether the directory at path exists and holds nothing.
func empty(t *testing.T, path string) bool {
	t.Helper()

	entries, err := os.ReadDir(path)

	return err == nil && len(entries) == 0
}

// -------------------------------------------------------------------------
// SAVING AND RESTORING
// -------------------------------------------------------------------------

// A kept cache is uploaded and moved out of the workload's way; another node
// restores it with one download and reuses its copy after, and the node that
// saved it restores from the copy it kept, with no download at all.
func TestKeepAndRestore(t *testing.T) {
	b, base := newBucket(t)
	saver := newStore(t, DefaultMaxBytes)

	src := filepath.Join(t.TempDir(), "cache")
	tree(t, src, map[string]string{"go/pkg/mod/a.txt": "a", "go/pkg/mod/sub/b.txt": "b"})

	wc := &agentrpc.WorkloadCache{
		Paths: []string{"/go/pkg/mod"}, Key: "go", Restored: "go",
		SaveUrl: base + "/caches/ci/go?X-Amz-Signature=put", RestoreUrl: base + "/caches/ci/go?X-Amz-Signature=get",
	}

	if err := saver.Keep(wc, src); err != nil {
		t.Fatalf("Keep() = %v", err)
	}

	saver.Wait()

	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("Keep() left %s in place", src)
	}

	if _, ok := b.objects["/caches/ci/go"]; !ok {
		t.Fatalf("bucket holds %v, want the cache saved", b.objects)
	}

	if entries, _ := os.ReadDir(saver.staging()); len(entries) != 0 {
		t.Errorf("staging holds %d entries after the save, want none", len(entries))
	}

	// Another node downloads once, then restores from its copy
	other := newStore(t, DefaultMaxBytes)

	for i := range 2 {
		dst := t.TempDir()
		if err := other.Restore(t.Context(), wc, dst, os.Getuid(), os.Getgid()); err != nil {
			t.Fatalf("Restore() = %v", err)
		}

		if read(t, filepath.Join(dst, "go", "pkg", "mod", "sub", "b.txt")) != "b" {
			t.Errorf("restore %d did not bring the saved files", i)
		}
	}

	if n := b.gets.Load(); n != 1 {
		t.Errorf("bucket served %d GETs, want 1", n)
	}

	// The saving node already holds the copy
	dst := t.TempDir()
	if err := saver.Restore(t.Context(), wc, dst, os.Getuid(), os.Getgid()); err != nil || read(t, filepath.Join(dst, "go", "pkg", "mod", "a.txt")) != "a" {
		t.Errorf("Restore() on the saving node = %v, want the files", err)
	}

	if n := b.gets.Load(); n != 1 {
		t.Errorf("bucket served %d GETs, want still 1", n)
	}
}

// A restore brings only the workload's own paths from a cache saved with
// others, and a path the cache lacks starts as an empty directory.
func TestRestoreBringsOnlyItsPaths(t *testing.T) {
	b, base := newBucket(t)
	b.objects["/caches/ci/k"] = archive(t, map[string]string{"a/1": "1", "b/2": "2"})

	s := newStore(t, DefaultMaxBytes)
	dst := t.TempDir()
	wc := &agentrpc.WorkloadCache{Paths: []string{"/a", "/c/d"}, Restored: "k", RestoreUrl: base + "/caches/ci/k"}

	if err := s.Restore(t.Context(), wc, dst, os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("Restore() = %v", err)
	}

	if read(t, filepath.Join(dst, "a", "1")) != "1" || !empty(t, filepath.Join(dst, "c", "d")) {
		t.Error("Restore() did not bring /a and make /c/d empty")
	}

	if _, err := os.Stat(filepath.Join(dst, "b")); !os.IsNotExist(err) {
		t.Error("Restore() brought /b, which the workload does not keep")
	}
}

// A restore that is refused, does not unpack or cannot be reached leaves the
// workload empty directories, and no restore URL makes them at once.
func TestRestoreFailureStartsEmpty(t *testing.T) {
	b, base := newBucket(t)
	b.objects["/caches/ci/garbage"] = []byte("not an archive")

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	tests := map[string]string{
		"refused":       base + "/caches/ci/missing",
		"not a archive": base + "/caches/ci/garbage",
		"unreachable":   closed.URL + "/caches/ci/k",
		"not a URL":     "://nowhere",
		"no restore":    "",
	}

	for name, u := range tests {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, DefaultMaxBytes)
			dst := t.TempDir()
			wc := &agentrpc.WorkloadCache{Paths: []string{"/go/pkg/mod"}, RestoreUrl: u}

			if err := s.Restore(t.Context(), wc, dst, os.Getuid(), os.Getgid()); err != nil {
				t.Fatalf("Restore() = %v, want the failure only logged", err)
			}

			if !empty(t, filepath.Join(dst, "go", "pkg", "mod")) {
				t.Error("Restore() did not leave an empty directory")
			}
		})
	}
}

// Failing to make a directory the workload keeps is an error, since it would
// start without the mount it was promised.
func TestRestoreCannotMakeDirectories(t *testing.T) {
	dst := t.TempDir()
	tree(t, dst, map[string]string{"go": "a file where a directory goes"})

	wc := &agentrpc.WorkloadCache{Paths: []string{"/go/pkg/mod"}}

	if err := newStore(t, DefaultMaxBytes).Restore(t.Context(), wc, dst, os.Getuid(), os.Getgid()); err == nil {
		t.Error("Restore() succeeded, want the directory refused")
	}
}

// A refused upload is an error quoting the bucket's answer, keeps no copy,
// and a kept cache whose save is refused still leaves staging empty.
func TestSaveRefused(t *testing.T) {
	b, base := newBucket(t)
	b.status = http.StatusForbidden

	s := newStore(t, DefaultMaxBytes)
	src := t.TempDir()
	tree(t, src, map[string]string{"a": "a"})

	wc := &agentrpc.WorkloadCache{Paths: []string{"/a"}, Key: "k", SaveUrl: base + "/caches/ci/k"}

	err := s.Save(t.Context(), wc, src)
	if err == nil || !strings.Contains(err.Error(), "the bucket answered 403 Forbidden: refused by the test") {
		t.Fatalf("Save() = %v, want the refusal quoted", err)
	}

	if entries, _ := os.ReadDir(filepath.Join(s.dir, copiesDir)); len(entries) != 0 {
		t.Errorf("copies holds %d entries, want none", len(entries))
	}

	if err := s.Keep(wc, src); err != nil {
		t.Fatalf("Keep() = %v", err)
	}

	s.Wait()

	if entries, _ := os.ReadDir(s.staging()); len(entries) != 0 {
		t.Errorf("staging holds %d entries, want none", len(entries))
	}
}

// Saving to a URL that does not parse or cannot be reached, or keeping a
// directory that is not there, fails.
func TestSaveFails(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	s := newStore(t, DefaultMaxBytes)
	src := t.TempDir()

	for _, u := range []string{"://nowhere", closed.URL + "/caches/ci/k"} {
		if err := s.Save(t.Context(), &agentrpc.WorkloadCache{SaveUrl: u}, src); err == nil {
			t.Errorf("Save(%q) succeeded, want an error", u)
		}
	}

	err := s.Keep(&agentrpc.WorkloadCache{}, filepath.Join(src, "missing"))
	if err == nil || !strings.Contains(err.Error(), "moving the cache aside") {
		t.Errorf("Keep() = %v, want the move refused", err)
	}
}

// -------------------------------------------------------------------------
// LOCAL COPIES
// -------------------------------------------------------------------------

// Past the limit the least recently used copies go, never the one just kept,
// and a limit of 0 keeps only that one.
func TestKeepEvicts(t *testing.T) {
	tests := map[string]struct {
		max  int64
		kept []string
	}{
		"oldest goes": {max: 25, kept: []string{"b", "c"}},
		"only newest": {max: 0, kept: []string{"c"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, tt.max)
			past := time.Now().Add(-time.Hour)

			for i, name := range []string{"a", "b", "c"} {
				tmp := filepath.Join(s.staging(), name)
				tree(t, s.staging(), map[string]string{name: strings.Repeat("x", 10)})

				local := filepath.Join(s.dir, copiesDir, name)
				if err := s.keep(tmp, local); err != nil {
					t.Fatalf("keep(%s) = %v", name, err)
				}

				// Each copy older than the next, so their order does not rest on the clock's resolution
				at := past.Add(time.Duration(i) * time.Minute)
				_ = os.Chtimes(local, at, at)
			}

			entries, _ := os.ReadDir(filepath.Join(s.dir, copiesDir))

			var kept []string
			for _, e := range entries {
				kept = append(kept, e.Name())
			}

			if strings.Join(kept, ",") != strings.Join(tt.kept, ",") {
				t.Errorf("copies = %v, want %v", kept, tt.kept)
			}
		})
	}
}

// What a save left in staging when the agent stopped is gone once a store
// opens the directory again, and its copies stay.
func TestNewEmptiesStaging(t *testing.T) {
	dir := t.TempDir()
	tree(t, dir, map[string]string{"staging/keep-1/cache/a": "a", "copies/abc": "copy"})

	s, err := New(dir, DefaultMaxBytes, telemetry.Discard())
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if !empty(t, s.staging()) || read(t, filepath.Join(dir, "copies", "abc")) != "copy" {
		t.Error("New() did not empty staging and keep the copies")
	}
}
