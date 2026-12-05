// -------------------------------------------------------------------------------
// Metrics Tests
//
// Author: Alex Freidah
//
// A gauge set read when scraped, an upkeep run moving its last success and
// failures, and two telemetries registering every family apart.
// -------------------------------------------------------------------------------

package telemetry

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// A gauge set holds nothing until watched, then what the latest watch emits.
func TestGaugeSet(t *testing.T) {
	t.Parallel()

	tel := Of(slog.New(slog.DiscardHandler), nil)
	healthy := tel.Metrics.Providers.Healthy

	if n := testutil.CollectAndCount(healthy); n != 0 {
		t.Errorf("unwatched collected %d, want none", n)
	}

	healthy.Watch(func(emit Emit) { emit(0, "lambda") })
	healthy.Watch(func(emit Emit) {
		emit(1, "lambda")
		emit(0, "cloud-run")
	})

	want := `
# HELP vagabond_provider_healthy 1 when the provider answered its last capability read, by provider.
# TYPE vagabond_provider_healthy gauge
vagabond_provider_healthy{provider="cloud-run"} 0
vagabond_provider_healthy{provider="lambda"} 1
`
	if err := testutil.CollectAndCompare(healthy, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

// A failed run adds a failure, and a success clears them and moves the last
// success.
func TestUpkeepRan(t *testing.T) {
	t.Parallel()

	upkeep := Of(slog.New(slog.DiscardHandler), nil).Metrics.Upkeep

	upkeep.Ran("claim", "failed")
	upkeep.Ran("claim", "panicked")

	if n := testutil.ToFloat64(upkeep.Failures.WithLabelValues("claim")); n != 2 {
		t.Errorf("failures = %v, want 2", n)
	}

	upkeep.Ran("claim", "ok")

	if n := testutil.ToFloat64(upkeep.Failures.WithLabelValues("claim")); n != 0 {
		t.Errorf("failures after a success = %v, want 0", n)
	}

	if testutil.ToFloat64(upkeep.LastSuccess.WithLabelValues("claim")) == 0 {
		t.Error("a success moved no last success")
	}

	if n := testutil.ToFloat64(upkeep.Runs.WithLabelValues("claim", "failed")); n != 1 {
		t.Errorf("failed runs = %v, want 1", n)
	}
}

// Two telemetries register every family on registries of their own, so
// neither counts into the other.
func TestOf_RegistriesApart(t *testing.T) {
	t.Parallel()

	first, second := Of(slog.New(slog.DiscardHandler), nil), Of(slog.New(slog.DiscardHandler), nil)
	first.Metrics.Panics.Inc()

	if n := testutil.ToFloat64(second.Metrics.Panics); n != 0 {
		t.Errorf("the second counted %v panics, want 0", n)
	}

	families, err := first.registry.Gather()
	if err != nil {
		t.Fatalf("Gather() = %v", err)
	}

	if len(families) == 0 {
		t.Error("the registry gathered nothing")
	}
}
