// -------------------------------------------------------------------------------
// Job Plugin Metrics
//
// Author: Alex Freidah
//
// The calls the server made to job plugins, how long they took, the ones that
// got no usable answer, and the jobs the plugins refused.
// -------------------------------------------------------------------------------

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// jobPluginMetrics are the server's job plugin families.
type jobPluginMetrics struct {
	Calls      *prometheus.HistogramVec
	CallErrors *prometheus.CounterVec
	Refusals   *prometheus.CounterVec
}

// newJobPluginMetrics registers the job plugin families.
func newJobPluginMetrics(f families) jobPluginMetrics {
	return jobPluginMetrics{
		Calls: f.histogramVec("vagabond_job_plugin_call_seconds",
			"How long calls to a job plugin took, by plugin and call.", prometheus.DefBuckets, "plugin", "call"),
		CallErrors: f.counterVec("vagabond_job_plugin_call_errors_total",
			"Calls to a job plugin that got no usable answer, by plugin and call.", "plugin", "call"),
		Refusals: f.counterVec("vagabond_job_plugin_refusals_total",
			"Submitted jobs a job plugin refused, by plugin.", "plugin"),
	}
}
