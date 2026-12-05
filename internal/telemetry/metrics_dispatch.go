// -------------------------------------------------------------------------------
// Dispatch Metrics
//
// Author: Alex Freidah
//
// Dispatches running and how they ended, each execution's verdict and run
// time, how each attempt on a candidate went, and why admission turned
// providers down.
// -------------------------------------------------------------------------------

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// longBuckets span a second to four and a half hours, for runs.
var longBuckets = prometheus.ExponentialBuckets(1, 2, 15)

// dispatchMetrics are the server's dispatch families.
type dispatchMetrics struct {
	Running    prometheus.Gauge
	Resumed    prometheus.Counter
	Finished   *prometheus.CounterVec
	Duration   *prometheus.HistogramVec
	Executions *prometheus.CounterVec
	RunTime    *prometheus.HistogramVec
	Attempts   *prometheus.CounterVec
	Rejections *prometheus.CounterVec
}

// newDispatchMetrics registers the dispatch families.
func newDispatchMetrics(f families) dispatchMetrics {
	return dispatchMetrics{
		Running: f.gauge("vagabond_dispatch_running",
			"Dispatches this server is running, started or resumed."),
		Resumed: f.counter("vagabond_dispatch_resumed_total",
			"Dispatches this server claimed from an owner whose lease lapsed."),
		Finished: f.counterVec("vagabond_dispatch_finished_total",
			"Dispatches ended, by verdict.", "state"),
		Duration: f.histogramVec("vagabond_dispatch_seconds",
			"How long dispatches ran, from creation to verdict, by verdict.", longBuckets, "state"),
		Executions: f.counterVec("vagabond_execution_finished_total",
			"Executions ended, by provider and terminal state.", "provider", "state"),
		RunTime: f.histogramVec("vagabond_execution_seconds",
			"How long executions ran on their provider, by provider.", longBuckets, "provider"),
		Attempts: f.counterVec("vagabond_attempt_total",
			"Attempts on a candidate, by provider and outcome: answered; refused its reservation; "+
				"rerouted to the next candidate; or failed, ending the task.",
			"provider", "outcome"),
		Rejections: f.counterVec("vagabond_admission_rejections_total",
			"Providers admission turned down for a task, by provider and reason.", "provider", "reason"),
	}
}
