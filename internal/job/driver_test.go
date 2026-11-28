// -------------------------------------------------------------------------------
// Driver Vocabulary Tests
//
// Author: Alex Freidah
//
// The vocabulary is closed, so these tests are mostly about what is rejected
// rather than what is accepted. Case variants and surrounding whitespace get
// explicit coverage because they are the spellings a person actually writes,
// and silently accepting either would put two renderings of one driver into job
// files and persisted rows.
// -------------------------------------------------------------------------------

package job

import "testing"

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// Only the exact lowercase driver names validate.
func TestDriverName_Valid(t *testing.T) {
	tests := []struct {
		name  string
		input DriverName
		want  bool
	}{
		{name: "container", input: DriverContainer, want: true},
		{name: "function", input: DriverFunction, want: true},
		{name: "worker", input: DriverWorker, want: true},
		{name: "empty", input: "", want: false},
		{name: "unknown", input: "lambda", want: false},
		{name: "retired oci-job spelling", input: "oci-job", want: false},
		{name: "provider name is not a driver", input: "ibm-code-engine", want: false},
		{name: "title case", input: "Container", want: false},
		{name: "upper case", input: "CONTAINER", want: false},
		{name: "leading space", input: " container", want: false},
		{name: "trailing newline", input: "container\n", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.input.Valid(); got != tt.want {
				t.Errorf("DriverName(%q).Valid() = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// VOCABULARY
// -------------------------------------------------------------------------

// Drivers hands out a copy so that a caller rendering it into help text cannot
// reorder or truncate the vocabulary for every later caller.
func TestDrivers_ReturnsCopy(t *testing.T) {
	first := Drivers()
	if len(first) == 0 {
		t.Fatal("Drivers() returned an empty vocabulary")
	}

	first[0] = "mutated"

	second := Drivers()
	if second[0] == "mutated" {
		t.Error("Drivers() exposed the package-level vocabulary to mutation")
	}
}

// Every constant must be in the vocabulary, and every vocabulary entry must
// validate. This catches a driver added to one and not the other.
func TestDrivers_MatchesConstants(t *testing.T) {
	constants := []DriverName{DriverContainer, DriverFunction, DriverWorker}

	got := Drivers()
	if len(got) != len(constants) {
		t.Fatalf("Drivers() returned %d entries, want %d", len(got), len(constants))
	}

	for i, want := range constants {
		if got[i] != want {
			t.Errorf("Drivers()[%d] = %q, want %q", i, got[i], want)
		}
	}

	for _, d := range got {
		if !d.Valid() {
			t.Errorf("Drivers() contains %q, which does not validate", d)
		}
	}
}

// String returns the name as a job file writes it.
func TestDriverName_String(t *testing.T) {
	if got := DriverContainer.String(); got != "container" {
		t.Errorf("DriverContainer.String() = %q, want %q", got, "container")
	}
}
