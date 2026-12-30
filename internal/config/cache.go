// -------------------------------------------------------------------------------
// Cache
//
// Author: Alex Freidah
//
// Where tasks' caches are kept: an S3-compatible bucket of their own, the key
// the server signs restore and save URLs with, and how long a saved cache is
// kept. Agents and tasks only ever see the signed URLs.
// -------------------------------------------------------------------------------

package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/rest"
)

// The defaults for what a cache block leaves out. us-east-1 is the region
// S3-compatible stores take when they have none of their own.
const (
	DefaultCacheRegion = "us-east-1"
	DefaultCacheMaxAge = 7 * 24 * time.Hour
)

// CacheBlock is the bucket tasks' caches are kept in, which holds nothing
// else, since everything in it older than MaxAge is deleted. Credentials
// gives the secret key for AccessKeyID.
type CacheBlock struct {
	Endpoint    string            `hcl:"endpoint"`
	Bucket      string            `hcl:"bucket"`
	Region      *string           `hcl:"region,optional"`
	AccessKeyID string            `hcl:"access_key_id"`
	Credentials *CredentialsBlock `hcl:"credentials,block"`
	MaxAge      *job.Duration     `hcl:"max_age,optional"`
}

// CacheConfig returns where tasks' caches are kept, nil when the server has no
// cache block, so every task runs without its cache.
func (s *ServerBlock) CacheConfig() *CacheBlock {
	if s == nil {
		return nil
	}

	return s.Cache
}

// SigningRegion is the region URLs are signed for, the default when unset.
func (c *CacheBlock) SigningRegion() string {
	return ptr.DerefOr(c.Region, DefaultCacheRegion)
}

// Age is how long a saved cache is kept, the default when unset.
func (c *CacheBlock) Age() time.Duration {
	return c.MaxAge.StdOr(DefaultCacheMaxAge)
}

// validate reports a cache block no URL could be signed with: an endpoint that
// is not an http or https URL, no bucket or access key ID, no credentials
// block or one naming no single source, and a max_age that keeps nothing.
func (c *CacheBlock) validate() hcl.Diagnostics {
	if c == nil {
		return nil
	}

	const owner = "The cache block"

	var diags hcl.Diagnostics

	if _, ok := rest.HTTPURL(c.Endpoint); !ok {
		diags = append(diags, hclx.Error("Invalid cache endpoint", fmt.Sprintf("%s sets endpoint to %q. "+
			"Write the bucket's S3 URL, such as https://s3.example.com.", owner, c.Endpoint)))
	}

	if strings.TrimSpace(c.Bucket) == "" {
		diags = append(diags, hclx.Error("Missing cache bucket", owner+" names no bucket."))
	}

	if strings.TrimSpace(c.AccessKeyID) == "" {
		diags = append(diags, hclx.Error("Missing cache access key", owner+" names no access_key_id."))
	}

	if c.Credentials == nil {
		diags = append(diags, hclx.Error("Missing cache credentials", owner+" has no credentials block "+
			"giving the secret key for its access_key_id."))
	}

	diags = append(diags, c.Credentials.validate(owner)...)

	return append(diags, positiveDuration(owner, "max_age", c.MaxAge, "how long a saved cache is kept")...)
}
