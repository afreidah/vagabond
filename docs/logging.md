---
title: "Logging"
seoTitle: "Logging: Format, Components, Fields and Messages"
description: "How the server and agent log: text or JSON, the component every line names, the IDs a dispatch's and an execution's lines carry, the standard keys, every message by level, the audit log, and the conventions the code follows."
weight: 450
---

The server and the agent write their logs to standard error through one
logger, built from two flags by `internal/telemetry` alongside the metrics and
traces on [Telemetry](telemetry.md). Every line names the part of Vagabond
that wrote it, a line about a dispatch or an execution carries its IDs
wherever in the code it was written, and a line logged under a span carries
the span's trace.

## Output

| Flag | Default | Description |
|---|---|---|
| `-log-level <level>` | `info` | `debug`, `info`, `warn` or `error`, in any case. Lines below it are not written |
| `-log-json` | off | One JSON object per line in place of `key=value` text |

Both `vagabond server` and `vagabond agent` take them. Any other level is
refused before anything starts:

```text
invalid value "loud" for flag -log-level: use debug, info, warn or error
```

Text, the default:

```text
time=2026-11-25T03:25:46.382-08:00 level=INFO msg=serving component=server listen_addr=127.0.0.1:4747 tls=false
time=2026-11-25T03:25:47.381-08:00 level=DEBUG msg=request component=server method=GET path=/v1/health status=200 duration=1.204ms
```

The same lines with `-log-json`:

```json
{"time":"2026-11-25T03:10:43.16853131-08:00","level":"INFO","msg":"serving","component":"server","listen_addr":"127.0.0.1:4747","tls":false}
{"time":"2026-11-25T03:10:44.678098135-08:00","level":"DEBUG","msg":"request","component":"server","method":"GET","path":"/v1/health","status":200,"duration":"1.204ms"}
```

- `level` is `DEBUG`, `INFO`, `WARN` or `ERROR`; `msg` is the message.
- A line logged under a span ends with its `trace_id` and `span_id`, with or
  without a trace collector, so a trace leads to its lines
  ([Telemetry](telemetry.md#from-a-trace-to-its-log-lines)).
- A duration is written as text, such as `1.5s`, in both formats.
- An error is written as its message.
- The HTTP server's own errors, mostly failed TLS handshakes, are written at
  `debug` under `component=server`.

**Not in this format:**

| Lines | Written by | Format |
|---|---|---|
| Startup errors, configuration diagnostics, `-dev` and provider warnings | The CLI, before the logger starts | Plain text |
| vagabond-firecracker's own lines, on the agent's standard error | The daemon, at the agent's `-log-level` | Its own text ([Firecracker](firecracker.md#logging)) |
| gRPC's errors about agent sessions | gRPC's own logger | Plain text |
| containerd's warning when it skips an image label in its reserved namespace | containerd's client library | Its own text |

## Components

Every line carries `component`, the part of Vagabond that wrote it:

| `component` | Writes about | Package |
|---|---|---|
| `server` | The API, upkeep tasks, periodic launches, service deployments, and each dispatch starting, resuming and finishing | `internal/server` |
| `audit` | Each API request that changes something, and each one refused ([Audit log](#audit-log)) | `internal/server` |
| `proxy` | Providers that failed to answer a request for a service | `internal/proxy` |
| `dispatch` | Store writes retried, output capture, provider releases, abandoned dispatches | `internal/dispatch` |
| `render` | A task's Vault token that could not be revoked after its secrets and templates rendered | `internal/render` |
| `submission` | What each job plugin described, jobs a plugin refused, and plugins skipped | `internal/submission` |
| `nodes` | Agent connections to the server: serving, registering, disconnecting; and connections between joined servers | `internal/nodes` |
| `agent` | The agent's node, its connection to the server, and the service instances it stops; every line also carries `node` and `server_addr` | `internal/agent` |
| `executor` | The containerd and Firecracker executors on a node: trimming logs, removing unused images, and caches that could not be set aside to save | `internal/agent/executor` |
| `cache` | Restoring and saving workloads' [caches](job-specification.md#cache-block) on a node | `internal/agent/cache` |
| `telemetry` | The metrics listener, on the server and the agent | `internal/telemetry` |

## Context fields

A dispatch's and an execution's IDs are set once, on the context the work runs
on, and every line logged with that context carries them, including lines
written in another package:

| Fields | Set by | Carried by |
|---|---|---|
| `dispatch_id`, `namespace`, `job`, `job_version` | The server, where it launches or resumes a dispatch | Every line about the dispatch: the server's, the dispatcher's, its lease renewal's, and each execution's |
| `execution_id`, `task`, `provider`, `attempt`, and `node` on a pool | The dispatcher, as an execution's runner starts | Every line about the execution, its output capture included |
| `token` | The server, once a request's API token is checked | What the request's handler logs |
| `trace_id`, `span_id` | The span the line is logged under | Every line logged under a span, after the context's other fields |

```text
time=... level=WARN msg="store write failed, retrying" component=dispatch error=... dispatch_id=... namespace=default job=go-test job_version=3 execution_id=... task=test provider=homelab attempt=1 node=box1 trace_id=... span_id=...
```

Context fields come after the line's own. A job run from a file has
`job_version=0`. Lease renewal and output storing log without a span, so
their lines carry the dispatch's fields but no `trace_id`
([Telemetry](telemetry.md#how-a-dispatchs-spans-nest)).

An API request's `method` and `path` are not context fields. A dispatch
outlives the request that launched it, and its lines would carry that request
for the whole run, so request lines pass them themselves.

## Keys

| Key | Meaning |
|---|---|
| `component` | The part of Vagabond that wrote the line ([Components](#components)) |
| `dispatch_id` | A dispatch's ID |
| `execution_id` | An execution's ID |
| `namespace`, `job`, `job_version` | The job a dispatch runs or a deployment serves, and its registered version |
| `deployment_id` | A service deployment's ID |
| `service` | A service job's name, on the proxy's lines |
| `endpoint`, `detail` | Where a deployment's platform serves it, and why it failed |
| `node`, `pool` | An agent node's name and its pool |
| `image` | An image on an agent node, by its full reference |
| `cache_key` | A task's cache key: the key a run saves under, or on `restored cache` and `restoring cache failed` the key it restores from |
| `provider` | A provider's name |
| `plugin`, `call` | A [job plugin](job-plugins.md)'s declared name, and its call: `describe`, `mutate` or `validate` |
| `plugin_name`, `plugin_version`, `hooks`, `operations` | What a job plugin said of itself when it described itself |
| `task` | The task an execution runs, or the upkeep task that failed |
| `attempt` | Which attempt at its task an execution is, from 1 |
| `trace_id`, `span_id` | The trace and span a line was logged under |
| `pprof` | Whether the metrics listener serves pprof too |
| `listen_addr` | An address the server listens on |
| `remote_addr` | The address a connection came from |
| `server_addr` | The servers an agent dials, as `-server` lists them |
| `connected_to` | The one of them an agent connected to |
| `peer_addr`, `peer_name` | Another server's peer address, as `join` lists it or as looked up, and the name it answered with |
| `method`, `path`, `status`, `duration` | An API request, its status and how long it took |
| `count` | How many were acted on |
| `epoch`, `state`, `reason` | A resumed dispatch's lease epoch, its verdict and why |
| `retry_in` | How long until the next attempt |
| `caller` | Who sent an audited request: its API token's name, or else its client certificate's common name |
| `token` | The name of the API token a request carried, on what its handler logs |
| `in`, `panic`, `stack` | Where a recovered panic happened, its value and its stack |
| `error` | The error, as its message |

Every key is snake_case. The lint (`sloglint` in `.golangci.yml`) refuses
these, which earlier versions wrote:

| Refused | Use |
|---|---|
| `err` | `error` |
| `execution` | `execution_id` |
| `dispatch` | `dispatch_id` |
| `version` | `job_version` |
| `from` | `remote_addr` |
| `address` | `listen_addr` or `remote_addr` |
| `server` | `server_addr` |

## Messages

### Server

| Level | `component=server` | `component=dispatch` | `component=nodes` |
|---|---|---|---|
| `debug` | `request` | | |
| `info` | `serving`, `stopped`, `dispatch started`, `dispatch finished`, `dispatch resumed`, `resumed dispatch finished`, `periodic launch`, `periodic launch skipped`, `resolved abandoned quota reservations`, `collected old executions`, `deleted old caches`, `reloaded the TLS certificates`, `provider disabled`, `provider enabled`, `node disabled`, `node enabled`, `node drained`, `deploying service`, `service deployment ready`, `removed service deployment` | | `serving agents`, `serving peers`, `node registered`, `joined a peer` |
| `warn` | `dispatch finished without an answer`, `resuming the dispatch failed`, `upkeep task failed`, `store unreachable`, `reading stored output ended early`, `service deployment failed`, `deleting a deployment on a provider no longer configured; anything it deployed is left on the platform` | `store write failed, retrying`, `releasing provider leftovers failed, retrying`, `capturing output failed`, `reading stored output back failed, retrying`, `output left incomplete`, `cache unavailable, the task runs without it` | `node disconnected`, `agent connection failed`, `accepting agent connections failed, retrying`, `peer connection failed`, `accepting peer connections failed, retrying`, `looking up a peer failed`, `connecting to a peer failed`, `lost a peer`, `relaying to a peer's node failed` |
| `error` | `request failed`: an API request that answered 500; `recovered a panic` | `abandoning dispatch`, `recovered a panic` | `recovered a panic` |

`upkeep task failed` names its task in `task`: `refreshing provider
capabilities`, `refreshing quota usage`, `reading disabled providers and nodes`,
`resolving abandoned quota reservations`, `claiming abandoned dispatches`,
`collecting old executions`, `launching periodic jobs`, `deploying services`,
`reading and rotating the signing keys`, with a `proxy`
block `refreshing service routes`, or, on `SIGHUP`, `reloading the TLS
certificates` ([Background services](background-services.md)).

`deleted old caches` carries `count`, the caches past the `cache` block's
`max_age` that a collection deleted. `cache unavailable, the task runs without
it` carries `cache_key` and the bucket's `error`, with the execution's context
fields; the task is submitted without its cache
([Job specification: `cache` block](job-specification.md#cache-block)).

The deployment lines carry `deployment_id` and `provider`. `deploying
service` and `removed service deployment` also carry `namespace`, `job` and
`job_version`; `service deployment ready` carries `endpoint`, and `service
deployment failed` carries `detail`. A deployment that failed is deployed
again 5 minutes later.

`component=proxy` writes one message, at `warn`: `a provider failed to answer
for a service`, with `namespace`, `service`, `provider` and `error`, when a
request could not reach the service on that provider before any response.
A request without a body goes on to the next provider; one with a body is
answered 502. A request the proxy answers is not logged; it is counted and
traced ([Telemetry](telemetry.md#proxy)).

`component=submission` writes four messages
([Job plugins](job-plugins.md#what-plugins-log-and-count)):

| Message | Level | Fields | When |
|---|---|---|---|
| `job plugin described` | `info` | `plugin`, `plugin_name`, `plugin_version`, `hooks`, `operations` | A plugin described itself, once per connection |
| `job plugin named a hook this server does not take` | `warn` | `plugin`, `hook` | A plugin described a hook the server ignores |
| `job plugin refused the job` | `info` | `plugin`, `operation`, `namespace`, `job`, `violations`, the number of reasons | A plugin's validate hook refused a job |
| `job plugin skipped` | `warn` | `plugin`, `call`, `error` | A call under `failure_policy = "ignore"` got no usable answer |

`component=render` writes one message, at `warn`: `revoking a task's Vault
token failed; it lasts until it expires`, with the Vault error in `error` and
the dispatch's and execution's context fields
([Dispatch: Secrets and templates](dispatch.md#secrets-and-templates)).

`component=telemetry` writes `serving telemetry` at `info`, with
`listen_addr` and `pprof`, and `serving telemetry failed` at `error`, on the
server and the agent alike, when `-telemetry-bind` is set
([Telemetry](telemetry.md)).

### Agent

| Level | `component=agent` | `component=executor` | `component=cache` |
|---|---|---|---|
| `info` | `node read`, `connected`, `released a workload the server has no use for`, `cancelled a workload the server stopped`, `stopped an idle service instance`, `reloaded the certificate` | `removed an unused image` | `restored cache`, `saved cache` |
| `warn` | `lost the server`, `connecting to the server failed`, `reporting workloads failed`, `releasing a workload the server has no use for failed`, `cancelling a workload the server stopped failed`, `stopping an idle service instance failed`, `reloading the certificate failed` | `trimming a workload's output failed`, `removing unused images failed`, `saving cache failed` | `restoring cache failed, the workload starts without it`, `saving cache failed` |
| `error` | `recovered a panic` | | |

`cancelled a workload the server stopped` covers a workload still running
past its node's drain deadline, and a service instance whose deployment is
gone or being removed. It and `stopped an idle service instance` carry the
workload's `execution_id`.

The cache lines carry `cache_key`, and the failures `error`. `saving cache
failed` from `component=executor` is a cache that could not be moved aside
when its workload was released; from `component=cache`, a pack or upload that
failed. Either way the key stays unsaved, and the next run restores from a
restore key ([Cache save](background-services.md#cache-save)).

## Audit log

The server writes one line for each API request to a route that changes
something, whatever it answered, and for each request it refuses with a 401 or
403 on any route. A read it lets through is not audited, and neither is agent
or peer traffic, which mutual TLS authenticates.

The audited routes register, run, stop and dispatch jobs, cancel dispatches
and executions, turn providers and nodes off and on, drain nodes, and collect
garbage ([API](api.md)).

- Lines carry `component=audit` and the message `audit`, in the format
  `-log-json` picks.
- They are written at their own level, `AUDIT`, above `error`, so every
  `-log-level` writes them. A collector that maps levels sees a name it does
  not know; select audit lines by `component=audit`.
- No request body is written: no metadata value, which may be
  [secret](job-specification.md#secret-metadata), no
  [payload](job-specification.md#payload), and no job source, which is
  stored with the job's version.

| Field | Holds |
|---|---|
| `remote_addr` | The address the request came from |
| `method`, `path`, `status` | The request and the status it was answered with |
| `duration` | How long it took. Left out for a request refused for lacking a client certificate |
| `caller` | Its API token's name, or else its client certificate's common name. Left out when it authenticated with neither |
| `namespace` | The namespace it acted in, once the server resolved it |
| `job` | The job its path or body named |
| `dispatch_id`, `execution_id`, `provider`, `node` | What its path named |
| `job_version`, `dispatch_id` | The version a register stored; the version and dispatch a dispatch or run started |
| `error` | Why it was refused or failed, as the response's error says it |
| `trace_id`, `span_id` | The request's span |

```text
time=2027-01-02T10:14:03.512-08:00 level=AUDIT msg=audit component=audit remote_addr=10.0.0.12:51432 method=POST path=/v1/job/go-test/dispatch status=200 duration=38.2ms caller=ci namespace=ci job=go-test job_version=3 dispatch_id=0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d trace_id=... span_id=...
time=2027-01-02T10:15:41.007-08:00 level=AUDIT msg=audit component=audit remote_addr=203.0.113.7:40112 method=DELETE path=/v1/job/go-test status=403 duration=1.2ms caller=reader namespace=ci job=go-test error="token \"reader\" has no write access to namespace \"ci\"" trace_id=... span_id=...
time=2027-01-02T10:16:02.220-08:00 level=AUDIT msg=audit component=audit remote_addr=203.0.113.7:40118 method=GET path=/v1/jobs status=401 duration=1.1ms error="this server does not accept the API token sent" trace_id=... span_id=...
```

## Levels

| Level | For |
|---|---|
| `debug` | Every API request, and the HTTP server's own errors |
| `info` | Starting and stopping, and work that finished or was acted on |
| `warn` | A failure the process carries on through: retried, skipped, or left for the next pass |
| `error` | An operation given up on: an API request that answered 500, an abandoned dispatch, a recovered panic |
| `audit` | The [audit log](#audit-log), written at every `-log-level` |

## Writing log lines

- **A message is fixed text.** Values go in fields, so one message finds every
  line of its kind: `node disconnected` with `node=box1`, never
  `node box1 disconnected`.
- **A failure says so.** `connecting to the server failed`; one that is tried
  again ends `failed, retrying`.
- **Something that happened is in the past tense**: `node registered`,
  `dispatch finished`.
- **Every call takes a context**, `InfoContext` and the rest, which the lint
  requires, so the context's fields reach the line.
- **A field the context carries is not passed again.** A runner's line never
  passes `execution_id`.
- **A new key goes in [the table](#keys)** in the same change.

A component's constructor takes a `*telemetry.Telemetry` and names itself
with `Named`; it logs through what it gets back, whose logger's methods are
its own. It passes the telemetry it was given, not its named one, to anything
it builds, which names itself in turn:

```go
// New builds the component, logging, tracing and counting through tel under
// its own name, or keeping nothing when tel is nil.
func New(tel *telemetry.Telemetry) *Thing {
	return &Thing{tel: tel.Named("thing")}
}

// Later, in a method:
t.tel.InfoContext(ctx, "thing done", "count", n)
```

Work that every line about should name puts its fields on its context:

```go
ctx = telemetry.With(ctx, "execution_id", rec.ID)
```

In tests, nil telemetry keeps nothing. A test that reads lines back passes
`telemetry.Of(telemetry.NewLogger(&buf, telemetry.Options{}), nil)` over a
`testkit.Buffer`, which the code under test can write while the test reads
it. A struct a test builds without its constructor takes
`telemetry.Discard()`.
