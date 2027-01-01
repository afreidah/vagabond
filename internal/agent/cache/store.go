// -------------------------------------------------------------------------------
// Local Cache Store
//
// Author: Alex Freidah
//
// Restores a workload's cache into a directory per path before it starts, and
// packs and uploads those directories after it exits zero. Every archive
// downloaded or saved is kept as a local copy named for the object it is, so
// the next workload on the node restoring it skips the download, and the
// least recently used copies go once they pass the store's limit. Temporary
// files live in a staging directory, emptied at every start.
// -------------------------------------------------------------------------------

package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/go-slug"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/rest"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// The directories under the store's: local copies, and temporary files.
const (
	copiesDir  = "copies"
	stagingDir = "staging"
)

// saveTimeout bounds a save made after its workload is released.
const saveTimeout = 30 * time.Minute

// DefaultMaxBytes is how much of its local copies a node keeps by default.
const DefaultMaxBytes int64 = 5 << 30

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Store is a node's local copies of caches, at most maxBytes of them. mu is
// held while a copy is added and the oldest removed, and saving counts the
// saves still running.
type Store struct {
	dir      string
	maxBytes int64
	client   *http.Client
	tel      *telemetry.Telemetry
	mu       sync.Mutex
	saving   sync.WaitGroup
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New is a store under dir keeping at most maxBytes of local copies. What a
// save left in staging when the agent stopped is removed, since the workload
// it came from is gone.
func New(dir string, maxBytes int64, tel *telemetry.Telemetry) (*Store, error) {
	if err := os.RemoveAll(filepath.Join(dir, stagingDir)); err != nil {
		return nil, fmt.Errorf("emptying the cache staging directory: %w", err)
	}

	for _, sub := range []string{copiesDir, stagingDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("creating the cache %s directory: %w", sub, err)
		}
	}

	return &Store{dir: dir, maxBytes: maxBytes, client: &http.Client{}, tel: tel.Named("cache")}, nil
}

// -------------------------------------------------------------------------
// RESTORING
// -------------------------------------------------------------------------

// Restore fills dst with the cache wc restores, a directory per path at dst
// and the path, everything owned by uid and gid. A restore that fails is
// logged and the directories start empty; only failing to make or own them is
// an error.
func (s *Store) Restore(ctx context.Context, wc *agentrpc.WorkloadCache, dst string, uid, gid int) error {
	if wc.GetRestoreUrl() != "" {
		if err := s.restore(ctx, wc, dst); err != nil {
			s.tel.WarnContext(ctx, "restoring cache failed, the workload starts without it",
				"cache_key", wc.GetRestored(), "error", err)
		} else {
			s.tel.InfoContext(ctx, "restored cache", "cache_key", wc.GetRestored())
		}
	}

	for _, p := range wc.GetPaths() {
		if err := os.MkdirAll(filepath.Join(dst, p), 0o755); err != nil {
			return fmt.Errorf("creating cache directory %s: %w", p, err)
		}
	}

	if err := own(dst, uid, gid); err != nil {
		return fmt.Errorf("giving the cache to the workload: %w", err)
	}

	return nil
}

// own gives everything under dir to uid and gid, through a root opened on dir,
// so no link a workload left can lead the walk or a change of owner outside it.
func own(dir string, uid, gid int) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}

	defer func() { _ = root.Close() }()

	// Lchown, so a link the workload left points where it did rather than being followed
	return fs.WalkDir(root.FS(), ".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		return root.Lchown(path, uid, gid)
	})
}

// restore unpacks the archive wc restores into a scratch directory, then
// moves each of wc's paths it holds into dst, so a cache saved with other
// paths brings only what this workload keeps.
func (s *Store) restore(ctx context.Context, wc *agentrpc.WorkloadCache, dst string) error {
	archive, err := s.fetch(ctx, wc.GetRestoreUrl())
	if err != nil {
		return err
	}

	scratch, err := os.MkdirTemp(s.staging(), "restore-*")
	if err != nil {
		return err
	}

	defer func() { _ = os.RemoveAll(scratch) }()

	if err := unpack(archive, scratch); err != nil {
		return err
	}

	for _, p := range wc.GetPaths() {
		from, to := filepath.Join(scratch, p), filepath.Join(dst, p)

		if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}

		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("moving %s into place: %w", p, err)
		}
	}

	return nil
}

// fetch is the path of the local copy of the object u names, downloaded and
// kept first when the node has none. Reading a copy marks it recently used.
func (s *Store) fetch(ctx context.Context, u string) (string, error) {
	local, err := s.local(u)
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(local); err == nil {
		now := time.Now()

		return local, os.Chtimes(local, now, now)
	}

	tmp, err := os.CreateTemp(s.staging(), "download-*")
	if err != nil {
		return "", err
	}

	defer func() { _ = os.Remove(tmp.Name()) }()

	err = s.download(ctx, u, tmp)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return "", err
	}

	return local, s.keep(tmp.Name(), local)
}

// download writes the object u names to w.
func (s *Store) download(ctx context.Context, u string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("downloading the cache: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return refused("downloading", resp)
	}

	if _, err := io.Copy(w, resp.Body); err != nil {
		return fmt.Errorf("downloading the cache: %w", err)
	}

	return nil
}

// -------------------------------------------------------------------------
// SAVING
// -------------------------------------------------------------------------

// Keep saves the directories src holds in the background, after moving them
// out of the workload's way so it can be deleted at once. A save that fails
// is logged; the next run starts from an older cache or none.
func (s *Store) Keep(wc *agentrpc.WorkloadCache, src string) error {
	staged, err := os.MkdirTemp(s.staging(), "keep-*")
	if err != nil {
		return err
	}

	dir := filepath.Join(staged, "cache")

	if err := os.Rename(src, dir); err != nil {
		_ = os.RemoveAll(staged)

		return fmt.Errorf("moving the cache aside to save it: %w", err)
	}

	s.saving.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
		defer cancel()

		defer func() { _ = os.RemoveAll(staged) }()

		if err := s.Save(ctx, wc, dir); err != nil {
			s.tel.WarnContext(ctx, "saving cache failed", "cache_key", wc.GetKey(), "error", err)

			return
		}

		s.tel.InfoContext(ctx, "saved cache", "cache_key", wc.GetKey())
	})

	return nil
}

// Save packs src, uploads the archive to wc's save URL, and keeps it as the
// local copy of the object it was saved as.
func (s *Store) Save(ctx context.Context, wc *agentrpc.WorkloadCache, src string) error {
	local, err := s.local(wc.GetSaveUrl())
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(s.staging(), "save-*")
	if err != nil {
		return err
	}

	defer func() { _ = os.Remove(tmp.Name()) }()

	err = s.upload(ctx, wc.GetSaveUrl(), src, tmp)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return err
	}

	return s.keep(tmp.Name(), local)
}

// upload packs src into archive and puts it at u, with its length, which a
// presigned PUT needs. archive stays open for the caller to close.
func (s *Store) upload(ctx context.Context, u, src string, archive *os.File) error {
	packer, err := slug.NewPacker()
	if err != nil {
		return err
	}

	if _, err := packer.Pack(src, archive); err != nil {
		return fmt.Errorf("packing the cache: %w", err)
	}

	size, err := archive.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}

	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}

	// The transport closes what it sends, and the archive is its caller's to close
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, io.NopCloser(archive))
	if err != nil {
		return err
	}

	req.ContentLength = size

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("uploading the cache: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return refused("uploading", resp)
	}

	return nil
}

// Wait returns once every save Keep started has ended.
func (s *Store) Wait() {
	s.saving.Wait()
}

// -------------------------------------------------------------------------
// LOCAL COPIES
// -------------------------------------------------------------------------

// keep moves tmp into place as local, then removes the least recently used
// copies until the rest fit the limit, never local itself, which its caller
// is about to read.
func (s *Store) keep(tmp, local string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Rename(tmp, local); err != nil {
		return fmt.Errorf("keeping the local copy: %w", err)
	}

	entries, err := os.ReadDir(filepath.Join(s.dir, copiesDir))
	if err != nil {
		return err
	}

	var (
		copies []fs.FileInfo
		total  int64
	)

	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}

		copies = append(copies, info)
		total += info.Size()
	}

	slices.SortFunc(copies, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })

	// Oldest first, until what is left fits
	for _, c := range copies {
		path := filepath.Join(s.dir, copiesDir, c.Name())
		if total <= s.maxBytes || path == local {
			continue
		}

		if err := os.Remove(path); err == nil {
			total -= c.Size()
		}
	}

	return nil
}

// local is where the copy of the object a presigned URL names is kept, named
// for its host and path, which say which object it is in which namespace.
func (s *Store) local(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("cache URL does not parse: %w", err)
	}

	sum := sha256.Sum256([]byte(u.Host + u.EscapedPath()))

	return filepath.Join(s.dir, copiesDir, hex.EncodeToString(sum[:])), nil
}

// staging is where temporary files are written.
func (s *Store) staging() string {
	return filepath.Join(s.dir, stagingDir)
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// unpack extracts the archive at path into dst, which refuses any entry that
// would land outside it.
func unpack(path, dst string) error {
	f, err := os.Open(path) //nolint:gosec // a copy this store named
	if err != nil {
		return err
	}

	defer func() { _ = f.Close() }()

	if err := slug.Unpack(f, dst); err != nil {
		return fmt.Errorf("unpacking the cache: %w", err)
	}

	return nil
}

// refused is the error for a bucket that answered doing with resp's status,
// quoting a little of its body.
func refused(doing string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))

	return fmt.Errorf("%s the cache: the bucket answered %s: %s", doing, resp.Status, rest.Excerpt(body))
}
