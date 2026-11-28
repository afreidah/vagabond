// -------------------------------------------------------------------------------
// Architecture Tests
//
// Author: Alex Freidah
//
// Covers the spellings a person actually writes. x86_64 and aarch64 are the
// names the rest of the toolchain uses for the same processors, so they are the
// most likely wrong answers and must be rejected.
// -------------------------------------------------------------------------------

package job

import "testing"

// Only the exact lowercase spellings validate; toolchain aliases do not.
func TestArch_Valid(t *testing.T) {
	tests := []struct {
		name  string
		input Arch
		want  bool
	}{
		{name: "amd64", input: ArchAMD64, want: true},
		{name: "arm64", input: ArchARM64, want: true},
		{name: "empty", input: "", want: false},
		{name: "x86_64 is not the spelling", input: "x86_64", want: false},
		{name: "aarch64 is not the spelling", input: "aarch64", want: false},
		{name: "case variant", input: "AMD64", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.input.Valid(); got != tt.want {
				t.Errorf("Arch(%q).Valid() = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

// Mutating the returned slice leaves the vocabulary untouched.
func TestArches_ReturnsCopy(t *testing.T) {
	first := Arches()
	first[0] = "mutated"

	if Arches()[0] == "mutated" {
		t.Error("Arches() exposed the package-level vocabulary to mutation")
	}
}
