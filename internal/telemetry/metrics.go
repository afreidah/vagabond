// -------------------------------------------------------------------------------
// Metrics
//
// Author: Alex Freidah
//
// Every Prometheus metric Vagabond keeps, on one registry per Telemetry. The
// families are split by area across metrics_<area>.go; this file holds the
// set, the constructors each area builds with, and the gauge family read
// when scraped. Every name is vagabond_<area>_<noun>, ending _total for a
// counter, and _seconds or _bytes for a unit.
// -------------------------------------------------------------------------------

package telemetry

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/afreidah/vagabond/internal/version"
)

// -------------------------------------------------------------------------
// METRICS
// -------------------------------------------------------------------------

// Metrics is every family by area. The server counts most of them and the
// agent its own; a process exposes only the ones it counted.
type Metrics struct {
	HTTP       httpMetrics
	Dispatch   dispatchMetrics
	Proxy      proxyMetrics
	Providers  providerMetrics
	JobPlugins jobPluginMetrics
	Store      storeMetrics
	Upkeep     upkeepMetrics
	Nodes      nodeMetrics
	Agent      agentMetrics
	Panics     prometheus.Counter

	ConnectionsRefused *prometheus.CounterVec
}

// newMetrics registers every family on reg, with the Go runtime's and the
// process's own and the build's version.
func newMetrics(reg *prometheus.Registry) *Metrics {
	f := families{reg}

	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	f.gaugeVec("vagabond_build_info", "The running build, by version; always 1.", "version").
		WithLabelValues(version.String()).Set(1)

	return &Metrics{
		HTTP:       newHTTPMetrics(f),
		Dispatch:   newDispatchMetrics(f),
		Proxy:      newProxyMetrics(f),
		Providers:  newProviderMetrics(f),
		JobPlugins: newJobPluginMetrics(f),
		Store:      newStoreMetrics(f),
		Upkeep:     newUpkeepMetrics(f),
		Nodes:      newNodeMetrics(f),
		Agent:      newAgentMetrics(f),
		Panics:     f.counter("vagabond_panics_recovered_total", "Panics recovered without ending the process."),

		ConnectionsRefused: f.counterVec("vagabond_connections_refused_total",
			"Connections closed as accepted because their client IP held too many, by listener setting.", "listener"),
	}
}

// -------------------------------------------------------------------------
// CONSTRUCTORS
// -------------------------------------------------------------------------

// families registers each family it builds on one registry.
type families struct {
	reg *prometheus.Registry
}

// counter registers a counter.
func (f families) counter(name, help string) prometheus.Counter {
	c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
	f.reg.MustRegister(c)

	return c
}

// counterVec registers a counter family partitioned by labels.
func (f families) counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	f.reg.MustRegister(c)

	return c
}

// gauge registers a gauge.
func (f families) gauge(name, help string) prometheus.Gauge {
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: help})
	f.reg.MustRegister(g)

	return g
}

// gaugeVec registers a gauge family partitioned by labels.
func (f families) gaugeVec(name, help string, labels ...string) *prometheus.GaugeVec {
	g := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
	f.reg.MustRegister(g)

	return g
}

// histogramVec registers a histogram family over buckets, partitioned by
// labels.
func (f families) histogramVec(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
	f.reg.MustRegister(h)

	return h
}

// gaugeSet registers a gauge family read when scraped.
func (f families) gaugeSet(name, help string, labels ...string) *GaugeSet {
	g := &GaugeSet{desc: prometheus.NewDesc(name, help, labels, nil)}
	f.reg.MustRegister(g)

	return g
}

// -------------------------------------------------------------------------
// GAUGE SETS
// -------------------------------------------------------------------------

// Emit hands a gauge set one value with its labels, in the family's order.
type Emit func(value float64, labels ...string)

// GaugeSet is a gauge family whose values are read when Prometheus scrapes,
// from the function Watch gives it, so a value kept elsewhere, such as a
// node's room, is never copied into a metric to go stale. It holds nothing
// until watched.
type GaugeSet struct {
	desc *prometheus.Desc

	mu   sync.Mutex
	read func(emit Emit)
}

// Watch makes read the source of the family's values, replacing any before.
// read emits each value once per label set.
func (g *GaugeSet) Watch(read func(emit Emit)) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.read = read
}

// Describe sends the family's one description.
func (g *GaugeSet) Describe(ch chan<- *prometheus.Desc) {
	ch <- g.desc
}

// Collect sends every value the watched function emits.
func (g *GaugeSet) Collect(ch chan<- prometheus.Metric) {
	g.mu.Lock()
	read := g.read
	g.mu.Unlock()

	if read == nil {
		return
	}

	read(func(value float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(g.desc, prometheus.GaugeValue, value, labels...)
	})
}
