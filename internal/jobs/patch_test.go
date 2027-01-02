// -------------------------------------------------------------------------------
// Job Patch Tests
//
// Author: Alex Freidah
//
// Covers a job plugin's change as an RFC 6902 JSON patch: encoded alike however
// the plugin wrote it, applied to a job's JSON form, refused when it is not a
// patch, does not apply, or names a field a job does not have, and a version's
// patches applied and loaded again after a parse, keeping the payload a job's
// JSON never holds.
// -------------------------------------------------------------------------------

package jobs

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/jobspec"
	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// noCost gives a job routing that spends nothing.
const noCost = `[{"op": "add", "path": "/routing", "value": {"max_cost_usd": 0}}]`

// patchJob takes a payload, which its template writes to a file.
const patchJob = `
job "patch" {
  parameterized {}

  task "apply" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }

    template {
      destination = "local/change.patch"
      data        = "{{ payload }}"
    }
  }
}
`

// patch is plugin ci-rules' change ops, failing the test when it is refused.
func patch(t *testing.T, ops string) Patch {
	t.Helper()

	p, err := NewPatch("ci-rules", []byte(ops))
	if err != nil {
		t.Fatalf("NewPatch(%s) = %v", ops, err)
	}

	return p
}

// -------------------------------------------------------------------------
// PATCHES
// -------------------------------------------------------------------------

// The same change spaced or ordered differently is encoded alike, and a large
// number keeps every digit.
func TestNewPatch_EncodesAlike(t *testing.T) {
	a := patch(t, `[{"op":"add","path":"/meta/n","value":"9007199254740993"}, {"value": 9007199254740993, "op": "add", "path": "/priority"}]`)
	b := patch(t, "[\n  {\"path\": \"/meta/n\", \"op\": \"add\", \"value\": \"9007199254740993\"},\n"+
		"  {\"op\": \"add\", \"path\": \"/priority\", \"value\": 9007199254740993}\n]")

	if string(a.Ops) != string(b.Ops) {
		t.Errorf("the same change encoded as %s and %s", a.Ops, b.Ops)
	}

	if !strings.Contains(string(a.Ops), "9007199254740993}") {
		t.Errorf("Ops = %s, want the number's every digit", a.Ops)
	}
}

// What is not an RFC 6902 JSON patch is refused.
func TestNewPatch_Refuses(t *testing.T) {
	for _, ops := range []string{`{"op": "add"}`, `not json`, `[{"op": "add", "path": "/x", "value": 1}] trailing`} {
		if _, err := NewPatch("ci-rules", []byte(ops)); err == nil {
			t.Errorf("NewPatch(%s) = nil, want an error", ops)
		}
	}
}

// A patch changes the document it is applied to, and leaves the original as
// it was.
func TestDocument_Apply(t *testing.T) {
	d := decoded(t, encoded(t, loaded(t, periodicJob, nil)))

	changed, err := d.Apply(patch(t, noCost))
	if err != nil {
		t.Fatalf("Apply() = %v", err)
	}

	if changed.Routing == nil || changed.Routing.MaxCost == nil || *changed.Routing.MaxCost != 0 {
		t.Errorf("routing = %+v, want max_cost_usd 0", changed.Routing)
	}

	if d.Routing != nil {
		t.Errorf("the original's routing = %+v, want none", d.Routing)
	}
}

// A patch that does not apply, uses a negative index, copies a job into
// something huge, or names a field a job does not have is refused.
func TestDocument_ApplyRefuses(t *testing.T) {
	huge := `[{"op": "add", "path": "/meta", "value": {"a": "` + strings.Repeat("x", 600_000) + `"}},` +
		`{"op": "copy", "from": "/meta/a", "path": "/meta/b"}, {"op": "copy", "from": "/meta/a", "path": "/meta/c"}]`

	cases := map[string]string{
		"missing path":   `[{"op": "remove", "path": "/routing/providers"}]`,
		"negative index": `[{"op": "remove", "path": "/task/-1"}]`,
		"copied huge":    huge,
		"unknown field":  `[{"op": "add", "path": "/routin", "value": {}}]`,
		"wrong type":     `[{"op": "replace", "path": "/name", "value": 5}]`,
	}

	d := decoded(t, encoded(t, loaded(t, periodicJob, nil)))

	for name, ops := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := d.Apply(patch(t, ops)); err == nil {
				t.Error("Apply() = nil, want an error")
			}
		})
	}
}

// -------------------------------------------------------------------------
// VERSIONS
// -------------------------------------------------------------------------

// A version's patches apply in order after a parse, each seeing the one
// before, and the job they make is loaded again; none leaves the job as it
// was.
func TestPatched(t *testing.T) {
	j := loaded(t, buildJob, token)

	if same, diags := Patched("test", j, nil); diags.HasErrors() || same != j {
		t.Errorf("Patched() without patches = %p, %s; want the same job", same, diags.Error())
	}

	changed, diags := Patched("test", j, []Patch{
		patch(t, noCost),
		patch(t, `[{"op": "replace", "path": "/routing/max_cost_usd", "value": 2}]`),
	})
	if diags.HasErrors() {
		t.Fatalf("Patched() = %s", diags.Error())
	}

	if got := ptr.Deref(changed.Routing.MaxCost); got != 2 {
		t.Errorf("max_cost_usd = %d, want 2, the last patch's", got)
	}
}

// A patched job keeps the payload its tasks were sent, though the JSON a
// patch applies to, and a job plugin reads, never holds it.
func TestPatched_KeepsThePayload(t *testing.T) {
	sent := []byte("--- a/main.go\n+++ b/main.go\n")

	parsed, diags := Load("test", []byte(patchJob), jobspec.Input{Payload: sent})
	if diags.HasErrors() {
		t.Fatalf("Load() = %s", diags.Error())
	}

	j := &parsed.Spec.Jobs[0]

	if raw := encoded(t, j); bytes.Contains(raw, sent) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(sent))) {
		t.Errorf("the job's JSON holds the payload: %s", raw)
	}

	changed, diags := Patched("test", j, []Patch{patch(t, noCost)})
	if diags.HasErrors() {
		t.Fatalf("Patched() = %s", diags.Error())
	}

	if got := changed.Tasks[0].Payload; !bytes.Equal(got, sent) {
		t.Errorf("the patched job's payload = %q, want %q", got, sent)
	}
}

// A patch that no longer applies names its plugin, and one that makes a job
// a job file refuses is refused as that file would be.
func TestPatched_Refuses(t *testing.T) {
	j := loaded(t, periodicJob, nil)

	_, diags := Patched("test", j, []Patch{patch(t, `[{"op": "remove", "path": "/routing/providers"}]`)})
	if !diags.HasErrors() || !strings.Contains(diags[0].Summary, `Job plugin "ci-rules"`) {
		t.Errorf("Patched() = %v, want the patch refused under its plugin's name", diags)
	}

	_, diags = Patched("test", j, []Patch{patch(t, `[{"op": "replace", "path": "/task/0/driver", "value": "teleport"}]`)})
	if !diags.HasErrors() || !strings.Contains(diags.Error(), "Unknown driver") {
		t.Errorf("Patched() = %v, want the unknown driver refused", diags)
	}
}
