// -------------------------------------------------------------------------------
// Proxy Metrics
//
// Author: Alex Freidah
//
// The requests the proxy answered for services, how long they took, how each
// attempt on a provider went, and the cold starts its estimate counted.
// -------------------------------------------------------------------------------

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// proxyMetrics are the server's proxy families.
type proxyMetrics struct {
	Requests   *prometheus.CounterVec
	Duration   *prometheus.HistogramVec
	Attempts   *prometheus.CounterVec
	ColdStarts *prometheus.CounterVec
}

// newProxyMetrics registers the proxy families.
func newProxyMetrics(f families) proxyMetrics {
	return proxyMetrics{
		Requests: f.counterVec("vagabond_proxy_requests_total",
			"Requests the proxy answered, by namespace, service, the provider that answered, empty when "+
				"none did, and status.", "namespace", "service", "provider", "code"),
		Duration: f.histogramVec("vagabond_proxy_request_seconds",
			"How long the proxy took to answer, by namespace and service.", prometheus.DefBuckets,
			"namespace", "service"),
		Attempts: f.counterVec("vagabond_proxy_attempts_total",
			"Attempts to send a request to a provider, by provider and outcome: answered; refused, its "+
				"pools holding no room; or failed before answering, passing it to the next.",
			"provider", "outcome"),
		ColdStarts: f.counterVec("vagabond_proxy_cold_starts_total",
			"Requests that found a deployment cold, by provider, as the proxy estimates it.", "provider"),
	}
}
