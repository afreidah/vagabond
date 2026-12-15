// -------------------------------------------------------------------------------
// Job and Job Type Tests
//
// Author: Alex Freidah
//
// The job type vocabulary takes batch and service, and rejects Nomad's system
// and sysbatch by name. They are the likeliest wrong spellings, and nothing in
// Vagabond places a job on every node, so refusing them with the valid set
// beats accepting a job nothing would run. A job's recorded metadata withholds
// the keys its parameterized block marks secret.
// -------------------------------------------------------------------------------

package job

import (
	"slices"
	"testing"
)

// -------------------------------------------------------------------------
// METADATA
// -------------------------------------------------------------------------

// A job's metadata is what parsing gave its tasks with each secret value
// withheld, leaving the tasks' own copy whole, and none without tasks.
func TestJob_Metadata(t *testing.T) {
	meta := map[string]string{"repo": "afreidah/munchbox", "token": "tok-123456"}
	task := Task{Meta: meta, SecretMeta: []string{"token", "absent"}}

	got := (&Job{Tasks: []Task{task, task}}).Metadata()
	if len(got) != 2 || got["repo"] != "afreidah/munchbox" || got["token"] != Redacted {
		t.Errorf("Metadata() = %v, want repo kept and token withheld", got)
	}

	if meta["token"] != "tok-123456" {
		t.Errorf("Metadata() changed the tasks' own metadata: %v", meta)
	}

	if got := (&Job{}).Metadata(); got != nil {
		t.Errorf("Metadata() of a job with no tasks = %v, want none", got)
	}
}

// A parameterized block's keys are required unless optional, declared either
// way, and secret only when marked.
func TestParameterized_Keys(t *testing.T) {
	p := &Parameterized{Meta: []MetaKey{
		{Name: "repo"},
		{Name: "labels", Optional: true},
		{Name: "token", Secret: true},
		{Name: "note", Optional: true, Secret: true},
	}}

	var required []string
	for _, key := range p.Required() {
		required = append(required, key.Name)
	}

	if !slices.Equal(required, []string{"repo", "token"}) {
		t.Errorf("Required() = %v, want repo and token in file order", required)
	}

	if !p.Declares("labels") || !p.Declares("token") || p.Declares("other") {
		t.Error("Declares() should hold every declared key and nothing else")
	}

	if got := p.Secrets(); !slices.Equal(got, []string{"token", "note"}) {
		t.Errorf("Secrets() = %v, want token and note", got)
	}
}

// -------------------------------------------------------------------------
// JOB TYPE
// -------------------------------------------------------------------------

// Batch and service validate; Nomad's node-wide types and case variants do not.
func TestJobType_Valid(t *testing.T) {
	tests := []struct {
		name  string
		input Type
		want  bool
	}{
		{name: "batch", input: TypeBatch, want: true},
		{name: "service", input: TypeService, want: true},
		{name: "empty", input: "", want: false},
		{name: "nomad system type", input: "system", want: false},
		{name: "nomad sysbatch type", input: "sysbatch", want: false},
		{name: "case variant", input: "Batch", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.input.Valid(); got != tt.want {
				t.Errorf("Type(%q).Valid() = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

// A job naming no type is a batch job; one naming service is a service.
func TestJob_Kind(t *testing.T) {
	if got := (&Job{}).Kind(); got != TypeBatch {
		t.Errorf("Kind() of a job naming no type = %q, want batch", got)
	}

	svc := TypeService
	if j := (&Job{Type: &svc}); !j.IsService() {
		t.Error("IsService() = false for a job of type service")
	}
}

// Mutating the returned slice leaves the vocabulary untouched.
func TestJobTypes_ReturnsCopy(t *testing.T) {
	first := Types()
	first[0] = "mutated"

	if Types()[0] == "mutated" {
		t.Error("Types() exposed the package-level vocabulary to mutation")
	}
}

// -------------------------------------------------------------------------
// ROUTING
// -------------------------------------------------------------------------

// Absent routing admits every provider; an empty provider list admits none, and
// conflating the two would un-route every job that did not care.
func TestJob_AbsentRoutingIsDistinctFromEmpty(t *testing.T) {
	noPreference := Job{Name: "a"}
	if noPreference.Routing != nil {
		t.Error("a job without a routing block has non-nil Routing")
	}

	explicitlyEmpty := Job{Name: "b", Routing: &Routing{Providers: []string{}}}
	if explicitlyEmpty.Routing == nil {
		t.Fatal("a job with an empty provider list has nil Routing")
	}

	if explicitlyEmpty.Routing.Providers == nil {
		t.Error("an explicitly empty provider list decoded as absent")
	}
}
