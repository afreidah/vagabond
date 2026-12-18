// -------------------------------------------------------------------------------
// Registered Job Tests
//
// Author: Alex Freidah
//
// Covers the fingerprint that decides whether registering a job again creates
// a new version. Reformatting must not; a change to any value or to a job
// plugin's patch must. Also the schedule a store keeps for a periodic block.
// -------------------------------------------------------------------------------

package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/job"
)

const tidy = `job "ci" {
  type = "batch"
}
`

// Whitespace is formatting, not a change to the job.
func TestFingerprint_IgnoresFormatting(t *testing.T) {
	messy := "job   \"ci\"   {\n      type=\"batch\"\n}\n"

	if Fingerprint([]byte(tidy), nil) != Fingerprint([]byte(messy), nil) {
		t.Error("reformatting the same job changed its fingerprint")
	}
}

// A plugin's patch is part of the fingerprint, and without one the
// fingerprint is the formatted source's alone, as stored before patches were.
func TestFingerprint_SeesPatches(t *testing.T) {
	team := []Patch{{Plugin: "ci-rules", Ops: json.RawMessage(`[{"op":"add","path":"/meta","value":{"team":"ops"}}]`)}}
	sum := sha256.Sum256([]byte(tidy))

	if got := Fingerprint([]byte(tidy), nil); got != hex.EncodeToString(sum[:]) {
		t.Errorf("Fingerprint without patches = %s, want the source's own %x", got, sum)
	}

	if Fingerprint([]byte(tidy), team) == Fingerprint([]byte(tidy), nil) {
		t.Error("a patch did not change the fingerprint")
	}

	if Fingerprint([]byte(tidy), team) != Fingerprint([]byte(tidy), slices.Clone(team)) {
		t.Error("the same patch changed the fingerprint")
	}
}

// A changed value is a change to the job.
func TestFingerprint_SeesAChange(t *testing.T) {
	changed := `job "ci" {
  type = "service"
}
`

	if Fingerprint([]byte(tidy), nil) == Fingerprint([]byte(changed), nil) {
		t.Error("a changed job kept its fingerprint")
	}
}

// A store keeps no schedule for a missing or disabled block, and keeps an
// active one with its defaults filled in and enabled left out.
func TestSchedule(t *testing.T) {
	crons := []string{"@daily"}

	tests := []struct {
		name     string
		periodic *job.Periodic
		want     *job.Periodic
	}{
		{name: "no block"},
		{name: "disabled", periodic: &job.Periodic{Crons: crons, Enabled: new(false)}},
		{
			name:     "defaults",
			periodic: &job.Periodic{Crons: crons, Enabled: new(true)},
			want:     &job.Periodic{Crons: crons, TimeZone: new("UTC"), ProhibitOverlap: new(false)},
		},
		{
			name:     "as written",
			periodic: &job.Periodic{Crons: crons, TimeZone: new("Europe/Berlin"), ProhibitOverlap: new(true)},
			want:     &job.Periodic{Crons: crons, TimeZone: new("Europe/Berlin"), ProhibitOverlap: new(true)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, Schedule(tt.periodic)); diff != "" {
				t.Errorf("Schedule() (-want +got):\n%s", diff)
			}
		})
	}
}
