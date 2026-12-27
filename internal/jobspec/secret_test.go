// -------------------------------------------------------------------------------
// Secret Validation Tests
//
// Author: Alex Freidah
//
// Covers the rules for secret blocks, and what a task's config and env read
// before anything is fetched: each reference as its own text, an index for a
// key with a dot, and a refusal for a secret the task never declared or one
// read in the image.
// -------------------------------------------------------------------------------

package jobspec

import (
	"slices"
	"strings"
	"testing"
)

// secretJob is a job whose task reads secret db in its config and env, with
// body added to the task.
func secretJob(body, config string) string {
	return `
job "example" {
  task "api" {
    driver = "container"
    vault {}
    secret "db" {
      provider = "vault"
      path     = "kv/api/db"
    }
` + body + `
    config {
      image = "alpine:latest"
` + config + `
    }
    env {
      DB_PASSWORD = "${secret.db.password}"
    }
  }
}
`
}

// Before a submit, each reference reads as its own text: an attribute as
// secret.db.password, a key with a dot as an index, inside a longer string
// too.
func TestParse_SecretReferences(t *testing.T) {
	parsed, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(secretJob("",
		`args = ["--tls", "${secret.db["tls.crt"]}", "--user=${secret.db.user}"]`))})
	if diags.HasErrors() {
		t.Fatalf("Parse() = %s", diags.Error())
	}

	task := &parsed.Spec.Jobs[0].Tasks[0]

	env, envDiags := task.Environment()
	if envDiags.HasErrors() || env["DB_PASSWORD"] != "${secret.db.password}" {
		t.Errorf("DB_PASSWORD = %q, %s; want its own reference", env["DB_PASSWORD"], envDiags.Error())
	}

	args, _ := task.ConfigStrings("args")
	if want := []string{"--tls", `${secret.db["tls.crt"]}`, "--user=${secret.db.user}"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
}

// A reference to a secret the task never declared fails at its line, and so
// does one in a task with no secrets at all.
func TestParse_UndeclaredSecret(t *testing.T) {
	tests := map[string]struct {
		src  string
		want string
	}{
		"another name": {
			src:  secretJob("", `args = ["${secret.other.password}"]`),
			want: "Unsupported attribute",
		},
		"no secrets": {
			src:  withTask(`env { A = "${secret.db.password}" }`),
			want: "Unknown variable",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(tt.src)})
			if !diags.HasErrors() || !strings.Contains(diags.Error(), tt.want) {
				t.Errorf("Parse() = %v, want %q", diags, tt.want)
			}
		})
	}
}

// A secret needs a name a reference can read, a provider, a path, and the
// settings its provider takes: a vault block and a KV version Vagabond knows
// for Vault, an env block reading only earlier secrets for a plugin. Two may
// not share a name, and the image may not read one.
func TestValidate_Secrets(t *testing.T) {
	tests := map[string]struct {
		src  string
		want []string
	}{
		"read in config and env": {
			src: secretJob(`
    secret "certs" {
      provider = "vault"
      path     = "kv/api/certs"
      config {
        engine = "kv_v2"
      }
    }`, `args = ["${secret.certs.ca}"]`),
		},
		"two with one name": {
			src: secretJob(`
    secret "db" {
      provider = "vault"
      path     = "kv/api/other"
    }`, ""),
			want: []string{"Duplicate secret name", `"db"`},
		},
		"name starting with a digit": {
			src: withTask(`vault {}
    secret "1db" {
      provider = "vault"
      path     = "kv/x"
    }`),
			want: []string{"Invalid secret name", `"1db"`},
		},
		"plugin provider": {
			src: withTask(`secret "db" {
      provider = "store"
      path     = "ci/db"
      env {
        REGION = "us-east"
      }
    }`),
		},
		"no provider": {
			src: withTask(`secret "db" {
      provider = ""
      path     = "ci/db"
    }`),
			want: []string{"Secret without a provider", `"db"`},
		},
		"env on a vault secret": {
			src: withTask(`vault {}
    secret "db" {
      provider = "vault"
      path     = "kv/x"
      env {
        REGION = "us-east"
      }
    }`),
			want: []string{"Env block on a vault secret", `"db"`},
		},
		"config on a plugin secret": {
			src: withTask(`secret "db" {
      provider = "store"
      path     = "ci/db"
      config {
        engine = "kv_v2"
      }
    }`),
			want: []string{"Config block on a plugin secret", `"store"`},
		},
		"env reading an earlier secret": {
			src: withTask(`secret "registry" {
      provider = "store"
      path     = "ci/registry"
    }
    secret "mirror" {
      provider = "store"
      path     = "ci/mirror"
      env {
        LOGIN = "${secret.registry.token}"
      }
    }`),
		},
		"env reading a later secret": {
			src: withTask(`secret "mirror" {
      provider = "store"
      path     = "ci/mirror"
      env {
        LOGIN = "${secret.registry.token}"
      }
    }
    secret "registry" {
      provider = "store"
      path     = "ci/registry"
    }`),
			want: []string{"Secret reads a later secret", `"registry"`},
		},
		"env reading itself": {
			src: withTask(`secret "mirror" {
      provider = "store"
      path     = "ci/mirror"
      env {
        LOGIN = "${secret.mirror.token}"
      }
    }`),
			want: []string{"Secret reads a later secret", `"mirror"`},
		},
		"no vault block": {
			src: withTask(`secret "db" {
      provider = "vault"
      path     = "kv/x"
    }`),
			want: []string{"Secret without a vault block", "Add a vault block"},
		},
		"empty path": {
			src: withTask(`vault {}
    secret "db" {
      provider = "vault"
      path     = "/"
    }`),
			want: []string{"Secret without a path", `"db"`},
		},
		"unknown engine": {
			src: withTask(`vault {}
    secret "db" {
      provider = "vault"
      path     = "kv/x"
      config {
        engine = "kv3"
      }
    }`),
			want: []string{"Invalid secret engine", `"kv3"`},
		},
		"image reading a secret": {
			src:  strings.Replace(secretJob("", ""), `"alpine:latest"`, `"alpine:${secret.db.tag}"`, 1),
			want: []string{"Secret in image", "before any secret is fetched"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			messages := validate(t, tt.src, nil)

			switch {
			case tt.want == nil && len(messages) > 0:
				t.Errorf("validate() = %v, want nothing", messages)
			case tt.want != nil && !mentions(messages, tt.want...):
				t.Errorf("validate() = %v, want one mentioning %q", messages, tt.want)
			}
		})
	}
}
