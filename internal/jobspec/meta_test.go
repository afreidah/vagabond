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
    meta_required = ["version"]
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

// A job's required keys are read along with the range that declared them.
func TestDeclarations(t *testing.T) {
	decls, diags := declarations(testkit.Body(t, parameterizedJob))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	if len(decls) != 1 {
		t.Fatalf("read %d declarations, want 1", len(decls))
	}

	d := decls[0]

	if d.Job != "build" || !d.Parameterized {
		t.Errorf("declaration = %+v, want parameterized build", d)
	}

	if len(d.Required) != 1 || d.Required[0] != "version" {
		t.Errorf("Required = %v, want [version]", d.Required)
	}

	// The range lets a missing-metadata message point at the declaring line
	if d.Range.Start.Line == 0 {
		t.Error("the declaration carries no source range")
	}
}

// A job with no parameterized block requires nothing, which is the common case.
func TestDeclarations_NoParameterizedBlock(t *testing.T) {
	decls, diags := declarations(testkit.Body(t, minimalJob))
	if diags.HasErrors() {
		t.Fatalf("declarations() = %s", diags.Error())
	}

	if len(decls) != 1 || decls[0].Parameterized || len(decls[0].Required) != 0 {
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
    meta_required = ["environment", "version"]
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

	if len(decls[1].Required) != 2 {
		t.Errorf("deploy requires %v, want two keys", decls[1].Required)
	}
}

// A metadata list that is not strings is a job file error, not something to
// silently skip.
func TestDeclarations_RejectsNonStringKeys(t *testing.T) {
	src := `
job "build" {
  type = "batch"

  parameterized {
    meta_required = [1, 2]
  }
}
`

	_, diags := declarations(testkit.Body(t, src))
	if !diags.HasErrors() {
		t.Fatal("a numeric meta_required entry produced no diagnostics")
	}

	if !strings.Contains(diags.Error(), "must be a string") {
		t.Errorf("diagnostics do not explain the problem:\n%s", diags.Error())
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
			decls:    []Declaration{{Job: "build", Required: []string{"version"}}},
			supplied: map[string]string{"version": "1.4.2"},
		},
		{
			name:     "required and missing",
			decls:    []Declaration{{Job: "build", Required: []string{"version"}}},
			supplied: nil,
			wantErr:  true,
		},
		{
			name:     "one of two missing",
			decls:    []Declaration{{Job: "deploy", Required: []string{"environment", "version"}}},
			supplied: map[string]string{"version": "1.4.2"},
			wantErr:  true,
		},
		{
			name:     "an explicitly empty value counts as supplied",
			decls:    []Declaration{{Job: "build", Required: []string{"version"}}},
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

// The message names the job, the missing keys, and how to supply them.
func TestCheckRequired_MessageIsActionable(t *testing.T) {
	diags := checkRequired(
		[]Declaration{{Job: "deploy", Required: []string{"environment", "version"}}},
		map[string]string{"version": "1.4.2"},
	)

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
