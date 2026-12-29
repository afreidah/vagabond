// -------------------------------------------------------------------------------
// Cache Validation Tests
//
// Author: Alex Freidah
//
// Covers the rules for a task's cache block: a key, no empty restore key, at
// least one absolute, clean path, none overlapping another, and no cache on a
// service.
// -------------------------------------------------------------------------------

package jobspec

import (
	"slices"
	"strings"
	"testing"
)

// A cache block decodes with its key, restore keys and paths, the key holding
// its meta reference as text at register and the value given at dispatch.
func TestParse_Cache(t *testing.T) {
	src := strings.Replace(parameterizedJob, `source {`, `cache {
      key          = "go-${meta.version}"
      restore_keys = ["go-"]
      paths        = ["/go/pkg/mod", "/root/.cache/go-build"]
    }

    source {`, 1)

	decl, diags := Declared("test.vagabond.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Declared() = %s", diags.Error())
	}

	tests := map[string]struct {
		meta map[string]string
		key  string
	}{
		"register": {meta: decl.References(), key: "go-${meta.version}"},
		"dispatch": {meta: map[string]string{"version": "1.2"}, key: "go-1.2"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			parsed, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(src), Meta: tt.meta})
			if diags.HasErrors() {
				t.Fatalf("Parse() = %s", diags.Error())
			}

			c := parsed.Spec.Jobs[0].Tasks[0].Cache
			if c == nil || c.Key != tt.key || !slices.Equal(c.RestoreKeys, []string{"go-"}) ||
				!slices.Equal(c.Paths, []string{"/go/pkg/mod", "/root/.cache/go-build"}) {
				t.Errorf("Cache = %+v, want key %q and the rest as written", c, tt.key)
			}
		})
	}
}

// Each rule refuses what it should and names it, and a block that keeps them
// all validates.
func TestValidate_Cache(t *testing.T) {
	tests := map[string]struct {
		body string
		want []string
	}{
		"clean": {
			body: `cache {
      key          = "go"
      restore_keys = ["go-"]
      paths        = ["/go/pkg/mod", "/go/pkg/modcache"]
    }`,
		},
		"empty key": {
			body: `cache {
      key   = " "
      paths = ["/go/pkg/mod"]
    }`,
			want: []string{"Empty cache key", `key = "go-${meta.repo}"`},
		},
		"empty restore key": {
			body: `cache {
      key          = "go"
      restore_keys = ["go-", ""]
      paths        = ["/go/pkg/mod"]
    }`,
			want: []string{"Empty cache restore key", "any cache in the namespace"},
		},
		"no paths": {
			body: `cache {
      key   = "go"
      paths = []
    }`,
			want: []string{"Cache without paths"},
		},
		"relative path": {
			body: `cache {
      key   = "go"
      paths = ["go/pkg/mod"]
    }`,
			want: []string{"Invalid cache path", `"go/pkg/mod"`},
		},
		"unclean path": {
			body: `cache {
      key   = "go"
      paths = ["/go/../etc"]
    }`,
			want: []string{"Invalid cache path", `"/go/../etc"`},
		},
		"root": {
			body: `cache {
      key   = "go"
      paths = ["/"]
    }`,
			want: []string{"Invalid cache path", `"/"`},
		},
		"same path twice": {
			body: `cache {
      key   = "go"
      paths = ["/go", "/go"]
    }`,
			want: []string{"Overlapping cache paths", `"/go" and "/go"`},
		},
		"one inside another": {
			body: `cache {
      key   = "go"
      paths = ["/go/pkg/mod", "/go"]
    }`,
			want: []string{"Overlapping cache paths", `"/go/pkg/mod" and "/go"`},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			messages := validate(t, withTask(tt.body), nil)

			switch {
			case tt.want == nil && len(messages) > 0:
				t.Errorf("validate() = %v, want nothing", messages)
			case tt.want != nil && !mentions(messages, tt.want...):
				t.Errorf("validate() = %v, want one mentioning %q", messages, tt.want)
			}
		})
	}
}

// A service's instances never exit zero, so a cache on one is refused.
func TestValidate_CacheOnAService(t *testing.T) {
	src := serviceWith(`service {
      port = 8080
    }
    cache {
      key   = "web"
      paths = ["/data"]
    }`)

	if messages := validate(t, src, nil); !mentions(messages, "Cache on a service") {
		t.Errorf("validate() = %v, want a cache on a service refused", messages)
	}
}
