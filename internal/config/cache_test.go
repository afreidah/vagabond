// -------------------------------------------------------------------------------
// Cache Tests
//
// Author: Alex Freidah
//
// Covers the server's cache block: none means no caches, what it leaves out
// takes the defaults, and a block no URL could be signed with is refused by
// name.
// -------------------------------------------------------------------------------

package config

import (
	"strings"
	"testing"
	"time"
)

// cacheServer is a server block holding a cache block with body after a
// working bucket, key and credentials.
func cacheServer(body string) string {
	return `server {
  cache {
    endpoint      = "http://s3.example.com:9000"
    bucket        = "caches"
    access_key_id = "vagabond"
    credentials { env = "CACHE_SECRET" }
    ` + body + `
  }
}
`
}

// No server or cache block means no caches, an unset region and max_age take
// the defaults, and set ones are kept.
func TestServerCache(t *testing.T) {
	t.Parallel()

	if got := load(t, `provider "p" { type = "fake-container" }`).Server.CacheConfig(); got != nil {
		t.Errorf("no server block: CacheConfig() = %+v, want nil", got)
	}

	if got := load(t, `server {}`).Server.CacheConfig(); got != nil {
		t.Errorf("no cache block: CacheConfig() = %+v, want nil", got)
	}

	cache := load(t, cacheServer("")).Server.CacheConfig()
	if cache == nil || cache.SigningRegion() != DefaultCacheRegion || cache.Age() != DefaultCacheMaxAge {
		t.Fatalf("CacheConfig() = %+v, want the default region and max_age", cache)
	}

	set := load(t, cacheServer(`region  = "eu-west-1"
    max_age = "48h"`)).Server.CacheConfig()
	if set.SigningRegion() != "eu-west-1" || set.Age() != 48*time.Hour {
		t.Errorf("SigningRegion() = %q, Age() = %s, want eu-west-1 and 48h", set.SigningRegion(), set.Age())
	}
}

// Each piece a signed URL needs is refused by name when missing or unusable.
func TestServerCacheRefusals(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		src  string
		want string
	}{
		"endpoint not a URL": {
			src:  strings.Replace(cacheServer(""), "http://s3.example.com:9000", "s3.example.com", 1),
			want: "Invalid cache endpoint",
		},
		"empty bucket": {
			src:  strings.Replace(cacheServer(""), `"caches"`, `" "`, 1),
			want: "Missing cache bucket",
		},
		"empty access key": {
			src:  strings.Replace(cacheServer(""), `"vagabond"`, `""`, 1),
			want: "Missing cache access key",
		},
		"no credentials": {
			src:  strings.Replace(cacheServer(""), `credentials { env = "CACHE_SECRET" }`, "", 1),
			want: "Missing cache credentials",
		},
		"credentials naming nothing": {
			src:  strings.Replace(cacheServer(""), `credentials { env = "CACHE_SECRET" }`, "credentials {}", 1),
			want: "Missing credential source",
		},
		"max_age keeping nothing": {
			src:  cacheServer(`max_age = "0s"`),
			want: "Invalid max_age",
		},
		"max_age not a duration": {
			src:  cacheServer(`max_age = "a week"`),
			want: "Invalid max_age",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := loadErr(t, tt.src); !strings.Contains(got, tt.want) {
				t.Errorf("diagnostics = %s, want %q", got, tt.want)
			}
		})
	}
}
