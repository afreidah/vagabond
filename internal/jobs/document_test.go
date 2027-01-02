// -------------------------------------------------------------------------------
// Job Document Tests
//
// Author: Alex Freidah
//
// Covers a loaded job's JSON form: that a document loads back as the job it
// came from, for the parser's fixture, the examples and jobs using what those
// leave out; what the JSON holds; and what a changed document is refused for.
// -------------------------------------------------------------------------------

package jobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobspec"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// buildJob takes a secret key, reads metadata in config and env, and runs two
// tasks in order.
const buildJob = `
job "build" {
  meta {
    team = "ci"
  }

  parameterized {
    meta "token" {
      secret = true
    }
  }

  task "compile" {
    driver = "container"

    config {
      image = "golang:${meta.team}"
      args  = ["build", "${meta.token}"]
    }

    env {
      TEAM = "${meta.team}"
    }

    resources {
      cpu = 500
    }
  }

  task "upload" {
    driver = "container"

    config {
      image = "alpine:3"
    }
  }
}
`

// periodicJob has a schedule and a task with no config, which neither the
// fixture nor the examples have.
const periodicJob = `
job "nightly" {
  periodic {
    crons            = ["0 3 * * *", "30 4 * * 1"]
    time_zone        = "Europe/Berlin"
    prohibit_overlap = true
    enabled          = false
  }

  task "scan" {
    driver = "worker"
  }
}
`

// deployJob has vault, a secret read in config and env, a plugin secret whose
// env reads metadata and the first secret, templates whose text HCL would read
// as interpolation, an optional key, and config values of every JSON type.
const deployJob = `
job "deploy" {
  meta {
    team = "ops"
  }

  parameterized {
    meta "token" {
      secret = true
    }

    meta "region" {
      optional = true
    }
  }

  task "apply" {
    driver = "container"

    config {
      image   = "registry.example.com/tool:${meta.team}"
      args    = ["--token", "${meta.token}", "--home", "$${HOME}", "--ca=${secret.db["tls.ca"]}"]
      dsn     = "postgres://${secret.db.user}@db"
      workers = 4
      ratio   = 0.5
      debug   = true
      labels  = { tier = "web", count = 2 }
      entry   = null
    }

    env {
      TOKEN       = "${meta.token}"
      PATH_HINT   = "$${PATH}:/opt/bin"
      DB_PASSWORD = "${secret.db.password}"
    }

    vault {
      role = "deployer"
    }

    secret "db" {
      provider = "vault"
      path     = "kv/deploy/db"
    }

    secret "mirror" {
      provider = "store"
      path     = "ci/mirror"

      env {
        TEAM  = "${meta.team}"
        LOGIN = "${secret.db.user}"
      }
    }

    template {
      data        = "{{ with secret \"kv/app\" }}{{ .Data.key }}{{ end }} %%{ kept } $${kept}"
      destination = "secrets/app.env"
      perms       = "0600"
    }

    template {
      data = "LEVEL=debug\n"
      env  = true
    }
  }
}
`

// token is the secret every fixture taking one is given.
var token = map[string]string{"token": "s3cret"}

// loaded loads source with meta as a dispatch would, failing the test on any
// error.
func loaded(t *testing.T, source string, meta map[string]string) *job.Job {
	t.Helper()

	parsed, diags := Load("test", []byte(source), jobspec.Input{Meta: meta})
	if diags.HasErrors() {
		t.Fatalf("loading the job: %s", diags.Error())
	}

	return &parsed.Spec.Jobs[0]
}

// encoded is j's document as JSON, failing the test when it does not encode.
func encoded(t *testing.T, j *job.Job) []byte {
	t.Helper()

	d, diags := DocumentOf(j)
	if diags.HasErrors() {
		t.Fatalf("encoding the job: %s", diags.Error())
	}

	out, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshalling the document: %v", err)
	}

	return out
}

// decoded reads a document back from its JSON, as one sent and returned would
// be.
func decoded(t *testing.T, raw []byte) *Document {
	t.Helper()

	var d Document
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("unmarshalling the document: %v", err)
	}

	return &d
}

// file reads a job file from the repository, relative to this package.
func file(t *testing.T, path ...string) string {
	t.Helper()

	src, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatalf("reading %s: %v", filepath.Join(path...), err)
	}

	return string(src)
}

// -------------------------------------------------------------------------
// ROUND TRIP
// -------------------------------------------------------------------------

// A document loads back as the job it came from: the reloaded job encodes to
// the same JSON.
func TestDocument_RoundTrip(t *testing.T) {
	version := map[string]string{"version": "v1.4.2"}

	cases := map[string]struct {
		source string
		meta   map[string]string
	}{
		"fixture":     {file(t, "..", "jobspec", "testdata", "complete.vagabond.hcl"), version},
		"go-test":     {file(t, "..", "..", "examples", "go-test.vagabond.hcl"), version},
		"web-service": {file(t, "..", "..", "examples", "web-service.vagabond.hcl"), nil},
		"periodic":    {periodicJob, nil},
		"deploy":      {deployJob, token},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			first := encoded(t, loaded(t, tc.source, tc.meta))

			parsed, diags := decoded(t, first).Load("document")
			if diags.HasErrors() {
				t.Fatalf("loading the document: %s", diags.Error())
			}

			if diff := cmp.Diff(string(first), string(encoded(t, &parsed.Spec.Jobs[0]))); diff != "" {
				t.Errorf("the reloaded job encodes differently (-first +second):\n%s", diff)
			}
		})
	}
}

// A reloaded job keeps what no field of the document shows: which metadata is
// secret, and what the tasks see as their environment.
func TestDocument_ReloadedJobKeepsSecrets(t *testing.T) {
	parsed, diags := decoded(t, encoded(t, loaded(t, buildJob, token))).Load("document")
	if diags.HasErrors() {
		t.Fatalf("loading the document: %s", diags.Error())
	}

	j := &parsed.Spec.Jobs[0]

	if got := j.Metadata()["token"]; got != job.Redacted {
		t.Errorf("token in the kept metadata = %q, want %q", got, job.Redacted)
	}

	env, envDiags := j.Tasks[0].Environment()
	if envDiags.HasErrors() {
		t.Fatalf("reading the environment: %s", envDiags.Error())
	}

	if env["TEAM"] != "ci" || env["VAGABOND_META_TOKEN"] != "s3cret" {
		t.Errorf("environment = %v, want TEAM=ci and VAGABOND_META_TOKEN=s3cret", env)
	}
}

// A document holds each secret as its own reference, in a plugin secret's env
// too, and the reloaded job reads the values once a submit fills them in, a
// key with a dot included.
func TestDocument_KeepsSecretReferences(t *testing.T) {
	raw := encoded(t, loaded(t, deployJob, token))
	for _, want := range []string{`"DB_PASSWORD":"${secret.db.password}"`, `"env":{"LOGIN":"${secret.db.user}","TEAM":"ops"}`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("document = %s, want %s", raw, want)
		}
	}

	parsed, diags := decoded(t, raw).Load("document")
	if diags.HasErrors() {
		t.Fatalf("loading the document: %s", diags.Error())
	}

	task := parsed.Spec.Jobs[0].Tasks[0].WithRendered(job.Rendered{Secrets: map[string]cty.Value{
		"db": cty.ObjectVal(map[string]cty.Value{
			"user": cty.StringVal("deployer"), "password": cty.StringVal("hunter22"), "tls.ca": cty.StringVal("PEM"),
		}),
	}})

	env, envDiags := task.Environment()
	dsn, _ := task.ConfigString("dsn")
	args, _ := task.ConfigStrings("args")

	if envDiags.HasErrors() || env["DB_PASSWORD"] != "hunter22" || dsn != "postgres://deployer@db" ||
		args[len(args)-1] != "--ca=PEM" {
		t.Errorf("DB_PASSWORD = %q, dsn = %q, args = %q, %s; want the fetched values", env["DB_PASSWORD"], dsn, args,
			envDiags.Error())
	}

	if sent, diags := task.Secrets[1].Env.Attributes(task.Vars); diags.HasErrors() || sent["LOGIN"] != "deployer" {
		t.Errorf("mirror env = %v, %s; want LOGIN the fetched user", sent, diags.Error())
	}
}

// -------------------------------------------------------------------------
// SHAPE
// -------------------------------------------------------------------------

// The document uses the job file's names, evaluates config and env with the
// metadata filled in, holds the resolved metadata with the secret key marked,
// and lists the tasks in file order.
func TestDocument_Shape(t *testing.T) {
	want := `{"name":"build",` +
		`"parameterized":{"meta":[{"name":"token","secret":true}]},` +
		`"meta":{"team":"ci","token":"s3cret"},` +
		`"task":[` +
		`{"name":"compile","driver":"container","resources":{"cpu":500},` +
		`"config":{"args":["build","s3cret"],"image":"golang:ci"},"env":{"TEAM":"ci"}},` +
		`{"name":"upload","driver":"container","config":{"image":"alpine:3"}}]}`

	if diff := cmp.Diff(want, string(encoded(t, loaded(t, buildJob, token)))); diff != "" {
		t.Errorf("document (-want +got):\n%s", diff)
	}
}

// -------------------------------------------------------------------------
// REFUSALS
// -------------------------------------------------------------------------

// A changed document is refused for what a job file would be refused for, and
// for a config or env key no job file could hold, which would otherwise change
// the structure of the file it is written into.
func TestDocument_LoadRefuses(t *testing.T) {
	cases := map[string]struct {
		change func(d *Document)
		want   string
	}{
		"unknown driver": {
			func(d *Document) { d.Tasks[0].Driver = "docker" },
			"Unknown driver",
		},
		"required metadata removed": {
			func(d *Document) { delete(d.Meta, "token") },
			"Unset metadata",
		},
		"config key with a space": {
			func(d *Document) { d.Tasks[0].Config["bad key"] = ctyjson.SimpleJSONValue{Value: cty.True} },
			`Invalid config key in task "compile"`,
		},
		"env key closing the block": {
			func(d *Document) { d.Tasks[0].Env["X = \"1\"\n}\ntask \"extra\" {\n"] = "y" },
			`Invalid env key in task "compile"`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d := decoded(t, encoded(t, loaded(t, buildJob, token)))
			tc.change(d)

			_, diags := d.Load("changed")
			if !diags.HasErrors() || !strings.Contains(diags.Error(), tc.want) {
				t.Errorf("diagnostics = %q, want an error containing %q", diags.Error(), tc.want)
			}
		})
	}
}

// A config or env value that does not evaluate is reported rather than left
// out of the document.
func TestDocumentOf_ReportsWhatDoesNotEvaluate(t *testing.T) {
	j := loaded(t, buildJob, token)
	j.Tasks[0].Vars = nil

	_, diags := DocumentOf(j)

	if len(diags.Errs()) < 3 {
		t.Errorf("diagnostics = %q, want one for each of image, args and TEAM", diags.Error())
	}
}
