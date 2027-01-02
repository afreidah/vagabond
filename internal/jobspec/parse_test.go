// -------------------------------------------------------------------------------
// Parsing Tests
//
// Author: Alex Freidah
//
// The acceptance test is at the bottom: the fixture has to decode into the
// value expectedFixtureJob builds by hand. Every file under examples/ is parsed
// too, so a documented job cannot quietly stop working.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// fixturePath is the job using every block the specification defines but
// periodic and service, which a batch job of this shape cannot carry, kept out
// of examples/ so coverage can grow without changing what a reader is shown.
var fixturePath = filepath.Join("testdata", "complete.vagabond.hcl")

// examplesDir holds the files a reader is pointed at, every one of which must
// parse.
var examplesDir = filepath.Join("..", "..", "examples")

// parse is the common shape: parse a snippet and fail on any diagnostic.
func parse(t *testing.T, src string, meta map[string]string) *job.File {
	t.Helper()

	file, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(src),
		Meta:     meta,
	})

	if diags.HasErrors() {
		t.Fatalf("parsing failed: %s", diags.Error())
	}

	return file.Spec
}

// parseErr is the mirror: parse a snippet expected to fail, and hand back the
// diagnostics so a test can assert what they say.
func parseErr(t *testing.T, src string) hcl.Diagnostics {
	t.Helper()

	_, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(src)})
	if !diags.HasErrors() {
		t.Fatal("expected parsing to fail")
	}

	return diags
}

// parseFile parses the file at path with meta, failing the test if it cannot
// be read.
func parseFile(t *testing.T, path string, meta map[string]string) (*Parsed, hcl.Diagnostics) {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	return Parse(Config{Filename: path, Source: src, Meta: meta})
}

const minimalJob = `
job "example" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

// -------------------------------------------------------------------------
// SHAPE
// -------------------------------------------------------------------------

// A job with one container task decodes its name, type, and driver.
func TestParse_MinimalJob(t *testing.T) {
	file := parse(t, minimalJob, nil)

	if len(file.Jobs) != 1 {
		t.Fatalf("len(Jobs) = %d, want 1", len(file.Jobs))
	}

	j := file.Jobs[0]

	if j.Name != "example" {
		t.Errorf("Name = %q, want example", j.Name)
	}

	if ptr.Deref(j.Type) != job.TypeBatch {
		t.Errorf("Type = %q, want %q", ptr.Deref(j.Type), job.TypeBatch)
	}

	if len(j.Tasks) != 1 || j.Tasks[0].Driver != job.DriverContainer {
		t.Errorf("task did not decode: %+v", j.Tasks)
	}
}

// An omitted optional attribute has to stay nil rather than becoming its zero
// value, which is the whole reason the specification uses pointers.
func TestParse_OmittedOptionalsStayNil(t *testing.T) {
	task := parse(t, minimalJob, nil).Jobs[0].Tasks[0]

	if task.Timeout != nil {
		t.Errorf("Timeout = %v, want nil for an omitted attribute", task.Timeout)
	}

	if task.Resources != nil {
		t.Errorf("Resources = %+v, want nil for an omitted block", task.Resources)
	}
}

// A file is a container, so a second job is decoded rather than discarded. That
// it is rejected at all is a validation rule, not a parsing one.
func TestParse_MultipleJobsAreDecoded(t *testing.T) {
	src := minimalJob + `
job "second" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

	if got := len(parse(t, src, nil).Jobs); got != 2 {
		t.Errorf("len(Jobs) = %d, want 2", got)
	}
}

// A periodic block decodes every attribute. It is tested apart from the
// fixture, whose parameterized block cannot share a job with a schedule.
func TestParse_PeriodicBlock(t *testing.T) {
	src := strings.Replace(minimalJob, `type = "batch"`, `type = "batch"

  periodic {
    crons            = ["0 3 * * *", "@hourly"]
    time_zone        = "Europe/Berlin"
    prohibit_overlap = true
    enabled          = false
  }`, 1)

	want := &job.Periodic{
		Crons:           []string{"0 3 * * *", "@hourly"},
		TimeZone:        new("Europe/Berlin"),
		ProhibitOverlap: new(true),
		Enabled:         new(false),
	}

	if diff := cmp.Diff(want, parse(t, src, nil).Jobs[0].Periodic); diff != "" {
		t.Errorf("periodic block differs (-want +got):\n%s", diff)
	}
}

// -------------------------------------------------------------------------
// CLOSED VOCABULARIES
// -------------------------------------------------------------------------

// Decoding does not enforce the closed vocabularies, since gohcl assigns any
// string as written. This pins the gap so validation stays the place that does.
func TestParse_DoesNotEnforceVocabularies(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "retired oci-job driver",
			src:  strings.Replace(minimalJob, `"container"`, `"oci-job"`, 1),
			want: "oci-job",
		},
		{
			name: "nomad system job type",
			src:  strings.Replace(minimalJob, `"batch"`, `"system"`, 1),
			want: "system",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, diags := Parse(Config{
				Filename: "test.vagabond.hcl",
				Source:   []byte(tt.src),
			})

			if diags.HasErrors() {
				t.Fatalf("decoding rejected the value, so validation may be unreachable: %s",
					diags.Error())
			}

			task := file.Spec.Jobs[0].Tasks[0]
			decoded := task.Driver.String() + " " + ptr.Deref(file.Spec.Jobs[0].Type).String()

			if !strings.Contains(decoded, tt.want) {
				t.Errorf("decoded %q, want it to carry %q", decoded, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// DIAGNOSTICS
// -------------------------------------------------------------------------

// Every diagnostic carries a position, so the renderer has a line to point at.
func TestParse_DiagnosticsCarrySourcePositions(t *testing.T) {
	diags := parseErr(t, `
job "example" {
  type = "batch"

  task "verify" {
    config {
      image = "alpine:latest"
    }
  }
}
`)

	for _, d := range diags {
		if d.Subject == nil {
			t.Errorf("diagnostic %q carries no source range", d.Summary)

			continue
		}

		if d.Subject.Filename != "test.vagabond.hcl" || d.Subject.Start.Line == 0 {
			t.Errorf("diagnostic %q has an unusable range: %v", d.Summary, d.Subject)
		}
	}
}

// Several problems in one file are reported together. A validator that stops at
// the first one makes an author fix a file one line per run.
func TestParse_ReportsSeveralProblemsAtOnce(t *testing.T) {
	diags := parseErr(t, `
job "example" {
  type = "batch"

  task "first" {
    config {
      image = "alpine:latest"
    }
  }

  task "second" {
    config {
      image = "alpine:latest"
    }
  }
}
`)

	if len(diags) < 2 {
		t.Errorf("got %d diagnostics, want at least 2:\n%s", len(diags), diags.Error())
	}
}

// -------------------------------------------------------------------------
// CONFIG BLOCKS
// -------------------------------------------------------------------------

// A nested block in config would fail later inside a provider plugin, where the
// author has no idea what happened. Refusing it here says so at the line.
func TestParse_RejectsNestedConfigBlocks(t *testing.T) {
	diags := parseErr(t, `
job "example" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"

      limits {
        memory = 512
      }
    }
  }
}
`)

	if !strings.Contains(diags.Error(), "Blocks are not supported in config") {
		t.Errorf("diagnostics do not explain the nested block:\n%s", diags.Error())
	}

	if !strings.Contains(diags.Error(), "limits") {
		t.Errorf("diagnostics do not name the offending block:\n%s", diags.Error())
	}
}

// The config body survives decoding, which is what lets a driver read it later.
func TestParse_ConfigBodyIsUsable(t *testing.T) {
	task := parse(t, minimalJob, nil).Jobs[0].Tasks[0]

	if task.Config == nil || task.Config.Body == nil {
		t.Fatal("the config block decoded to nothing")
	}

	attrs, diags := task.Config.Body.JustAttributes()
	if diags.HasErrors() {
		t.Fatalf("reading config attributes: %s", diags.Error())
	}

	if _, ok := attrs["image"]; !ok {
		t.Errorf("config is missing image, got %v", attrs)
	}
}

// -------------------------------------------------------------------------
// METADATA
// -------------------------------------------------------------------------

// A supplied value replaces its ${meta.key} reference.
func TestParse_SubstitutesMeta(t *testing.T) {
	src := `
job "example" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    source {
      type       = "git"
      repository = "https://example.com/repo.git"
      ref        = "${meta.version}"
    }
  }
}
`

	file := parse(t, src, map[string]string{"version": "abc123"})

	if got := ptr.Deref(file.Jobs[0].Tasks[0].Source.Ref); got != "abc123" {
		t.Errorf("Ref = %q, want abc123", got)
	}
}

// Metadata keys that reach a task as one variable are refused, naming both,
// supplied or declared, rather than one value winning by chance.
func TestParse_RefusesCollidingMeta(t *testing.T) {
	src := `
job "example" {
  type = "batch"

  meta {
    build-id = "1"
  }

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

	_, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(src), Meta: map[string]string{"build_id": "2"}})

	want := `Metadata keys "build-id" and "build_id" both reach its tasks as VAGABOND_META_BUILD_ID.`
	if !diags.HasErrors() || !strings.Contains(diags.Error(), want) {
		t.Errorf("diagnostics = %v, want %q", diags, want)
	}
}

// The meta and env blocks decode into string maps.
func TestParse_EnvAndMetaDecodeToStrings(t *testing.T) {
	src := `
job "example" {
  type = "batch"

  meta {
    project = "example"
  }

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    env {
      CI = "true"
    }
  }
}
`

	j := parse(t, src, nil).Jobs[0]

	meta, diags := j.Meta.Attributes(nil)
	if diags.HasErrors() {
		t.Fatalf("decoding meta: %s", diags.Error())
	}

	if meta["project"] != "example" {
		t.Errorf("meta[project] = %q, want example", meta["project"])
	}

	env, diags := j.Tasks[0].Env.Attributes(nil)
	if diags.HasErrors() {
		t.Fatalf("decoding env: %s", diags.Error())
	}

	if env["CI"] != "true" {
		t.Errorf("env[CI] = %q, want true", env["CI"])
	}
}

// An env value that is not a string is refused at validation, pointing at the
// line, since every provider would fail it at dispatch. A number converts.
func TestParse_EnvValuesMustBeStrings(t *testing.T) {
	const task = `
job "example" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    env {
      %s
    }
  }
}
`

	parse(t, fmt.Sprintf(task, "RETRIES = 3"), nil)

	diags := parseErr(t, fmt.Sprintf(task, `LIST = ["a", "b"]`))

	d := diags[0]
	if !strings.Contains(d.Detail, `"LIST" must be a string`) || d.Subject == nil || d.Subject.Start.Line != 13 {
		t.Errorf("diagnostic = %s: %s at %v, want LIST refused on line 13", d.Summary, d.Detail, d.Subject)
	}
}

// -------------------------------------------------------------------------
// ACCEPTANCE
// -------------------------------------------------------------------------

// The fixture decodes into the hand-built job, with bodies compared by value
// since parsed and constructed bodies differ in type and source range.
func TestParse_MatchesTheHandBuiltJob(t *testing.T) {
	file, diags := parseFile(t, fixturePath, map[string]string{"version": "abc123"})
	if diags.HasErrors() {
		t.Fatalf("parsing the fixture failed: %s", diags.Error())
	}

	if len(file.Spec.Jobs) != 1 {
		t.Fatalf("len(Jobs) = %d, want 1", len(file.Spec.Jobs))
	}

	got := file.Spec.Jobs[0]
	want := expectedFixtureJob(t)

	// Binding has its own tests, and nothing renders at parse; the hand-built job describes the file
	ignoreBinding := cmpopts.IgnoreFields(job.Task{}, "Vars", "Meta", "Payload")

	// The block the keys were decoded from, and where each was declared, are the parse's own
	ignoreSource := cmp.Options{
		cmpopts.IgnoreFields(job.Job{}, "ParameterizedBlock"), cmpopts.IgnoreFields(job.MetaKey{}, "Range"),
	}

	if diff := cmp.Diff(want, got, cmp.Comparer(sameAttributes), ignoreBinding, ignoreSource,
		cmpopts.IgnoreUnexported(job.Task{})); diff != "" {
		t.Errorf("parsed fixture differs from the hand-built job (-want +got):\n%s", diff)
	}
}

// Every file under examples/ parses and validates, given placeholders for what
// it declares.
func TestExamples_AllParse(t *testing.T) {
	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatalf("reading %s: %v", examplesDir, err)
	}

	found := 0

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".vagabond.hcl") {
			continue
		}

		found++

		t.Run(entry.Name(), func(t *testing.T) {
			checkExample(t, filepath.Join(examplesDir, entry.Name()))
		})
	}

	if found == 0 {
		t.Errorf("no examples found in %s", examplesDir)
	}
}

// checkExample parses and validates the example at path, supplying whatever
// metadata it declares, since examples are parameterized.
func checkExample(t *testing.T, path string) {
	t.Helper()

	body, diags := parseFile(t, path, exampleMeta(t, path))
	if diags.HasErrors() {
		t.Errorf("example does not parse: %s", diags.Error())
	}

	if body == nil || len(body.Spec.Jobs) == 0 {
		t.Fatal("example decoded to no jobs")
	}

	if found := Validate(body.Spec); found.HasErrors() {
		t.Errorf("example does not validate: %s", found.Error())
	}
}

// exampleMeta binds every key an example declares to its own reference, as
// register does, so the parse check need not change when an example gains one.
func exampleMeta(t *testing.T, path string) map[string]string {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	d, diags := Declared(path, src)
	if diags.HasErrors() {
		t.Fatalf("reading what %s declares: %s", path, diags.Error())
	}

	return d.References()
}

// sameAttributes compares two undecoded blocks by their cty values, since a
// config block may hold a list that no string conversion survives.
func sameAttributes(a, b *job.RawBlock) bool {
	left, leftOK := blockValues(a)
	right, rightOK := blockValues(b)

	if !leftOK || !rightOK {
		return false
	}

	if len(left) != len(right) {
		return false
	}

	for name, leftValue := range left {
		rightValue, ok := right[name]
		if !ok || !leftValue.RawEquals(rightValue) {
			return false
		}
	}

	return true
}

// blockValues evaluates every attribute in a block, reporting whether all of
// them could be evaluated.
func blockValues(b *job.RawBlock) (map[string]cty.Value, bool) {
	if b == nil || b.Body == nil {
		return nil, true
	}

	attrs, diags := b.Body.JustAttributes()
	if diags.HasErrors() {
		return nil, false
	}

	// Both sides evaluate against the context the parser used
	ctx := EvalContext(map[string]string{"version": "abc123"})
	values := make(map[string]cty.Value, len(attrs))

	for name, attr := range attrs {
		value, valueDiags := attr.Expr.Value(ctx)
		if valueDiags.HasErrors() {
			return nil, false
		}

		values[name] = value
	}

	return values, true
}

// expectedFixtureJob mirrors testdata/complete.vagabond.hcl, with
// version already substituted.
func expectedFixtureJob(t *testing.T) job.Job {
	t.Helper()

	return job.Job{
		Name: "go-test",
		Type: new(job.TypeBatch),
		Meta: &job.RawBlock{Body: testkit.Body(t, `
			project = "example"
			purpose = "ci"
		`)},
		Parameterized: &job.Parameterized{Meta: []job.MetaKey{{Name: "version"}}},
		Routing: &job.Routing{
			Strategy:  new(job.StrategyFreeFirst),
			Providers: []string{"ibm-code-engine", "gcp-cloud-run"},
			MaxCost:   new(job.Cost(0)),
			Constraints: []job.Constraint{{
				Attribute: "provider.architecture",
				Operator:  job.OperatorSetContains,
				Value:     "amd64",
			}},
			Affinities: []job.Affinity{{
				Attribute: "provider.free_quota_percent",
				Operator:  job.OperatorGreater,
				Value:     "50",
				Weight:    new(75),
			}},
		},
		Tasks: []job.Task{{
			Name:   "test",
			Driver: job.DriverContainer,
			Config: &job.RawBlock{Body: testkit.Body(t, `
				image   = "golang:1.27"
				command = "go"
				args    = ["test", "./..."]
			`)},
			Env: &job.RawBlock{Body: testkit.Body(t, `
				CI          = "true"
				CGO_ENABLED = "0"
			`)},
			Source: &job.Source{
				Type:        "git",
				Repository:  "https://git.example.com/example/service.git",
				Ref:         new("abc123"),
				Destination: new("/workspace"),
			},
			WorkingDirectory: new("/workspace"),
			Resources:        &job.Resources{CPU: new(1000), Memory: new(2048)},
			Timeout:          new(job.Duration("15m")),
			Network:          &job.Network{Internet: new(true), Private: new(false)},
			Execution: &job.ExecutionRequirements{
				Architecture: new(job.ArchAMD64),
				Privileged:   new(false),
			},
			Retry: &job.Retry{
				Attempts: new(2),
				Reroute:  new(true),
				Backoff: &job.Backoff{
					Initial: new(job.Duration("5s")),
					Max:     new(job.Duration("30s")),
				},
			},
		}},
	}
}
