// -------------------------------------------------------------------------------
// Agent Metrics
//
// Author: Alex Freidah
//
// The agent's own families: whether it holds a session with its server, and
// how often connecting and reporting its workloads failed.
// -------------------------------------------------------------------------------

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// agentMetrics are the agent's families.
type agentMetrics struct {
	Connected       prometheus.Gauge
	ConnectFailures prometheus.Counter
	ReportFailures  prometheus.Counter
}

// newAgentMetrics registers the agent families.
func newAgentMetrics(f families) agentMetrics {
	return agentMetrics{
		Connected: f.gauge("vagabond_agent_connected",
			"1 while the agent holds a session with its server."),
		ConnectFailures: f.counter("vagabond_agent_connect_failures_total",
			"Sessions with the server that could not be opened or registered."),
		ReportFailures: f.counter("vagabond_agent_report_failures_total",
			"Reports of the node's workloads to the server that failed."),
	}
}
