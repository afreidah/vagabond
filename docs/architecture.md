---
title: "Architecture"
seoTitle: "Architecture: Components, Pipeline and Packages"
description: "Vagabond's components, the stages a task passes through and the package that owns each, the lint-enforced package boundaries, workload identity, and where state lives."
weight: 120
---

Vagabond is a compute broker. A job file declares what a task needs; the
server's configuration declares which providers exist and how much of each one's
quota may be spent. The server decides which providers can run each task, ranks
them, dispatches to the best, and records what the run used.

## Components

![The vagabond CLI calls the server's HTTP API. The server admits, ranks, dispatches and accounts for each task, keeps its records in Postgres or CockroachDB, and runs work on Google Cloud Run Jobs, Google Cloud Build, IBM Code Engine Jobs, AWS Lambda, OCI Functions, containerd on agent nodes, or Firecracker microVMs on agent nodes.](assets/architecture.svg)

Interactive version, with notes on each component:
[System architecture](https://vagabond.munchbox.cc/diagrams/architecture/).

| Component | Command | Does |
|---|---|---|
| Server | `vagabond server` | Serves the HTTP API on `127.0.0.1:4747` and accepts agents on `127.0.0.1:4748`. Holds the provider registry, admits and ranks tasks, runs dispatches, keeps the quota ledger, and runs the [background services](background-services.md). |
| CLI | `vagabond job ...`, `execution ...`, `node ...`, `provider ...` | Validates job files locally, then calls the server's [API](api.md). Holds no state. See the [CLI reference](cli.md). |
| Agent | `vagabond agent` | Runs on a node apart from the server. Dials the server, reports the node's architecture, CPU, memory and executors, and runs the tasks placed on it in containerd, or in Firecracker microVMs through [vagabond-firecracker](firecracker.md). See [Agent](agent.md). |
| Store | Postgres or CockroachDB | Holds registered jobs, dispatches and their leases, executions, quota usage and reservations, and the identity signing keys. Replaced by in-memory stores under `-dev`. See [Database](database.md). |
| Providers | `provider` blocks in [configuration](configuration.md) | Plugins that run tasks on a backend: `cloud-run`, `cloud-build`, `code-engine`, `lambda`, `oci-functions`, `containerd` and `firecracker` (agent nodes), and the `fake-container`, `fake-function` and `fake-worker` test providers. |

**Connections:**

- CLI to server: HTTP/JSON under `/v1`, plain or TLS per the `server` block,
  with an API token when the configuration declares `token` blocks, and a
  client certificate when the `tls` block names a `ca`.
- Agent to server: the agent opens one TCP connection, mutual TLS beyond
  loopback, multiplexed with yamux.
  Each side serves gRPC on the streams the other opens, so the server calls the
  agent over a connection the agent dialed. The connection closing is the
  liveness signal.
- Server to cloud providers: each provider's own SDK, only inside its plugin.
- Server to Vault, with a `vault` block: `hashicorp/vault/api`, to log a task
  in, read its secrets and revoke its token at submit. Vault to server:
  `GET /.well-known/jwks.json`, the keys it verifies task identities against
  ([Workload identity](#workload-identity)).

## Pipeline

![A job file is validated, admitted against every provider and ranked. Dispatch then reserves quota, submits to the selected provider, watches the execution, settles what it used and releases what it left behind. An infrastructure failure moves the task to the next ranked provider.](assets/task-path.svg)

Interactive version, with notes on each stage:
[Task path](https://vagabond.munchbox.cc/diagrams/task-path/).

| Stage | Package | Does |
|---|---|---|
| Parse and validate | `jobspec` | Decode HCL, substitute `${meta.*}`, check rules, report diagnostics against source lines |
| Load | `jobs` | Load a job for `run`, `register` or `dispatch`; check dispatch metadata against `parameterized`; store and version registered jobs |
| Begin | `dispatch` | Record the dispatch as `running`, leased to this server |
| Admission | `scheduler` | Run 16 checks in 4 tiers against every provider; each rejection carries a reason code |
| Ranking | `scheduler` | Score each candidate with `headroom`, any affinities and, under `weighted` tiers, `tier`; the score is their mean. Under `strict` tiers candidates order by tier, then score |
| Reserve | `dispatch`, `ledger` | Charge the task's declared worst case against every pool it meters, provider total and namespace share; a refusal moves to the next candidate without spending a retry |
| Submit | `dispatch`, `render`, `providers/*` | Start an [execution runner](dispatch.md#execution-runners), which renders the task's templates, logging in to Vault for a task with a `vault` block, then hands the task to the plugin under a fresh execution ID |
| Watch | `dispatch` | Poll status from 2 s backing off to 15 s; a synchronous submission returns its result from `Submit` and is not polled |
| Collect | `dispatch` | Read the result and capture the output into the store, recorded in one write. The task gets its answer here, or earlier when the execution goes `lost` or `Submit` fails |
| Reroute | `dispatch` | On an `infrastructure` failure, move to the next ranked provider within the task's `retry` budget, while the runner finishes the steps below in the background |
| Settle | `dispatch`, `ledger` | Replace the reservation with what the execution cost, however it ended: the result's usage, the time it ran, or nothing when it never ran ([Settlement](quotas.md#settlement)) |
| Release | `dispatch` | Ask the plugin to delete what the execution left behind, retried until it succeeds or the execution is unknown. The dispatch is done once every execution is released |

- The CLI runs parse and validate locally before sending, and the server runs
  them again.
- `job plan` stops after ranking and returns the result. It reserves nothing.
- `POST /v1/jobs/run` and `POST /v1/job/{name}/dispatch` return a dispatch ID
  once the dispatch is recorded; the rest runs in the background on the server.
  `job run` and `job dispatch` then poll it once a second and stream each
  execution's output until the run ends.
- Tasks in a job run in declaration order. The first task that fails or gets
  no answer ends the job.

Each stage is described in [Scheduling](scheduling.md), [Quotas](quotas.md) and
[Dispatch](dispatch.md).

## Packages

Every package under `internal/`. `cmd/vagabond` only calls `cli.Run`.

| Package | Responsibility |
|---|---|
| `agent` | The `vagabond agent` process: connection to the server, cgroup delegation, workload reporting, and the executions endpoint the server calls (submit, cancel, release, stream logs) |
| `agent/executor` | Runs an agent's workloads: as containers on containerd, and in microVMs through vagabond-firecracker's executor protocol |
| `agent/agenttest` | Runs a real agent for the tests of what it connects to |
| `agent/fingerprint` | Reads the architecture, CPU and memory an agent may use, bounded by host, cgroups and operator caps |
| `agentrpc` | Agent protocol: generated gRPC bindings for `agent.proto`, the yamux session they run over, and the node name an agent's certificate carries |
| `api` | HTTP API request and response bodies, and the client the CLI uses |
| `backoff` | The doubling wait and context-aware sleep every retry loop uses: status polls, reroutes, store writes, releases, serialization retries, agent reconnects and accepts |
| `cli` | Every command, `server` and `agent` included |
| `config` | Operator configuration: providers, pools, namespaces, `scheduling`, `store`, `server` and its `vault` block; credential sources; config file discovery |
| `dispatch` | Begin, reserve, reroute; execution runners (submit, watch, collect, settle, release); leases, cancels through the lease, resumption, reaping, the credential retry |
| `execution` | Execution and dispatch IDs, records, and the execution state machine |
| `identity` | Workload identity: the signing keys, read from the store and rotated on a schedule, the token signed for a task at submit, and the key set Vault verifies it against |
| `integration` | End-to-end tests: a real server on Postgres with fake providers (build tag `integration`) |
| `job` | The provider-independent workload model: tasks, drivers, resources, routing, the `vault` and `template` blocks, and the task's environment |
| `jobs` | Registered jobs and versions, and the shared loading for run, register and dispatch |
| `jobspec` | Parses `.vagabond.hcl` files, substitutes metadata, validates |
| `ledger` | Quota reservations and settlement over a store, and the usage snapshot admission reads |
| `nodes` | The agent nodes connected to a server, each node's room and reservations, and the loop that serves agents |
| `panics` | Recovers a panic into an error for the unit of work it ended, logged with its stack and counted, and the gRPC interceptors that answer one with `Internal` |
| `plugin` | The `Provider` interface, capability model, failure classes, the helpers every plugin shares, and the fake providers |
| `plugin/plugintest` | What provider tests share: configuration fixtures, container and function tasks, and the live round trip against a real account |
| `providers/aws` | The `lambda` provider: function tasks on AWS Lambda |
| `providers/oci` | The `oci-functions` provider: function tasks on OCI Functions |
| `providers/gcp` | What the Google providers share: the signed client, the config block, and the Cloud Logging reader and stream |
| `providers/gcp/cloudrun` | The `cloud-run` provider: container tasks on Cloud Run Jobs |
| `providers/gcp/cloudbuild` | The `cloud-build` provider: container tasks as Cloud Build builds |
| `providers/gcp/gcptest` | The fake Google both providers' tests run against, and their live-test settings |
| `providers/ibm` | The `code-engine` provider: container tasks on Code Engine job runs |
| `providers/pool` | The `containerd` and `firecracker` providers: container tasks on a pool of agent nodes, as containers or in microVMs |
| `ptr` | Helpers for reading optional specification fields |
| `quota` | Pool budgets, meters and periods, and arithmetic over usage |
| `registry` | Builds providers from configuration and holds their capability snapshots, adding the Vault feature to a provider with `vault = true` and to each of its nodes; resolves a provider's credential again after a 401 or 403 |
| `render` | Renders a task's templates at submit, into its environment or its files, logging in to Vault for a task with a `vault` block and revoking the login after; every error rebuilt so it quotes no value |
| `rest` | The one JSON-over-HTTP request path, for the API client, Cloud Run, Cloud Build, Code Engine and IBM IAM: a refusal kept with its status and body for the caller to classify, told apart from no answer |
| `scheduler` | Admission and ranking |
| `server` | HTTP routes, followed output read from the store, agent connections, dispatches in the background, upkeep timers, lifecycle |
| `state` | Errors and records shared by every store |
| `state/memory` | In-memory job, execution, disabled provider and signing key stores for `-dev` and tests |
| `state/postgres` | Postgres and CockroachDB store: migrations, jobs, dispatches, executions, quota |
| `state/postgres/pgtest` | Starts Postgres and CockroachDB containers for integration tests |
| `state/postgres/sqlc` | Query code generated by sqlc |
| `state/statetest` | The rules every store keeps, run against the memory and Postgres stores |
| `telemetry` | The logger, tracer and Prometheus metrics the server and agent build once from their flags and hand to every component, the span helpers, and the metrics and pprof listener ([Telemetry](telemetry.md)) |
| `tlsconfig` | TLS for both server listeners and both clients: TLS 1.3, CA files or directories, client certificate verification |
| `tlsconfig/tlstest` | Mints a CA and the server and client certificates it signs, for tests |
| `vault` | The server's Vault client, built from the `vault` block alone: a login with a task's identity, reads as that login, and its revocation |
| `version` | Build version, printed by `vagabond -version` and sent by the agent when it registers |

## Enforced boundaries

`depguard` in `.golangci.yml` fails the lint on three imports:

| Rule | Applies to | Denied |
|---|---|---|
| `scheduler-boundary` | `internal/scheduler`, `internal/job`, `internal/quota` | `internal/providers/...` |
| `cloud-sdk-boundary` | Every file outside `internal/providers/` | AWS, Google Cloud, Azure, IBM (platform services and Code Engine), Oracle, Cloudflare and DigitalOcean SDKs |
| `state-boundary` | Every non-test file outside `internal/state/` | `database/sql`, `github.com/jackc/pgx` |

Consequences:

- The scheduler reads providers only as `plugin.Capabilities`, tags and quota.
  A routing decision that needs something provider-specific needs a new
  capability attribute, not a provider-name check.
- `registry` is the one package that imports every provider plugin, to build
  them from configuration.
- Everything outside `internal/state` reaches the store through narrow
  interfaces declared by the consumer (`dispatch.Executions`,
  `ledger.Store`, the server's `serverJobs`).

## Admission inputs

Admission is a pure function over snapshots. It makes no network call, so a plan
needs no provider credentials and planning the same job twice returns the same
result.

| Input | Source | Refreshed |
|---|---|---|
| Capabilities (drivers, architectures, limits, networking, images, cost) | `Provider.Capabilities`, stored in the registry | At server startup, then every minute |
| Node capabilities | `plugin.Live.LiveCapabilities`, the connected agent nodes | On every plan and every dispatch |
| Enabled | `enabled` in the `provider` block | Fixed at startup |
| Healthy | Whether the provider answered its last refresh; for a `containerd` or `firecracker` provider, whether any node in its pool running its executor is connected, read on every plan | With capabilities |
| Tags | `meta` in the `provider` block, as `provider.meta.*` | Fixed at startup |
| Tier | `tier` in the `provider` block | Fixed at startup |
| Vault | `vault` in the `provider` block, added to its capabilities and each node's as `provider.vault` | Fixed at startup |
| Quota limits, provider total and namespace share | `pool` blocks in the `provider` block, `quota` blocks in the `namespace` block | Fixed at startup |
| Quota usage, provider total and namespace share | The ledger's snapshot of the store | Every 15 seconds, and before admitting each task at dispatch |

**Refresh behaviour:**

- Providers are refreshed in parallel, each under a 30-second timeout.
- A provider that fails to answer is marked unhealthy and keeps its last
  snapshot; admission rejects it with `provider-unhealthy` until a refresh
  succeeds. A failure at startup is printed as `Some providers did not answer:
  ...` and does not stop the server.
- A provider with `enabled = false` is never refreshed. Its snapshot stays
  empty, and it is rejected with `provider-disabled`. One disabled through the
  API is rejected the same way but still refreshed, so it is current when
  enabled again. An agent node disabled or drained through the API is rejected
  with `node-disabled` while the rest of its pool still admits. Every server
  reads both from the store every 5 seconds.
- A failed usage read keeps the last snapshot. Admission can therefore see stale
  usage, but reserving is decided by the store in one statement, so a quota
  pool is never over-committed by two dispatches that both saw room.
- `job plan` reads the usage snapshot as it stands, up to 15 seconds old. A
  dispatch re-reads it before admitting each task.
- Each candidate in `job plan` output shows its snapshot's observation time.

## Plugin responsibilities

A provider plugin implements `plugin.Provider`:

| Method | Does |
|---|---|
| `Name` | Returns the name the provider was configured under |
| `Capabilities` | Reports what the provider can run, with an observation time |
| `Submit` | Starts a task under the execution ID given; a synchronous provider returns the result here |
| `Status` | Reports an execution's state |
| `Result` | Returns exit code, duration, output, and billed usage if the platform reports it |
| `Cancel` | Stops an execution; stopping one already finished is not an error |

The plugin translates a normalized task into its platform's API and classifies
the platform's failures:

| Class | Meaning | Rerouted |
|---|---|---|
| `infrastructure` | The provider failed to give an answer | Yes, within the task's `retry` budget |
| `internal` | Vagabond's own fault; it would fail on every provider | No |

A task that ran and exited non-zero is not a failure class. It is the task's
result and is never rerouted.

The control plane owns everything that needs a view of more than one provider or
of the ledger: retries, backoff, rerouting, quota reservation and settlement,
execution records, leases, and output storage. A plugin must not retry
internally or choose another provider; a submission it retries itself is
capacity the ledger never records.

Optional interfaces, detected by type assertion:

| Interface | Method | Used for | Implemented by |
|---|---|---|---|
| `plugin.LogCapturer` | `CaptureLogs` | Copying the output into the store while the execution runs, which every client reads | `cloud-run`, `cloud-build`, `code-engine`, `containerd`, `firecracker`, `fake-container` |
| `plugin.Releaser` | `Release` | Deleting what an execution left behind, last, however it ended | `cloud-run`, `code-engine`, `containerd`, `firecracker` |
| `plugin.Live` | `LiveCapabilities` | Capabilities read on every plan instead of on the refresh timer | `containerd`, `firecracker` |
| `plugin.Targeter` | `Target` | The provider for the executions on one node, which dispatch uses for a node candidate or a record naming a node | `containerd`, `firecracker` |
| `plugin.Reserver` | `Reserve` | Holding room on a node before the execution is recorded; `ErrNoRoom` is a refusal that spends no attempt | `containerd`, `firecracker` |
| `plugin.Recredentialer` | `Recredential` | Taking a credential resolved again from its source after the platform answered 401 or 403; the call is then made once more | `cloud-run`, `cloud-build`, `code-engine`, `lambda`, `oci-functions` |

See [Writing a provider](writing-a-provider.md).

## Drivers

A task's `driver` names an execution contract. The set is closed; a provider
advertises which of these it satisfies.

| Driver | Contract | Providers |
|---|---|---|
| `container` | Run an arbitrary container image to completion; the exit status is the result | `cloud-run`, `cloud-build`, `code-engine`, `pool`, `fake-container` |
| `function` | Invoke a predeployed function that replies with the task's exit code and output | `lambda`, `oci-functions`, `fake-function` |
| `worker` | Invoke a predeployed constrained executor, such as an edge or Wasm runtime | `fake-worker` |

## Server concurrency

One server process runs these concurrently:

| Goroutine | Lifetime | Does |
|---|---|---|
| HTTP server | Until shutdown | Serves `/v1`; each request on its own goroutine |
| Agent listener | Until shutdown | Accepts agent connections, one goroutine per session |
| Dispatch | One per running dispatch | Runs the job's tasks to the end on a context that outlives the request that started it, then waits for every execution to be released |
| Execution runner | One per execution not yet released | Submits, watches, collects, settles and releases one execution; the only writer of its record |
| Output capture | One per running execution on a `LogCapturer` provider, with one storing what arrived every second | Copies the provider's output into the store from submission until the runner collects it |
| Lease renewal | One per dispatch not yet done | Renews the dispatch lease every 20 seconds; the lease runs 60 seconds |
| Upkeep | Seven loops until shutdown, eight with a `vault` block | Capability refresh (1 min), usage refresh (15 s), disabled provider read (5 s), reservation reaping (5 min), lapsed-lease claiming (30 s), garbage collection (1 h), periodic launches (at each launch, 1 min at most), and with a `vault` block signing key refresh (10 min) |

**Startup order:** load configuration, build the registry and refresh every
provider, read the token secrets and build the Vault client, open, migrate and
verify the store and read quota usage into the ledger (or build memory stores
under `-dev`), load the API certificate, start accepting agents, listen on the
API address, read which providers are disabled, read the signing keys, claim
dispatches with lapsed leases and resume each in the background, reap stale
reservations, then start upkeep, with the first pass of periodic launches at
once, and serve HTTP.

**Shutdown:** on SIGINT or SIGTERM the server stops accepting requests and gives
in-flight ones 10 seconds to finish. Running dispatches are not cancelled; their
leases lapse once the process exits, and the next server to claim them resumes
each execution at the first step its record does not show done, its output
capture from what the store holds. Open `?follow=true` responses end at once;
the client asks the next server from the bytes it has. The agent listener closes and every agent
session is closed; agents reconnect with backoff.

Intervals, locks and failure handling for every loop are in
[Background services](background-services.md).

## Workload identity

A server with a [`vault` block](configuration.md#vault-block) proves to Vault
which task is logging in with a token it signs itself. Vault's JWT auth method
verifies the token against the keys the server publishes at
`GET /.well-known/jwks.json` ([API](api.md#read-the-signing-keys)), and a
Vault role and policy decide what the task may read
([Deployment](deployment.md#reading-secrets-from-vault)). Nothing is
configured or pasted: the server makes its own keys.

### Signing keys

| | |
|---|---|
| Algorithm | RSA-2048, signing RS256 |
| Key ID | The public key's RFC 7638 thumbprint (SHA-256, base64url) |
| Kept in | The store's `signing_keys` table, shared by every server ([Database](database.md#signing_keys)); in memory under `-dev`, so a restart makes a new key |
| Read | At startup before serving, then every 10 minutes |
| Rotated | Once the newest key is older than 30 days, at the next read |
| Retired | Once the key after it is more than a day old |
| At rest | Unencrypted, as Nomad's default keyring keeps its keys; anyone who can read the table can sign tokens Vault accepts |

Each read lists the keys newest first. When the store holds none, or the
newest is due, the server makes a key and stores it in one serializable
transaction that inserts it only while no key younger than 30 days exists, so
servers rotating together store one key between them, and lists the keys
again. It then deletes every key older than the newest key that is more than
a day old, and keeps the rest in memory to sign with and publish. A read that
fails keeps the keys last read, logged at warn as `upkeep task failed` with
`task=reading and rotating the signing keys`.

A server signs with the newest key at least 10 minutes old, the interval
every server reads at, so every server sharing the store publishes a key
before any signs with it, whichever server Vault fetches the key set from.
With no key that old, as in a store just made, it signs with the oldest. A
replaced key stops signing 10 minutes after its successor is made and stays
published for a day after that, far longer than any token it signed lives.

### Identity token

Signed at each submission of a task with a `vault` block, retries and
reroutes included, since each is a new execution.

| Part | Value |
|---|---|
| Header | `alg` `RS256`, `typ` `JWT`, `kid` the signing key's ID |
| `sub` | `<namespace>:<job>:<task>` |
| `aud` | `vault.io`, which the Vault role must bind |
| `iat`, `nbf` | When it was signed |
| `exp` | 15 minutes after |
| `vagabond_namespace`, `vagabond_job`, `vagabond_task` | The task's namespace, job and name |
| `vagabond_execution` | The execution ID being submitted |

There is no `iss` claim, so the auth method sets no `bound_issuer`. The token
is sent to Vault once, in the login, and is neither stored nor logged.

```json
{
  "aud": "vault.io",
  "exp": 1795614300,
  "iat": 1795613400,
  "nbf": 1795613400,
  "sub": "ci:build:build",
  "vagabond_execution": "01926f3d-1a2b-7e05-a3d4-8b6c1e9f2a70",
  "vagabond_job": "build",
  "vagabond_namespace": "ci",
  "vagabond_task": "build"
}
```

## Where state lives

| State | Location | Survives a restart |
|---|---|---|
| Registered jobs and versions | Store (`jobs`, `job_versions`) | Yes, except under `-dev` |
| Dispatches and their leases, until `execution_retention` after done | Store (`dispatches`) | Yes, except under `-dev` |
| Executions and results, with their dispatch | Store (`executions`) | Yes, except under `-dev` |
| Execution output, up to `max_log_mib` each, for `log_retention` | Store (`execution_logs`) | Yes, except under `-dev` |
| Quota usage and open reservations | Store (`quota_usage`, `quota_reservations`) | Yes, except under `-dev` |
| Providers and nodes disabled or drained through the API | Store (`disabled`), read into the registry every 5 seconds | Yes, except under `-dev` |
| Identity signing keys | Store (`signing_keys`), read into the keyring at startup and every 10 minutes | Yes, except under `-dev`, where a restart makes a new key |
| Rendered template values, a task's Vault token | Server memory, for one submission | No; never stored |
| Rendered files | Sent to the agent with the workload; on containerd under the agent's data directory at `files/<execution>/`, in a microVM in its root snapshot | On the node until the execution is released |
| Capability snapshots and health | Server memory (registry) | No; rebuilt by the startup refresh |
| Signing keys last read | Server memory (keyring) | No; re-read from the store at startup |
| Quota usage snapshot | Server memory (ledger) | No; re-read from the store at startup |
| Connected agent nodes | Server memory (`nodes`) | No; agents reconnect with backoff from 1 to 30 seconds and re-report |
| Workloads on a node | containerd and vagabond-firecracker on the node, reported by the agent | Yes, on the node |
| Configuration | HCL files | Read at startup |

Everything in server memory is rebuilt from the store, the providers and the
agents, so any server on the same store can resume a dispatch another left.

## See also

- [Quickstart](quickstart.md)
- [Job specification](job-specification.md)
- [CLI reference](cli.md)
- [API](api.md)
- [Scheduling](scheduling.md)
- [Quotas](quotas.md)
- [Dispatch](dispatch.md)
- [Configuration](configuration.md)
- [Deployment](deployment.md)
- [Database](database.md)
- [Background services](background-services.md)
- [Agent](agent.md)
- [containerd](containerd.md)
- [Firecracker](firecracker.md)
- [Cloud Run](providers/cloud-run.md)
- [Cloud Build](providers/cloud-build.md)
- [Code Engine](providers/code-engine.md)
- [Lambda](providers/lambda.md)
- [OCI Functions](providers/oci-functions.md)
- [Writing a provider](writing-a-provider.md)
