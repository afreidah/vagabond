// -------------------------------------------------------------------------------
// Routing Strategy Tests
//
// Author: Alex Freidah
//
// The vocabulary holds one entry, so these tests mostly guard the exact
// spelling and the copy guarantee that any added strategy inherits.
// -------------------------------------------------------------------------------

package job

import "testing"

// Only the exact free-first spelling validates.
func TestStrategy_Valid(t *testing.T) {
	tests := []struct {
		name  string
		input Strategy
		want  bool
	}{
		{name: "free-first", input: StrategyFreeFirst, want: true},
		{name: "empty", input: "", want: false},
		{name: "underscore variant", input: "free_first", want: false},
		{name: "case variant", input: "Free-First", want: false},
		{name: "unimplemented strategy", input: "cheapest", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.input.Valid(); got != tt.want {
				t.Errorf("Strategy(%q).Valid() = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

// Mutating the returned slice leaves the vocabulary untouched.
func TestStrategies_ReturnsCopy(t *testing.T) {
	first := Strategies()
	first[0] = "mutated"

	if Strategies()[0] == "mutated" {
		t.Error("Strategies() exposed the package-level vocabulary to mutation")
	}
}
