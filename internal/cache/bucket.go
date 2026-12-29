// -------------------------------------------------------------------------------
// Cache Bucket
//
// Author: Alex Freidah
//
// Where tasks' caches are kept, and the presigned URLs that read and write
// them. A key saved once is never written again, so a run whose key exists
// only restores it, and one whose key does not restores the newest cache
// under a restore key and saves its own. Keys are escaped byte by byte into
// object names under their namespace, which keeps a restore key's prefix a
// prefix of every name it matches.
// -------------------------------------------------------------------------------

package cache

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/rest"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// maxExpiry is the longest a presigned URL stays valid, SigV4's limit.
const maxExpiry = 7 * 24 * time.Hour

// saveMargin is how long past a task's timeout its URLs stay valid, for the
// run's end to be noticed and its cache packed and uploaded.
const saveMargin = time.Hour

// peer is the service the bucket's spans name as the one called.
const peer = "s3"

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Bucket is where tasks' caches are kept, and how long one is kept after it
// is saved.
type Bucket struct {
	client *minio.Client
	bucket string
	maxAge time.Duration
	tel    *telemetry.Telemetry
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New is the bucket cfg names, signed for with secret, the secret key of its
// access key ID. Nothing is sent until the first call.
func New(cfg *config.CacheBlock, secret string, tel *telemetry.Telemetry) (*Bucket, error) {
	u, ok := rest.HTTPURL(cfg.Endpoint)
	if !ok {
		return nil, fmt.Errorf("cache endpoint %q is not an http or https URL", cfg.Endpoint)
	}

	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKeyID, secret, ""),
		Secure:       u.Scheme == "https",
		Region:       cfg.SigningRegion(),
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("cache endpoint %q: %w", cfg.Endpoint, err)
	}

	return &Bucket{client: client, bucket: cfg.Bucket, maxAge: cfg.Age(), tel: tel.Named("cache")}, nil
}

// -------------------------------------------------------------------------
// RESOLVING
// -------------------------------------------------------------------------

// Resolve is how one submission in namespace restores and saves cache c, for
// a task that runs at most timeout, zero for no limit. A saved key is
// restored and not saved again; otherwise the newest cache under the first
// restore key matching any is restored, and the key is saved.
func (b *Bucket) Resolve(
	ctx context.Context, namespace string, c *job.Cache, timeout time.Duration,
) (*job.CacheTransfer, error) {
	op := telemetry.Op{Name: "cache.resolve", Peer: peer}

	return telemetry.Run(ctx, b.tel, op, func(ctx context.Context) (*job.CacheTransfer, error) {
		out := &job.CacheTransfer{Paths: c.Paths, Key: c.Key}
		expiry := expiryFor(timeout)

		saved, err := b.saved(ctx, namespace, c.Key)
		if err != nil {
			return nil, err
		}

		// A key not saved yet restores what it can and is saved once the run succeeds
		if saved {
			out.Restored = c.Key
		} else {
			if out.Restored, err = b.newest(ctx, namespace, c.RestoreKeys); err != nil {
				return nil, err
			}

			save, err := b.client.PresignedPutObject(ctx, b.bucket, object(namespace, c.Key), expiry)
			if err != nil {
				return nil, fmt.Errorf("signing the save of cache %q: %w", c.Key, err)
			}

			out.SaveURL = save.String()
		}

		if out.Restored != "" {
			restore, err := b.client.PresignedGetObject(ctx, b.bucket, object(namespace, out.Restored), expiry, nil)
			if err != nil {
				return nil, fmt.Errorf("signing the restore of cache %q: %w", out.Restored, err)
			}

			out.RestoreURL = restore.String()
		}

		return out, nil
	})
}

// saved reports whether a cache is kept under key in namespace.
func (b *Bucket) saved(ctx context.Context, namespace, key string) (bool, error) {
	_, err := b.client.StatObject(ctx, b.bucket, object(namespace, key), minio.StatObjectOptions{})

	switch {
	case err == nil:
		return true, nil
	case minio.ToErrorResponse(err).Code == minio.NoSuchKey:
		return false, nil
	default:
		return false, fmt.Errorf("looking up cache %q: %w", key, err)
	}
}

// newest is the key of the newest cache in namespace under the first of
// prefixes that any is under, empty when none is.
func (b *Bucket) newest(ctx context.Context, namespace string, prefixes []string) (string, error) {
	for _, prefix := range prefixes {
		var newest minio.ObjectInfo

		opts := minio.ListObjectsOptions{Prefix: object(namespace, prefix), Recursive: true}

		for obj := range b.client.ListObjects(ctx, b.bucket, opts) {
			if obj.Err != nil {
				return "", fmt.Errorf("listing caches under %q: %w", prefix, obj.Err)
			}

			if obj.LastModified.After(newest.LastModified) {
				newest = obj
			}
		}

		if newest.Key != "" {
			return keyOf(namespace, newest.Key)
		}
	}

	return "", nil
}

// -------------------------------------------------------------------------
// PRUNING
// -------------------------------------------------------------------------

// Prune deletes every cache saved longer than the bucket's max age before
// now, returning how many it deleted. One that fails to delete is reported
// and the rest still go.
func (b *Bucket) Prune(ctx context.Context, now time.Time) (int, error) {
	op := telemetry.Op{Name: "cache.prune", Peer: peer}

	return telemetry.Run(ctx, b.tel, op, func(ctx context.Context) (int, error) {
		var (
			deleted int
			errs    []error
		)

		for obj := range b.client.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Recursive: true}) {
			if obj.Err != nil {
				return deleted, errors.Join(append(errs, fmt.Errorf("listing caches: %w", obj.Err))...)
			}

			if now.Sub(obj.LastModified) <= b.maxAge {
				continue
			}

			if err := b.client.RemoveObject(ctx, b.bucket, obj.Key, minio.RemoveObjectOptions{}); err != nil {
				errs = append(errs, fmt.Errorf("deleting cache %s: %w", obj.Key, err))

				continue
			}

			deleted++
		}

		return deleted, errors.Join(errs...)
	})
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// expiryFor is how long a submission's URLs stay valid: its timeout and the
// margin for saving, or SigV4's limit for a task with no timeout or a longer
// one.
func expiryFor(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return maxExpiry
	}

	return min(timeout+saveMargin, maxExpiry)
}

// object is the name key is kept under in namespace.
func object(namespace, key string) string {
	return escape(namespace) + "/" + escape(key)
}

// keyOf is the key kept under name in namespace, which object made.
func keyOf(namespace, name string) (string, error) {
	key, err := url.PathUnescape(strings.TrimPrefix(name, escape(namespace)+"/"))
	if err != nil {
		return "", fmt.Errorf("cache %q was not named by Vagabond: %w", name, err)
	}

	return key, nil
}

// escape keeps letters, digits, '-' and '_' and writes every other byte as
// %XX, so no key reads as a path and a prefix stays a prefix once escaped.
func escape(s string) string {
	var b strings.Builder

	for i := range len(s) {
		c := s[i]

		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '_':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}

	return b.String()
}
