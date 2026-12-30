---
title: "Telemetry"
seoTitle: "Telemetry: Prometheus Metrics, OpenTelemetry Traces and Profiles"
description: "The flags that turn on metrics, traces and profiles for the server and agent, every metric family and its labels, which work is traced and how its spans nest, sampling, linking a trace to its log lines, and the Grafana dashboard."
weight: 455
---

The server and the agent each build their telemetry once from their flags,
in `internal/telemetry`, and hand it to every component: the logger
([Logging](logging.md)), Prometheus metrics, and OpenTelemetry traces.
Metrics and traces are off until a flag names where to serve or send them.

## Flags

`vagabond server` and `vagabond agent` both take them, beside `-log-level` and
`-log-json`.

| Flag | Default | Description |
|---|---|---|
| `-telemetry-bind <addr>` | off | Serve Prometheus metrics at `/metrics` on this address, apart from the API and the agent listener. An agent also serves its health at `/v1/health` there ([Health endpoint](agent.md#health-endpoint)) |
| `-pprof` | off | Serve Go's profiles under `/debug/pprof/` on the `-telemetry-bind` address too |
| `-trace-endpoint <url>` | off | Send traces to this OTLP gRPC collector. `http://` sends plain text; `https://` sends TLS, verified against the system's roots |
| `-trace-sample-rate <rate>` | `1` | The share of traces kept, from 0 to 1 |

```bash
vagabond server -config /etc/vagabond.d -log-json \
  -telemetry-bind 0.0.0.0:9464 -trace-endpoint http://tempo.service.consul:4317
```

Refused before anything starts:

| Message | Cause |
|---|---|
| `-pprof needs -telemetry-bind, the address pprof is served on` | `-pprof` without an address |
| `-trace-endpoint "tempo:4317" is not a URL with http:// for plain text or https:// for TLS, such as http://tempo:4317` | A collector without a scheme, or not a URL |
| `invalid value "2" for flag -trace-sample-rate: use a number from 0 to 1` | A rate outside 0 to 1 |
| `listening for telemetry on <addr>: ...` | The address is taken, or not one this machine has |

A collector that does not answer is not a failure. Spans are sent in
batches; a batch the collector does not take is dropped, and the process
carries on. When the process stops, spans still waiting get 5 seconds to go.

## Metrics

`/metrics` takes no API token and no client certificate, so Prometheus can
scrape it without either. Bind it where only Prometheus reaches it.

```yaml
scrape_configs:
  - job_name: vagabond
    static_configs:
      - targets: ["vagabond.example.com:9464"]
```

Every family is named `vagabond_<area>_<noun>`. A counter ends `_total`, and
a value in a unit ends with it, such as `_seconds` or `_bytes`. No label
carries a dispatch or execution ID, which would make a series per run. The
Go runtime's `go_*` families and the process's `process_*` families are
served too.

Each process serves every family. A family with labels shows nothing where
it is not counted, and one without reads 0, such as
`vagabond_agent_connected` on the server.

### Process

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_build_info` | gauge | `version` | Always 1; the running build |
| `vagabond_panics_recovered_total` | counter | | Panics recovered without ending the process; the log says where ([Logging](logging.md)) |
| `vagabond_connections_refused_total` | counter | `listener` | Connections closed as accepted because their client IP already held 100 on that listener, by its setting: `bind`, `agent_bind` or `peer_bind` ([Limits](deployment.md#limits)) |

The server sets the Go memory limit from its host's and cgroups' memory, and
`go_gc_gomemlimit_bytes` reads it; without one it reads the largest 64-bit
integer.

### API

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_http_requests_total` | counter | `route`, `code` | Requests answered, by route pattern, such as `GET /v1/job/{name}`, and status code. A request no route matched is `unmatched` |
| `vagabond_http_request_seconds` | histogram | `route` | How long requests took. A followed output stream counts for as long as it stayed open |

### Dispatches

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_dispatch_running` | gauge | | Dispatches this server is running, started or resumed |
| `vagabond_dispatch_resumed_total` | counter | | Dispatches this server claimed from an owner whose lease lapsed ([Dispatch](dispatch.md#resuming)) |
| `vagabond_dispatch_finished_total` | counter | `state` | Dispatches ended: `succeeded`, `failed` or `unanswered` |
| `vagabond_dispatch_seconds` | histogram | `state` | From creation to verdict, in buckets from 1 second to 4.5 hours |
| `vagabond_execution_finished_total` | counter | `provider`, `state` | Executions ended, by terminal state: `succeeded`, `failed` or `cancelled` |
| `vagabond_execution_seconds` | histogram | `provider` | How long executions ran on their provider, in the same buckets |
| `vagabond_attempt_total` | counter | `provider`, `outcome` | Attempts on a candidate: `answered`; `refused`, its quota or node room turned down; `rerouted` to the next candidate; or `failed`, ending the task |
| `vagabond_admission_rejections_total` | counter | `provider`, `reason` | Providers admission turned down for a task, by [reason code](scheduling.md#reason-codes) |

### Proxy

The requests the server's [proxy](configuration.md#proxy-block) took for
services. They are not counted in the API's families.

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_proxy_requests_total` | counter | `namespace`, `service`, `provider`, `code` | Requests answered, by service, the provider that answered, empty when none did, and status code. A request for a hostname no service answers at counts with all three names empty and `code` `404` |
| `vagabond_proxy_request_seconds` | histogram | `namespace`, `service` | How long the proxy took to answer, until the response ended, so a streamed response counts for as long as it streamed. Not observed for a hostname no service answers at |
| `vagabond_proxy_attempts_total` | counter | `provider`, `outcome` | Attempts to send a request to a provider: `answered`; `refused`, its pools holding no room for a new [block](quotas.md#blocks); or `failed` before any response, passing the request to the next provider |
| `vagabond_proxy_cold_starts_total` | counter | `provider` | Requests that found a deployment idle, by the proxy's [estimate](quotas.md#what-a-service-is-charged) rather than the platform's report |

### Providers

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_provider_call_seconds` | histogram | `provider`, `call` | How long calls to a provider took: `submit`, `status`, `result`, `cancel`, `release` or `capture_logs`. A synchronous provider's `submit` lasts the whole run, and `capture_logs` as long as the output streams |
| `vagabond_provider_call_errors_total` | counter | `provider`, `call`, `class` | Calls that failed, by failure class: `infrastructure` or `internal` |
| `vagabond_provider_healthy` | gauge | `provider` | 1 when the provider answered its last capability read |
| `vagabond_provider_enabled` | gauge | `provider` | 1 when it is enabled in configuration and not disabled through the API |
| `vagabond_quota_used` | gauge | `provider`, `pool`, `meter` | What the provider's own pool has charged in its current period, in the unit its limit is written in, such as vCPU-seconds ([Quotas](quotas.md)) |
| `vagabond_quota_limit` | gauge | `provider`, `pool`, `meter` | The pool's limit per period, in the same unit |

A namespace's share of a provider is not exported, only the provider's own
pools.

### Job plugins

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_job_plugin_call_seconds` | histogram | `plugin`, `call` | How long calls to a [job plugin](job-plugins.md) took, `call` being `describe`, `mutate`, `validate` or `fetch` |
| `vagabond_job_plugin_call_errors_total` | counter | `plugin`, `call` | Calls that got no usable answer, under either `failure_policy`, and fetches that failed |
| `vagabond_job_plugin_refusals_total` | counter | `plugin` | Jobs a plugin refused |

### Store

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_store_query_seconds` | histogram | `query` | How long queries took, by the name the query has in the code, such as `ClaimDispatches`; `other` for migrations and the rest |
| `vagabond_store_query_errors_total` | counter | `query` | Queries that failed |
| `vagabond_store_write_retries_total` | counter | | Dispatch writes the store failed and that were made again ([Dispatch](dispatch.md#store-outage)) |
| `vagabond_store_connections` | gauge | `state` | The connection pool: `acquired`, `idle`, `total` and `max`. Absent with `-dev` |

### Upkeep

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_upkeep_runs_total` | counter | `task`, `result` | Runs of each task: `ok`, `failed` or `panicked` |
| `vagabond_upkeep_last_success_timestamp_seconds` | gauge | `task` | When each task last succeeded, as a Unix time. Absent until it first does |
| `vagabond_upkeep_consecutive_failures` | gauge | `task` | Runs that failed since the task's last success |

`task` is one of `capabilities`, `usage`, `disabled`, `reap`, `claim`, `gc`,
`launch`, `deploy`, with a `vault` block `keys`, with a `proxy` block
`routes`, and, once a `SIGHUP` reloads the TLS certificates, `certificates`
([Background services](background-services.md)). A collection run through
`POST /v1/system/gc` is counted as a request, not under `gc`.

### Nodes

The server's view of its connected agents.

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_nodes_connected` | gauge | `pool` | Nodes connected to this server, by pool. Its scrape's `instance` names the server, not the nodes |
| `vagabond_node_cpu_millicores` | gauge | `node`, `pool`, `kind` | A node's CPU: `capacity`, or `free` after its workloads and reservations. A reservation can take `free` below zero |
| `vagabond_node_memory_bytes` | gauge | `node`, `pool`, `kind` | A node's memory, the same way |
| `vagabond_node_workloads` | gauge | `node`, `pool` | Workloads the node last reported holding |

### Agent

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `vagabond_agent_connected` | gauge | | 1 while the agent holds a session with its server |
| `vagabond_agent_connect_failures_total` | counter | | Sessions that could not be opened or registered |
| `vagabond_agent_report_failures_total` | counter | | Reports of the node's workloads that failed |

### Read when scraped

The provider, quota, node and connection pool gauges are read from what the
server holds at the moment Prometheus scrapes, never copied into a metric
ahead of time, so none goes stale between scrapes.

### Worth alerting on

| Condition | Expression |
|---|---|
| Quota usage stopped refreshing | `time() - vagabond_upkeep_last_success_timestamp_seconds{task="usage"} > 120` |
| An upkeep task keeps failing | `vagabond_upkeep_consecutive_failures > 3` |
| The last certificate reload failed, so the old pair runs on to its expiry | `vagabond_upkeep_consecutive_failures{task="certificates"} > 0` |
| Dispatches end without an answer | `increase(vagabond_dispatch_finished_total{state="unanswered"}[30m]) > 0` |
| A service has no provider that can answer | `increase(vagabond_proxy_requests_total{code="503"}[5m]) > 0` |
| A pool is nearly spent | `vagabond_quota_used / vagabond_quota_limit > 0.9` |
| A provider is unhealthy | `vagabond_provider_healthy == 0` |
| A job plugin is not answering | `increase(vagabond_job_plugin_call_errors_total[5m]) > 0` |
| A pool has no nodes | `absent(vagabond_nodes_connected{pool="homelab"})` |
| An agent lost its server | `vagabond_agent_connected == 0` |
| The store is slow | `histogram_quantile(0.95, sum by (le) (rate(vagabond_store_query_seconds_bucket[5m]))) > 0.5` |
| A panic was recovered | `increase(vagabond_panics_recovered_total[1h]) > 0` |
| A server is refusing runs at its `max_dispatches` | `increase(vagabond_http_requests_total{route=~"POST /v1/job(s/run\|/.*/dispatch)",code="503"}[15m]) > 0` |
| One client is holding 100 connections | `increase(vagabond_connections_refused_total[15m]) > 0` |
| The heap is near the Go memory limit | `go_memstats_heap_inuse_bytes / (go_gc_gomemlimit_bytes < 1e15) > 0.8` |

## Traces

Spans go to the collector over OTLP gRPC. The server's carry
`service.name=vagabond-server` and the agent's `vagabond-agent`, both with
the build as `service.version`.

### Where a trace starts

| Root span | Starts when |
|---|---|
| The route that answered, such as `POST /v1/jobs/run` | An API request arrives, every route but `/v1/health`, which whatever watches the server asks every few seconds. A request carrying a `traceparent` header continues that trace |
| `dispatch` | A dispatch starts, from a request or a periodic schedule. It is a trace of its own, linked to the request that started it, since a run outlives its request |
| `dispatch.resume` | The server claims a dispatch whose owner's lease lapsed |
| `proxy <service>.<namespace>` | A request reaches the proxy at a hostname a service answers at. A request carrying a `traceparent` header continues that trace. Under it are the store queries reserving and settling the [blocks](quotas.md#blocks) it rolls, and on a pool the calls to a node's agent that start an instance and check it |

An outbound call made outside a trace starts none: an upkeep pass reading the
store, an agent reporting its workloads. So the collector holds work rather
than polling.

### How a dispatch's spans nest

```text
dispatch                        vagabond.dispatch_id, vagabond.namespace, vagabond.job
  task                          vagabond.task
    store.<query>               reserving quota and recording the execution
    execution                   vagabond.execution_id, .task, .provider, .node, .attempt
      vault.login               with a vault block, then vault.read per secret and vault.revoke unless one leased
      cache.resolve             with a cache block, on a provider with provider.caches
      provider.submit           the submission; on a pool, the call to the node's agent
        vagabond.agent.v1.AgentExecutions/Submit    the agent's own span, in the agent's service
      provider.capture_logs     while the output streams
      provider.status           one per poll, every 2 to 15 seconds
      provider.result
      store.<query>             settling quota and saving the record
      provider.release
```

- A call to a provider, Vault, the cache bucket or the store is a client span
  carrying `peer.service`: the provider's configured name, `vault`, `s3` or
  `postgres`. The collector's service graph draws an edge to each. A
  `POST /v1/system/gc` holds a `cache.prune` span the same way; the hourly
  pass starts no trace.
- A request that registers, dispatches, runs or plans a job holds a
  `job_plugin.describe`, `job_plugin.mutate` or `job_plugin.validate` client
  span for each call to a [job plugin](job-plugins.md), its `peer.service` the
  plugin's declared name, with the gRPC client span beneath it. A submission
  reading a plugin's secret holds a `job_plugin.fetch` span the same way.
- A span that ends in an error is marked failed with it. A panic ends its
  span failed as `panicked`.
- Each span is sent when it ends. A run's steps show up while it runs; the
  `dispatch` and `execution` spans arrive when the run ends.
- Storing output every second and renewing the dispatch's lease are left out:
  they would fill a long run's trace with the same span.
- Not traced: vagabond-firecracker's calls, the agent's calls to containerd,
  its cache downloads and uploads, and the task's own work.

### Sampling

`-trace-sample-rate` decides for a span with no parent: at `0.25`, one root
in four is kept. A span with a parent follows its parent, so a dispatch kept
is kept whole, and an agent keeps the spans of a call whose trace the server
kept.

### From a trace to its log lines

A line logged under a span carries `trace_id` and `span_id`
([Logging](logging.md#keys)), so a collector of both can go from a trace to
its lines and back. In Grafana, a Loki derived field on `trace_id` links a
line to the trace in Tempo, and Tempo's trace-to-logs queries Loki for the
trace's ID.

## Profiles

With `-pprof`, the `-telemetry-bind` address also serves Go's profiles:

| Path | Profile |
|---|---|
| `/debug/pprof/` | Index of every profile, with goroutine, heap, allocs, block, mutex and threadcreate |
| `/debug/pprof/profile?seconds=30` | CPU, over the time asked for |
| `/debug/pprof/trace?seconds=5` | Execution trace |
| `/debug/pprof/cmdline`, `/debug/pprof/symbol` | The command line, and symbol lookup for `go tool pprof` |

```bash
go tool pprof http://vagabond.example.com:9464/debug/pprof/heap
```

A profile shows the process's command line, goroutine stacks and memory
use, so pprof is off by default and should be reachable only by operators.

## Dashboard

`grafana/vagabond.json` is a Grafana dashboard over these families, reading
a Prometheus data source with the UID `prometheus`, with the scrape job
chosen from `vagabond_build_info`. Every release publishes it to the
artifact bucket as `vagabond/grafana/<version>/vagabond.json`
(`make grafana-publish`), where a deployment reads it back at the version it
runs. Its rows: overview; capacity, the running dispatches, refused runs and
connections, memory and file descriptors of each server; dispatches;
providers and quota; nodes and agents; services; job plugins; store; upkeep;
API; and the Go runtime.
