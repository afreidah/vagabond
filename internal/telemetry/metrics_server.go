// -------------------------------------------------------------------------------
// Server Metrics
//
// Author: Alex Freidah
//
// API requests by route, store queries and the connection pool, the upkeep
// tasks' runs and how long each has gone without success, and every connected
// node's room.
// -------------------------------------------------------------------------------

package telemetry

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// -------------------------------------------------------------------------
// HTTP
// -------------------------------------------------------------------------

// httpMetrics are the API's families.
type httpMetrics struct {
	Requests *prometheus.CounterVec
	Duration *prometheus.HistogramVec
}

// newHTTPMetrics registers the API families.
func newHTTPMetrics(f families) httpMetrics {
	return httpMetrics{
		Requests: f.counterVec("vagabond_http_requests_total",
			"API requests answered, by route pattern and status code.", "route", "code"),
		Duration: f.histogramVec("vagabond_http_request_seconds",
			"How long API requests took, by route pattern.", prometheus.DefBuckets, "route"),
	}
}

// -------------------------------------------------------------------------
// STORE
// -------------------------------------------------------------------------

// storeMetrics are the store's families.
type storeMetrics struct {
	Queries      *prometheus.HistogramVec
	QueryErrors  *prometheus.CounterVec
	WriteRetries prometheus.Counter
	Connections  *GaugeSet
}

// newStoreMetrics registers the store families.
func newStoreMetrics(f families) storeMetrics {
	return storeMetrics{
		Queries: f.histogramVec("vagabond_store_query_seconds",
			"How long store queries took, by query name.", prometheus.ExponentialBuckets(0.0005, 2, 14), "query"),
		QueryErrors: f.counterVec("vagabond_store_query_errors_total",
			"Store queries that failed, by query name.", "query"),
		WriteRetries: f.counter("vagabond_store_write_retries_total",
			"Dispatch writes the store failed and that were made again."),
		Connections: f.gaugeSet("vagabond_store_connections",
			"The store's connection pool, by state: acquired, idle, total or max.", "state"),
	}
}

// -------------------------------------------------------------------------
// UPKEEP
// -------------------------------------------------------------------------

// upkeepMetrics are the upkeep tasks' families.
type upkeepMetrics struct {
	Runs        *prometheus.CounterVec
	LastSuccess *prometheus.GaugeVec
	Failures    *prometheus.GaugeVec
}

// newUpkeepMetrics registers the upkeep families.
func newUpkeepMetrics(f families) upkeepMetrics {
	return upkeepMetrics{
		Runs: f.counterVec("vagabond_upkeep_runs_total",
			"Upkeep task runs, by task and result: ok, failed or panicked.", "task", "result"),
		LastSuccess: f.gaugeVec("vagabond_upkeep_last_success_timestamp_seconds",
			"When each upkeep task last succeeded, as a Unix time.", "task"),
		Failures: f.gaugeVec("vagabond_upkeep_consecutive_failures",
			"Runs of each upkeep task that failed since its last success.", "task"),
	}
}

// Ran records one run of task ending in result: a success moves its last
// success to now and clears its failures, anything else adds one.
func (u upkeepMetrics) Ran(task, result string) {
	u.Runs.WithLabelValues(task, result).Inc()

	if result == "ok" {
		u.LastSuccess.WithLabelValues(task).Set(float64(time.Now().Unix()))
		u.Failures.WithLabelValues(task).Set(0)

		return
	}

	u.Failures.WithLabelValues(task).Inc()
}

// -------------------------------------------------------------------------
// NODES
// -------------------------------------------------------------------------

// nodeMetrics are the server's families for connected agent nodes.
type nodeMetrics struct {
	Connected *GaugeSet
	CPU       *GaugeSet
	Memory    *GaugeSet
	Workloads *GaugeSet
}

// newNodeMetrics registers the node families.
func newNodeMetrics(f families) nodeMetrics {
	return nodeMetrics{
		Connected: f.gaugeSet("vagabond_nodes_connected",
			"Agent nodes connected to this server, by pool.", "pool"),
		CPU: f.gaugeSet("vagabond_node_cpu_millicores",
			"A connected node's CPU, by kind: capacity, or free after its workloads and reservations.",
			"node", "pool", "kind"),
		Memory: f.gaugeSet("vagabond_node_memory_bytes",
			"A connected node's memory, by kind: capacity, or free after its workloads and reservations.",
			"node", "pool", "kind"),
		Workloads: f.gaugeSet("vagabond_node_workloads",
			"Workloads a connected node last reported holding.", "node", "pool"),
	}
}
