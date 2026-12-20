// -------------------------------------------------------------------------------
// Gauges
//
// Author: Alex Freidah
//
// What the registry, ledger and connected nodes hold, read into the server's
// gauges whenever Prometheus scrapes, so a gauge never shows a copy gone
// stale: each provider's health and quota pools, and each node's room.
// -------------------------------------------------------------------------------

package server

import (
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// watch makes the providers and the connected nodes the sources of their
// gauges.
func (s *Server) watch() {
	providers, nodes := &s.tel.Metrics.Providers, &s.tel.Metrics.Nodes

	providers.Healthy.Watch(s.eachProvider(func(emit telemetry.Emit, in *scheduler.Input) {
		emit(one(in.Healthy), in.Provider)
	}))
	providers.Enabled.Watch(s.eachProvider(func(emit telemetry.Emit, in *scheduler.Input) {
		emit(one(in.Enabled && in.Disabled == nil), in.Provider)
	}))
	providers.QuotaUsed.Watch(s.eachProvider(func(emit telemetry.Emit, in *scheduler.Input) {
		for _, p := range in.Quota.Total.Limits.Pools() {
			emit(p.Meter.Natural(in.Quota.Total.Usage[p.Name]), in.Provider, p.Name, string(p.Meter))
		}
	}))
	providers.QuotaLimit.Watch(s.eachProvider(func(emit telemetry.Emit, in *scheduler.Input) {
		for _, p := range in.Quota.Total.Limits.Pools() {
			emit(p.Meter.Natural(p.Limit), in.Provider, p.Name, string(p.Meter))
		}
	}))

	nodes.Connected.Watch(func(emit telemetry.Emit) {
		pools := make(map[string]int)
		for _, c := range s.nodeConns.Local() {
			pools[c.Node.GetPool()]++
		}

		for pool, n := range pools {
			emit(float64(n), pool)
		}
	})
	nodes.CPU.Watch(s.eachNode(func(emit telemetry.Emit, n *agentrpc.NodeRegisterRequest, cpu, _ int64) {
		emit(float64(n.GetCapacity().GetCpu()), n.GetName(), n.GetPool(), "capacity")
		emit(float64(cpu), n.GetName(), n.GetPool(), "free")
	}))
	nodes.Memory.Watch(s.eachNode(func(emit telemetry.Emit, n *agentrpc.NodeRegisterRequest, _, memory int64) {
		emit(float64(n.GetCapacity().GetMemory()<<20), n.GetName(), n.GetPool(), "capacity")
		emit(float64(memory<<20), n.GetName(), n.GetPool(), "free")
	}))
	nodes.Workloads.Watch(s.eachNode(func(emit telemetry.Emit, n *agentrpc.NodeRegisterRequest, _, _ int64) {
		emit(float64(len(n.GetHeld())), n.GetName(), n.GetPool())
	}))
}

// eachProvider reads every provider's admission input, with its own quota
// pools' usage, and hands each to read.
func (s *Server) eachProvider(read func(emit telemetry.Emit, in *scheduler.Input)) func(telemetry.Emit) {
	return func(emit telemetry.Emit) {
		inputs := s.registry.Inputs(job.DefaultNamespace, s.ledger.Standing)

		for i := range inputs {
			read(emit, &inputs[i])
		}
	}
}

// eachNode passes read each local node's latest report, with the room it has
// left after reservations, in millicores and MiB. Nodes on other servers are
// left to those servers' gauges, so a cluster counts each node once.
func (s *Server) eachNode(
	read func(emit telemetry.Emit, n *agentrpc.NodeRegisterRequest, cpu, memory int64),
) func(telemetry.Emit) {
	return func(emit telemetry.Emit) {
		for _, c := range s.nodeConns.Local() {
			cpu, memory := s.nodeConns.Free(c.Node.GetName())
			read(emit, c.Node, cpu, memory)
		}
	}
}

// one is 1 for true and 0 for false.
func one(b bool) float64 {
	if b {
		return 1
	}

	return 0
}
