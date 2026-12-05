// -------------------------------------------------------------------------------
// Gauges Tests
//
// Author: Alex Freidah
//
// Scraped, a connected node reads its pool, room and workloads, a provider
// its health, and a provider's quota pools their use and limit.
// -------------------------------------------------------------------------------

package server

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// inputsOnly is a registry that answers only Inputs, with in.
type inputsOnly struct {
	serverRegistry

	in []scheduler.Input
}

// Inputs returns the fixed inputs, whatever the namespace and usage.
func (r inputsOnly) Inputs(string, func(string, string) (quota.PoolUsage, quota.PoolUsage)) []scheduler.Input {
	return r.in
}

// noUsage is a ledger that answers only PoolUsage, with nothing charged.
type noUsage struct {
	serverLedger
}

// PoolUsage reports nothing charged.
func (noUsage) PoolUsage(string, string) (total, share quota.PoolUsage) {
	return nil, nil
}

// A connected node reads its pool, its capacity and room in millicores and
// bytes, and its workloads, and the pool provider over it reads healthy and
// enabled.
func TestGauges_Nodes(t *testing.T) {
	conns := nodes.New(nil)
	tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)

	reg, led := configured(t, `provider "homelab" { type = "containerd" }`, registry.WithNodes(conns))
	srv := New(reg, led, memory.NewExecutions(), memory.NewJobs(), memory.NewProviders(), tel, WithNodes(conns))

	agents := serveOn(t, srv, testkit.Loopback(t))
	agents.connect(t, "box1", finishing())
	agents.node(t, "box1")

	node := "node=box1,pool=homelab"
	m := tel.Metrics
	want := map[*telemetry.GaugeSet]map[string]float64{
		m.Nodes.Connected:   {"pool=homelab": 1},
		m.Nodes.CPU:         {"kind=capacity," + node: 4000, "kind=free," + node: 4000},
		m.Nodes.Memory:      {"kind=capacity," + node: 8192 << 20, "kind=free," + node: 8192 << 20},
		m.Nodes.Workloads:   {node: 0},
		m.Providers.Healthy: {"provider=homelab": 1},
		m.Providers.Enabled: {"provider=homelab": 1},
	}

	for set, values := range want {
		if diff := cmp.Diff(values, scraped(t, set)); diff != "" {
			t.Errorf("scraped (-want +got):\n%s", diff)
		}
	}
}

// A provider's own quota pools read what they charged and their limit, in
// the unit the limit is written in.
func TestGauges_Quota(t *testing.T) {
	tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)
	in := meteredInput(t, quota.PoolUsage{"cpu": 250 * baseVCPUSecond})

	s := &Server{registry: inputsOnly{in: []scheduler.Input{*in}}, ledger: noUsage{}, tel: tel, nodeConns: nodes.New(nil)}
	s.watch()

	cpu, memory := "meter=cpu_seconds,pool=cpu,provider=gcp", "meter=gb_seconds,pool=memory,provider=gcp"

	if diff := cmp.Diff(map[string]float64{cpu: 250, memory: 0}, scraped(t, tel.Metrics.Providers.QuotaUsed)); diff != "" {
		t.Errorf("used (-want +got):\n%s", diff)
	}

	if diff := cmp.Diff(map[string]float64{cpu: 1000, memory: 2000}, scraped(t, tel.Metrics.Providers.QuotaLimit)); diff != "" {
		t.Errorf("limit (-want +got):\n%s", diff)
	}
}

// scraped is every value set reads, keyed by its labels as name=value in name
// order, joined with commas.
func scraped(t *testing.T, set *telemetry.GaugeSet) map[string]float64 {
	t.Helper()

	ch := make(chan prometheus.Metric, 64)
	set.Collect(ch)
	close(ch)

	out := make(map[string]float64)

	for metric := range ch {
		var m dto.Metric
		if err := metric.Write(&m); err != nil {
			t.Fatalf("Write() = %v", err)
		}

		labels := make([]string, 0, len(m.GetLabel()))
		for _, l := range m.GetLabel() {
			labels = append(labels, l.GetName()+"="+l.GetValue())
		}

		out[strings.Join(labels, ",")] = m.GetGauge().GetValue()
	}

	return out
}
