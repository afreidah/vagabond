// -------------------------------------------------------------------------------
// Job and Job Type Tests
//
// Author: Alex Freidah
//
// The job type vocabulary takes batch and service, and rejects Nomad's system
// and sysbatch by name. They are the likeliest wrong spellings, and nothing in
// Vagabond places a job on every node, so refusing them with the valid set
// beats accepting a job nothing would run.
// -------------------------------------------------------------------------------

package job

import "testing"

// -------------------------------------------------------------------------
// METADATA
// -------------------------------------------------------------------------

// A job's metadata is what parsing gave its tasks, and none without tasks.
func TestJob_Metadata(t *testing.T) {
	meta := map[string]string{"repo": "afreidah/munchbox"}

	if got := (&Job{Tasks: []Task{{Meta: meta}, {Meta: meta}}}).Metadata(); got["repo"] != "afreidah/munchbox" {
		t.Errorf("Metadata() = %v, want the tasks' metadata", got)
	}

	if got := (&Job{}).Metadata(); got != nil {
		t.Errorf("Metadata() of a job with no tasks = %v, want none", got)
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
