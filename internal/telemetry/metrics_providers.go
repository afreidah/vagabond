// -------------------------------------------------------------------------------
// Provider Metrics
//
// Author: Alex Freidah
//
// Each call dispatch makes to a provider, how long it took and whether it
// failed, and what the registry and ledger say of each provider when
// scraped: healthy, enabled, and each quota pool's use against its limit.
// -------------------------------------------------------------------------------

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// callBuckets span ten milliseconds to forty minutes, since a synchronous
// provider answers its submit only once the task is done.
var callBuckets = prometheus.ExponentialBuckets(0.01, 4, 10)

// providerMetrics are the server's provider families.
type providerMetrics struct {
	Calls      *prometheus.HistogramVec
	CallErrors *prometheus.CounterVec
	Healthy    *GaugeSet
	Enabled    *GaugeSet
	QuotaUsed  *GaugeSet
	QuotaLimit *GaugeSet
}

// newProviderMetrics registers the provider families.
func newProviderMetrics(f families) providerMetrics {
	return providerMetrics{
		Calls: f.histogramVec("vagabond_provider_call_seconds",
			"How long calls to a provider took, by provider and call.", callBuckets, "provider", "call"),
		CallErrors: f.counterVec("vagabond_provider_call_errors_total",
			"Calls to a provider that failed, by provider, call and failure class.", "provider", "call", "class"),
		Healthy: f.gaugeSet("vagabond_provider_healthy",
			"1 when the provider answered its last capability read, by provider.", "provider"),
		Enabled: f.gaugeSet("vagabond_provider_enabled",
			"1 when the provider is enabled in configuration and not disabled through the API, by provider.",
			"provider"),
		QuotaUsed: f.gaugeSet("vagabond_quota_used",
			"What a provider's own quota pool has charged in its current period, in the unit its limit is written in.",
			"provider", "pool", "meter"),
		QuotaLimit: f.gaugeSet("vagabond_quota_limit",
			"A provider's own quota pool's limit per period, in the unit it is written in.",
			"provider", "pool", "meter"),
	}
}
