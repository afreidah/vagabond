// -------------------------------------------------------------------------------
// Job Metadata Tests
//
// Author: Alex Freidah
//
// The behaviour worth pinning is that an unsupplied value is refused rather
// than substituted, since the alternative is a job that validates and then
// interpolates nothing at submission.
// -------------------------------------------------------------------------------

package jobspec

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

const parameterizedJob = `
job "build" {
  type = "batch"

  parameterized {
    meta "version" {}
  }

  task "package" {
    driver = "container"

    config {
      image   = "alpine:latest"
      command = "sh"
      args    = ["-lc", "echo building"]
    }

    source {
      type       = "git"
      repository = "https://git.example.com/example/app.git"
      ref        = "${meta.version}"
    }
  }
}
`

// -------------------------------------------------------------------------
// DECLARED METADATA
// -------------------------------------------------------------------------

// keys declares each name a required key, as a parameterized block of bare
// meta blocks does.
func keys(names ...string) *job.Parameterized {
	p := new(job.Parameterized)
	for _, name := range names {
		p.Meta = append(p.Meta, job.MetaKey{Name: name})
	}

	return p
}

// A job's keys are read along with the range that declared each.
func TestDeclarations(t *testing.T) {
	decls, diags := declarations(testkit.Body(t, parameterizedJob))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	if len(decls) != 1 {
		t.Fatalf("read %d declarations, want 1", len(decls))
	}

	d := decls[0]

	if d.Job != "build" || d.Keys == nil || len(d.Keys.Meta) != 1 || d.Keys.Meta[0].Name != "version" {
		t.Fatalf("declaration = %+v, want build declaring version", d)
	}

	// The range lets a missing-metadata message point at the declaring line
	if d.Keys.Meta[0].Range.Start.Line != 6 {
		t.Errorf("version is declared at line %d, want 6", d.Keys.Meta[0].Range.Start.Line)
	}
}

// A key is required unless marked optional, and secret only when marked, in
// either case.
func TestDeclarations_KeySettings(t *testing.T) {
	src := `
job "runner" {
  parameterized {
    meta "repo" {}
    meta "labels" { optional = true }
    meta "token" { secret = true }
    meta "note" {
      optional = true
      secret   = true
    }
  }
}
`

	decls, diags := declarations(testkit.Body(t, src))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	want := []job.MetaKey{
		{Name: "repo"}, {Name: "labels", Optional: true},
		{Name: "token", Secret: true}, {Name: "note", Optional: true, Secret: true},
	}

	got := decls[0].Keys.Meta
	if len(got) != len(want) {
		t.Fatalf("read %d keys, want %d", len(got), len(want))
	}

	for i := range want {
		got[i].Range = want[i].Range
		if got[i] != want[i] {
			t.Errorf("key %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A key's settings are read before anything is evaluated, so a reference
// fails; a key declared twice and an unknown setting are refused too.
func TestDeclarations_Refusals(t *testing.T) {
	tests := []struct {
		name, block, want string
	}{
		{"reference", `meta "tag" { optional = "${meta.x}" }`, "Variables not allowed"},
		{"duplicate", "meta \"tag\" {}\n    meta \"tag\" { optional = true }", `Key "tag" is declared more than once`},
		{"unknown setting", `meta "tag" { default = "x" }`, `An argument named "default" is not expected here`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "job \"build\" {\n  parameterized {\n    " + tt.block + "\n  }\n}\n"

			_, diags := declarations(testkit.Body(t, src))
			if !diags.HasErrors() || !strings.Contains(diags.Error(), tt.want) {
				t.Errorf("diagnostics = %v, want %q", diags, tt.want)
			}
		})
	}
}

// A job with no parameterized block declares nothing, which is the common case.
func TestDeclarations_NoParameterizedBlock(t *testing.T) {
	decls, diags := declarations(testkit.Body(t, minimalJob))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	if len(decls) != 1 || decls[0].Keys != nil {
		t.Errorf("declarations() = %+v, want one that declares nothing", decls)
	}
}

// A file may hold several jobs, and a caller deciding what to supply needs to
// know which job wanted what.
func TestDeclarations_PerJob(t *testing.T) {
	src := parameterizedJob + `
job "deploy" {
  type = "batch"

  parameterized {
    meta "environment" {}
    meta "version" {}
  }

  task "apply" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

	decls, diags := declarations(testkit.Body(t, src))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	if len(decls) != 2 {
		t.Fatalf("read %d declarations, want 2", len(decls))
	}

	// File order, not map order, so a report follows the file.
	if decls[0].Job != "build" || decls[1].Job != "deploy" {
		t.Errorf("declarations are out of file order: %q then %q", decls[0].Job, decls[1].Job)
	}

	if len(decls[1].Keys.Required()) != 2 {
		t.Errorf("deploy requires %v, want two keys", decls[1].Keys.Required())
	}
}

// -------------------------------------------------------------------------
// ENFORCEMENT
// -------------------------------------------------------------------------

// Only a required key absent from supplied is reported; an empty value counts.
func TestCheckRequired(t *testing.T) {
	tests := []struct {
		name     string
		decls    []Declaration
		supplied map[string]string
		wantErr  bool
	}{
		{
			name:     "nothing required",
			decls:    []Declaration{{Job: "build"}},
			supplied: nil,
		},
		{
			name:     "required and supplied",
			decls:    []Declaration{{Job: "build", Keys: keys("version")}},
			supplied: map[string]string{"version": "1.4.2"},
		},
		{
			name:     "required and missing",
			decls:    []Declaration{{Job: "build", Keys: keys("version")}},
			supplied: nil,
			wantErr:  true,
		},
		{
			name:     "optional and missing",
			decls:    []Declaration{{Job: "build", Keys: &job.Parameterized{Meta: []job.MetaKey{{Name: "tag", Optional: true}}}}},
			supplied: nil,
		},
		{
			name:     "one of two missing",
			decls:    []Declaration{{Job: "deploy", Keys: keys("environment", "version")}},
			supplied: map[string]string{"version": "1.4.2"},
			wantErr:  true,
		},
		{
			name:     "an explicitly empty value counts as supplied",
			decls:    []Declaration{{Job: "build", Keys: keys("version")}},
			supplied: map[string]string{"version": ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := checkRequired(tt.decls, tt.supplied)

			if tt.wantErr && !diags.HasErrors() {
				t.Error("expected diagnostics, got none")
			}

			if !tt.wantErr && diags.HasErrors() {
				t.Errorf("unexpected diagnostics: %s", diags.Error())
			}
		})
	}
}

// The message names the job, the missing keys, and how to supply them, at the
// first missing key's declaration.
func TestCheckRequired_MessageIsActionable(t *testing.T) {
	declared := keys("version", "environment")
	declared.Meta[1].Range = hcl.Range{Filename: "deploy.vagabond.hcl", Start: hcl.Pos{Line: 7}}

	diags := checkRequired(
		[]Declaration{{Job: "deploy", Keys: declared}},
		map[string]string{"version": "1.4.2"},
	)

	if len(diags) != 1 || diags[0].Subject == nil || diags[0].Subject.Start.Line != 7 {
		t.Fatalf("diagnostics = %v, want one at environment's declaration", diags)
	}

	msg := diags.Error()

	for _, want := range []string{"deploy", "environment", "-meta"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message does not mention %q:\n%s", want, msg)
		}
	}

	if strings.Contains(msg, "version") && !strings.Contains(msg, "environment, version") {
		t.Errorf("message names a key that was supplied:\n%s", msg)
	}
}

// -------------------------------------------------------------------------
// THROUGH THE PARSER
// -------------------------------------------------------------------------

// A job referencing metadata nobody supplied is refused rather than carrying a
// placeholder that would interpolate to nothing at submission.
func TestParse_UnsuppliedMetaFails(t *testing.T) {
	_, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(parameterizedJob),
	})

	if !diags.HasErrors() {
		t.Fatal("a job with unsupplied metadata parsed cleanly")
	}

	if !strings.Contains(diags.Error(), "version") {
		t.Errorf("diagnostics do not name the missing key:\n%s", diags.Error())
	}
}

// A supplied value is interpolated where the job references it.
func TestParse_SuppliedMetaSucceeds(t *testing.T) {
	file, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(parameterizedJob),
		Meta:     map[string]string{"version": "1.4.2"},
	})

	if diags.HasErrors() {
		t.Fatalf("parsing failed: %s", diags.Error())
	}

	if got := ptr.Deref(file.Spec.Jobs[0].Tasks[0].Source.Ref); got != "1.4.2" {
		t.Errorf("Ref = %q, want 1.4.2", got)
	}
}

// The parsed job carries its declared keys, and every task learns which of
// its metadata is secret while still receiving the value.
func TestParse_SecretKeysReachEveryTask(t *testing.T) {
	src := strings.Replace(parameterizedJob, `meta "version" {}`, `meta "version" { secret = true }`, 1)
	src = strings.Replace(src, `task "package" {`, "task \"lint\" {\n    driver = \"container\"\n  }\n\n  task \"package\" {", 1)

	file, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(src),
		Meta:     map[string]string{"version": "1.4.2"},
	})
	if diags.HasErrors() {
		t.Fatalf("parsing failed: %s", diags.Error())
	}

	j := &file.Spec.Jobs[0]
	if j.Parameterized == nil || !j.Parameterized.Meta[0].Secret {
		t.Fatalf("Parameterized = %+v, want version declared secret", j.Parameterized)
	}

	for _, task := range j.Tasks {
		if len(task.SecretMeta) != 1 || task.SecretMeta[0] != "version" || task.Meta["version"] != "1.4.2" {
			t.Errorf("task %q: SecretMeta %v, Meta %v; want version secret and still given", task.Name, task.SecretMeta, task.Meta)
		}
	}
}

// A reference to a key nobody declared or supplied, the shape a typo takes,
// fails at the reference itself.
func TestParse_UndeclaredMetaFailsAtTheReference(t *testing.T) {
	src := strings.Replace(parameterizedJob, "${meta.version}", "${meta.vrsion}", 1)

	_, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(src),
		Meta:     map[string]string{"version": "1.4.2"},
	})

	if !diags.HasErrors() {
		t.Fatal("a reference to an undeclared key parsed cleanly")
	}

	if !strings.Contains(diags.Error(), "vrsion") {
		t.Errorf("diagnostics do not name the offending key:\n%s", diags.Error())
	}

	for _, d := range diags {
		if d.Subject == nil {
			t.Errorf("diagnostic %q carries no source range", d.Summary)
		}
	}
}

// -------------------------------------------------------------------------
// EVALUATION CONTEXT
// -------------------------------------------------------------------------

// Only supplied keys are registered, which is what makes an unsupplied
// reference reportable rather than silently empty.
func TestEvalContext_RegistersOnlySuppliedKeys(t *testing.T) {
	ctx := EvalContext(map[string]string{"version": "1.4.2"})

	meta, ok := ctx.Variables[MetaNamespace]
	if !ok {
		t.Fatalf("the %s namespace is not registered", MetaNamespace)
	}

	attrs := meta.AsValueMap()
	if len(attrs) != 1 {
		t.Errorf("registered %d keys, want 1", len(attrs))
	}

	if attrs["version"].AsString() != "1.4.2" {
		t.Errorf("version = %q, want 1.4.2", attrs["version"].AsString())
	}
}

// An empty object rather than a null, because a reference into a null fails
// with a message about nullness rather than about a missing key.
func TestEvalContext_EmptyMetaIsAnObject(t *testing.T) {
	ctx := EvalContext(nil)

	meta := ctx.Variables[MetaNamespace]
	if meta.IsNull() {
		t.Error("the meta namespace is null with no metadata supplied")
	}

	if !meta.Type().IsObjectType() {
		t.Errorf("meta is %s, want an object", meta.Type().FriendlyName())
	}
}
