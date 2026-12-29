---
title: "Background Services"
seoTitle: "Background Services and Periodic Loops"
description: "Every periodic and long-running goroutine the server and agent run: what each does, how often, what it touches, how it fails and what it logs."
weight: 440
---

The server keeps its view of providers, quota and dispatches current, its
stored output and run history within their retention, its periodic jobs
launching, its services deployed and its signing keys rotated, with nine
upkeep loops. With a `proxy` block it also serves services' requests and
refreshes their routes. It runs each dispatch, execution, lease, agent session and
followed log stream in its own goroutine. The agent holds one connection to the server and reports its
workloads on a timer, stops idle service instances, cuts its containers' logs
back to the cap, and removes images unused past its retention. Both read their
TLS certificates again on `SIGHUP`.
None of the loops apply jitter, and none take a lock
across servers: where two servers could collide, the store statement itself
decides (see [Multiple servers](#multiple-servers)).

Interactive version, with notes on each loop:
[Background services](https://vagabond.munchbox.cc/diagrams/background-services/).

## Summary

**Server:**

| Service | Interval | At startup | Touches | On failure |
|---|---|---|---|---|
| [Capability refresh](#capability-refresh) | 1m | Yes, before serving | Every provider's `Capabilities` but a `containerd` or `firecracker` one's, read live | Provider marked unhealthy, warn |
| [Usage snapshot refresh](#usage-snapshot-refresh) | 15s | Yes, required | Store: quota usage and reservations | Last snapshot kept, warn |
| [Disabled provider and node read](#disabled-provider-and-node-read) | 5s | Yes, before serving | Store: `disabled` | Last set kept, warn |
| [Reservation reaper](#reservation-reaper) | 5m | Yes, before serving | Store: reservations over 1h old and their execution records | Reservation kept, warn |
| [Dispatch claim](#dispatch-claim) | 30s | Yes, before serving | Store: dispatches not done with a lapsed lease | Warn, retried next tick |
| [Garbage collection](#garbage-collection) | 1h, and on `POST /v1/system/gc` | No | Store: output of executions that ended over `log_retention` ago; dispatches done over `execution_retention` ago, with their executions; events written over `event_retention` ago; with a `cache` block, caches saved over its `max_age` ago | Warn, retried next tick |
| [Periodic launches](#periodic-launches) | Until the next launch is due, 1m at most, and on a `job register` or `job stop` on any server | Yes, without holding up serving | Store: periodic jobs and their last launch; one dispatch per launch | Warn, retried within 1m |
| [Deployer](#deployer) | 5s, and on a `job register` or `job stop` on any server | Yes, without holding up serving | Store: service jobs and `deployments`; each provider's `Service` calls | Warn, retried next tick; a failed deployment deployed again after 5m |
| [Signing key refresh](#signing-key-refresh) | 10m | Yes, before serving | Store: `signing_keys` | Last keys kept, warn |
| [Certificate reload](#certificate-reload) | On `SIGHUP`, with a `tls`, `agent_tls`, `peer_tls` or proxy `tls` block | No | Those blocks' certificate and key files | Pair before kept, warn |
| [Dispatch runner](#dispatch-runner) | Per dispatch | | Store, ledger | Dispatch ends `unanswered` |
| [Execution runner](#execution-runner) | Per execution, polling 2s to 15s | | Provider, store, ledger | Write retried, warn; refused write stops it |
| [Lease renewal](#lease-renewal) | 20s per open dispatch, and at once on its `stopping` event | | Store: the dispatch's lease | Ignored; stale lease stops every runner |
| [Output capture](#output-capture) | Per running execution, storing every 1s | | Provider `CaptureLogs`, store: the execution's output | Warn, called again; past the end, output marked truncated |
| [Output follow](#output-follow) | 1s re-read, per followed request | | Store: one execution and its output | Response ends, warn |
| [Agent listener](#agent-listener) | Long-running | Yes | Agent connections | Session dropped, node forgotten |
| [Peer listener](#peer-listener) | Long-running, with `peer_bind` | Yes | Other servers' connections; this server's nodes | Session dropped |
| [Joining peers](#joining-peers) | Lookup every 10s; one `Watch` stream per peer | Yes | DNS; each peer's nodes and events | Peer and its nodes forgotten, dialled again at the next lookup, warn |
| [Proxy listener](#proxy-listener) | Long-running, with a `proxy` block | Yes | Services' requests, each provider's transport | `502` or `503` to the caller, warn |
| [Service routes](#service-routes) | 2s, with a `proxy` block | Yes, before the proxy serves | Store: service jobs and `deployments`; ledger: the proxy's quota blocks | Last routes kept, warn |
| [Store health](#store-health) | Per request | | Store ping | 503 from `GET /v1/health` |

**Agent:**

| Service | Interval | Touches | On failure |
|---|---|---|---|
| [Server connection](#server-connection) | Reconnect backoff 1s to 30s | Server's agent address | Warn, dial again |
| [Certificate reload](#certificate-reload-agent) | On `SIGHUP`, with TLS | `-tls-cert` and `-tls-key` | Pair before kept, warn |
| [Workload report](#workload-report) | 10s, and on every change | containerd, vagabond-firecracker; server `Register` | Warn, next report carries everything |
| [Idle instance stop](#idle-instance-stop) | 10s, before each timed report | Service instances held in memory; their executor | Warn, not tried again |
| [Tunnels](#tunnels) | Per tunnel the server opens | A service instance's address and port | Tunnel refused with the reason |
| [Log stream](#log-stream) | 250ms, per captured workload | Log file or `ReadLogs`; containerd task | Stream ends with an error |
| [Timeout watcher](#timeout-watcher) | Per container | containerd task | Workload left running |
| [Log trim](#log-trim) | 10s | `<data-dir>/logs` | Warn, log grows until the next pass |
| [Cache save](#cache-save) | Per container released after exiting 0 with a cache to save | `<data-dir>/caches`; the cache bucket | Warn, the key stays unsaved |
| [Image cleanup](#image-cleanup) | 1h, per containerd namespace | containerd images and containers in `vagabond` and `vagabond-firecracker` | Warn, image tried again next hour |

vagabond-firecracker watches its own microVMs' timeouts and follows their
output itself ([Workloads](firecracker.md#workloads)), so a microVM's deadline
holds while the agent is down.

**Not loops:** node reservation expiry is checked when a node's room is read,
not swept ([Node reservations](#node-reservations)).

## Server

The nine upkeep loops start when the server
begins serving and stop when it shuts down. Each tick runs synchronously; a
run longer than its interval is followed immediately by the next, and ticks do
not pile up. The first tick is one interval after startup. Capability
refresh, usage refresh, the disabled provider read, the signing key refresh,
the reaper and the claim each ran once before serving, the disabled provider
read and the signing key refresh before the claim so resumed dispatches
already avoid those providers and sign with those keys; garbage collection
has no startup pass, so its first pass is 1h in. Periodic launches and the
deployer are the exceptions: the first pass runs at once, beside serving, and
each pass sets when the next one runs. The service route refresh belongs to
the proxy listener rather than to upkeep, but runs and logs as the loops do.
A failure is logged at warn as `upkeep task failed`, with the loop named in
`task` and the `error`, and waits for the next tick; one loop failing never
stops another. A panic in a tick is logged at error as `recovered a panic`,
with the loop named in `in` and the stack, and the next tick runs as usual.
Every line carries `component=server` ([Logging](logging.md)). Panics
in the per-dispatch and per-execution services end only their own dispatch or
execution ([Panics](dispatch.md#panics)).

### Capability refresh

Asks every enabled provider for its capabilities, which admission reads on
every plan and dispatch.

| | |
|---|---|
| Interval | 1m |
| At startup | Once while loading configuration, before the server is built |
| Timeout | 30s per provider; providers are asked in parallel |
| Skips | Providers with `enabled = false`, and `containerd` and `firecracker` providers, whose capabilities are built from connected nodes on every read. A provider disabled through the API is still asked, so its health is current when it is enabled again |

- A provider that answers is marked healthy and its capabilities replaced.
- A provider that fails is marked unhealthy and keeps its last capabilities.
  Admission rejects it by name until a later refresh succeeds
  ([reason codes](scheduling.md#reason-codes)).
- Errors from every provider are collected, not stopped at the first.

**Logs:** warn `upkeep task failed` with `task=refreshing provider
capabilities` and every provider's error joined. At startup the CLI prints `Some providers did not answer: <error>`
instead and the server still starts.

### Usage snapshot refresh

Re-reads settled usage plus outstanding reservations for every quota pool's
current period, so plans see what every server has charged.

| | |
|---|---|
| Interval | 15s |
| At startup | Required: a server that cannot read usage does not start (`could not read quota usage`) |
| Also | Before every task a dispatch runs |
| Touches | Store: `quota_usage` and `quota_reservations` ([Database](database.md)) |

- A failed read keeps the last snapshot. Plans keep answering from it; the
  reservation at dispatch is what enforces the limit.
- `UsageRefreshed` in `GET /v1/health` is when the snapshot was last read,
  and ages while reads fail.

**Logs:** warn `upkeep task failed` with `task=refreshing quota usage`.

### Disabled provider and node read

Re-reads which providers and agent nodes operators turned off with
[`provider disable`](cli.md#provider-disable-and-provider-enable),
[`node disable`](cli.md#node-disable-and-node-enable) or
[`node drain`](cli.md#node-drain), so this server rejects a provider or node
that another server sharing the store disabled, and cancels what a drain
another server took overran.

| | |
|---|---|
| Interval | 5s |
| At startup | Once, before serving and before the dispatch claim |
| Also | After every `disable`, `enable` or `drain` this server takes, before it answers |
| Touches | Store: `disabled` ([Database](database.md#disabled)) |

- The whole table is read and replaces the set admission and the answers to
  agent reports read.
- A failed read keeps the last set, so a provider or node stays as it was
  until the store answers. A server that could not read it at startup starts
  with none disabled and catches up at the next tick.
- Under `-dev` the set is in memory and only this server sees it.

**Logs:** warn `upkeep task failed` with
`task=reading disabled providers and nodes`.

### Signing key refresh

Reads the keys the server signs task identities with, makes a new one when
the newest is due, and deletes those a newer key replaced long enough ago
([Workload identity](architecture.md#workload-identity)). Runs on every
server, with or without a [`vault` block](configuration.md#vault-block),
since an [`identity` block](job-specification.md#identity-block) needs no
Vault.

| | |
|---|---|
| Interval | 10m |
| At startup | Once, before serving and before the dispatch claim |
| Rotates | When the store holds no key, or the newest is older than 30 days |
| Deletes | Every key older than the newest key that is more than a day old |
| Touches | Store: `signing_keys` ([Database](database.md#signing_keys)) |

- The keys read replace the set the server signs with and publishes at
  `/.well-known/jwks.json`. A failed read keeps the last set; a server that
  could not read them at startup signs nothing, failing every login and
  identity with `no signing key has been read yet`, and answers the key set
  with 503 until the next tick.
- A rotation inserts only while no key younger than 30 days exists, in one
  serializable transaction, so servers rotating together store one key.
- Under `-dev` the keys are in memory, and a restart makes a new one.

**Logs:** warn `upkeep task failed` with `task=reading and rotating the
signing keys`.

### Certificate reload

Reads the [`tls`](configuration.md#tls-block) and
[`agent_tls`](configuration.md#agent_tls-block) certificates and keys again,
and the `proxy` and `job_plugin` blocks' `tls` pairs
([Reloading](configuration.md#reloading)). It is an upkeep task run on
`SIGHUP` rather than on a timer, so it is logged and counted as the loops are.

| | |
|---|---|
| Trigger | `SIGHUP`, with a `tls`, `agent_tls`, `peer_tls`, proxy `tls` or job plugin `tls` block |
| At startup | No; the pairs are read before serving |
| Touches | The `cert` and `key` files |

- Open connections keep their sessions; the next handshake presents the new
  pair.
- Each pair reloads on its own: one that cannot be read, or whose certificate
  names another common name, keeps the pair before, and the other still
  reloads.
- The `ca` files are not read again.

**Logs:** info `reloaded the TLS certificates`; warn `upkeep task failed`
with `task=reloading the TLS certificates`.

### Reservation reaper

Drops quota reservations whose execution was never recorded: a process that
died, or a store that refused the `pending` record, between reserving and
recording. Every recorded execution's reservation is settled by its
[execution runner](#execution-runner). See [Quotas](quotas.md) for reservation
and settlement.

| | |
|---|---|
| Interval | 5m |
| At startup | Once, before serving |
| Selects | Reservations created more than 1h ago |
| Touches | Store: reservations and each one's execution record |

| Execution record | Verdict |
|---|---|
| None | Dropped, charging nothing |
| Exists | Kept; its runner settles it |
| Cannot be read | Kept, looked at again next tick |

- The hour covers the gap between reserving and recording, so a reservation
  whose record is about to be written is never dropped.
- On Postgres the claim locks the rows with `FOR UPDATE SKIP LOCKED` and holds
  them while each record is read, so two servers never resolve the same
  reservation. The whole pass is one serializable transaction.
- A serialization failure retries the whole pass, up to 10 attempts
  ([Transactions](database.md#transactions)).
- No provider is called.
- Only providers with quota pools reserve anything.
- The quota blocks the [proxy](#service-routes) holds for services have no
  execution record. A running server settles or replaces each within about 5
  minutes, so only the blocks of a server that died reach the hour, and they
  are dropped, charging nothing for what they covered.

**Logs:** info `resolved abandoned quota reservations` with `count` when any
were dropped; warn `upkeep task failed` with `task=resolving abandoned quota
reservations` on error.

### Garbage collection

Deletes what finished runs leave behind once it has been kept long enough.
First the stored output of executions that ended longer ago than the server's
`log_retention` (default `168h`), then every dispatch done longer ago than
`execution_retention` (default `720h`), with its executions and any output
they still have, then every event written longer ago than `event_retention`
(default `168h`) ([Configuration](configuration.md#server-block)). On a
server with a [`cache` block](configuration.md#cache-block), it then deletes
every cache in the bucket saved longer ago than the block's `max_age` (default
`168h`). [`vagabond system gc`](cli.md#system-gc) runs the same pass at once,
through [`POST /v1/system/gc`](api.md#collect-garbage).

| | |
|---|---|
| Interval | 1h, and on `POST /v1/system/gc` |
| At startup | No; the first pass is one interval in |
| Selects | Output of executions whose `ended_at` is before now minus `log_retention`; dispatches whose `done_at` is before now minus `execution_retention`, and their executions; events up to the newest whose `created_at` is before now minus `event_retention`; caches last written before now minus the cache block's `max_age` |
| Touches | Store: `execution_logs`, `dispatches`, `executions`, `events` ([Database](database.md#retention)); the cache bucket |

- The deletes run in one serializable transaction, retried whole on a
  serialization failure, up to 10 attempts
  ([Transactions](database.md#transactions)).
- Events are deleted by index, from the oldest up to the newest one past
  `event_retention`, so those kept never have a gap. A stream asked to resume
  from before the oldest kept is refused with 410
  ([Stream events](api.md#stream-events)).
- The output delete is driven from the stored chunks, so its cost follows the
  output retention keeps rather than every execution ever recorded. The
  dispatch delete reads `dispatches`, which `execution_retention` keeps to
  that many days of runs.
- A dispatch is done once every execution has ended and released its quota
  reservation. One still running, or with an execution still releasing, is
  never deleted, however old.
- Once output is gone, `GET /v1/execution/{id}/logs` answers 200 with an
  empty body. Once a dispatch is gone, `GET /v1/dispatch/{id}` and
  `GET /v1/execution/{id}` of its executions answer 404, and
  `vagabond job status` no longer lists it.
- Quota usage is never deleted: the ledger keeps past periods.
- The cache bucket is pruned even when the store's deletes fail. A cache that
  fails to delete is reported, and the rest still go. The bucket holds only
  caches, since everything in it past `max_age` is deleted.
- Idempotent, so several servers running it at once is harmless.

**Logs:** info `collected old executions` with `logs`, `dispatches`,
`executions` and `events`, the counts deleted, when anything was; info
`deleted old caches` with `count`, when any were; warn
`upkeep task failed` with `task=collecting old executions` and the error. A
pass through the API that fails answers the error instead
([Errors](api.md#errors)).

### Dispatch claim

Takes over dispatches whose owner stopped renewing their lease before every
execution was released, and resumes each ([Resuming](dispatch.md#resuming)).

| | |
|---|---|
| Interval | 30s |
| At startup | Once, before serving |
| Selects | Dispatches not done (`done_at` null) whose lease expired, running or ended, except those this server is running |
| Sets | Owner to this server, epoch up by one, lease to 60s from now |

- The claim is one statement, so two servers never claim the same dispatch.
- The new epoch makes the store refuse every later write under the old
  lease, so the previous owner, if it is still alive, stops at its next write.
- Each claimed dispatch is resumed in its own goroutine, on a context that
  outlives server shutdown. A cancel requested before the claim is acted on
  at once.
- A dispatch whose executions cannot be read stays open; its new lease lapses
  and a later claim tries again.

**Logs:** warn `upkeep task failed` with `task=claiming abandoned dispatches`
on error; per dispatch, info `dispatch resumed` with `epoch`, then info
`resumed dispatch finished` with `state` and `reason` once every execution is
released, or warn `resuming the dispatch failed` with the error. Every
per-dispatch line carries the dispatch's fields, as the dispatch runner's do.

### Periodic launches

Launches registered jobs that have a
[`periodic`](job-specification.md#periodic-block) block, each time one of their
crons matches.

| | |
|---|---|
| Interval | Until the earliest next launch of any periodic job, 1m at most |
| At startup | At once, without holding up serving |
| Also | Straight after a `job register` or `job stop` on this server or one it has joined |
| Selects | Every job, in any namespace, that has a schedule and is not stopped |
| Touches | Store: `jobs` and `periodic_launches` ([Database](database.md#periodic_launches)); `dispatches`, for a schedule with `prohibit_overlap` |

- A job is due once its next match after its last launch has come. Several
  missed matches make one launch.
- A due launch is claimed by moving the job's last launch to now, checked
  against the version the server read and that the job is not stopped. Only
  the server whose claim changed the row dispatches, so running the loop on
  every server is safe.
- With `prohibit_overlap`, a claimed launch whose job still has a dispatch
  running is skipped, and counts as made.
- Otherwise the claimed version is loaded with no metadata and dispatched as
  `job dispatch` would, on a [dispatch runner](#dispatch-runner).
- One job failing does not hold up the others. A job whose launch failed
  waits for its next match rather than retrying at once.
- A job registered through a server this one hasn't joined is seen within
  the 1m limit.

**Logs:** info `periodic launch` with `namespace`, `job`, `job_version` and
`dispatch_id`; info `periodic launch skipped` with `reason` when overlap is
prohibited; warn `upkeep task failed` with `task=launching periodic jobs` and
every failing job's error joined.

### Deployer

Brings each registered [service](services.md)'s deployments in line with its
current version and the providers that may host it, through each provider's
[`Service`](writing-a-provider.md#the-service-interface) calls.

| | |
|---|---|
| Interval | 5s, which stays because each pass also asks providers whether their deployments are ready |
| At startup | At once, without holding up serving |
| Also | Straight after a `job register` or `job stop` on this server or one it has joined |
| Selects | Every service job, in any namespace, that is not stopped, and every deployment |
| Touches | Store: `jobs`, `job_versions` and `deployments` ([Database](database.md)); the providers' `Deploy`, `Deployment` and `Undeploy` |

Each pass plans the current version's task as `job plan` does, and records a
deployment, state `deploying`, for each provider in the plan's `Deploys`: the
admitted ones, then those rejected only for reasons that may clear. Then it
moves every deployment on:

| Deployment | Step |
|---|---|
| Its provider no longer configured | Record deleted; what it deployed is left on the platform |
| `removing` | `Undeploy`, then the record deleted |
| Wanted, `deploying` | `Deployment`; when the platform holds nothing under its ID, `Deploy`. `ready` or `failed` is recorded; still `deploying` 10m after it was recorded or last changed, it fails with `not ready after 10m0s` |
| Wanted, `failed` 5m ago or more | Back to `deploying`, and `Deploy` at once |
| Wanted, `ready`, or `failed` less than 5m ago | Left as it is |
| An older version, `ready`, while the current version is not yet `ready` on the same provider | Left serving |
| Any other | Marked `removing`, `Undeploy`, then the record deleted |

- Every change is conditional on the state the pass read, and a record is
  created only where none exists for the same version and provider, so
  servers running the pass at once neither duplicate a deployment nor need a
  lease. A change another server made first is no error; the next pass reads
  it.
- A deploy the provider refuses fails the deployment, its error the detail.
  An error asking after one, or undeploying one, is logged and tried again on
  the next pass.
- One service or deployment failing does not hold up the others.
- The 5s interval is how soon a service registered through another server is
  deployed.

**Logs:** info `deploying service` with `deployment_id`, `namespace`, `job`,
`job_version` and `provider`; info `service deployment ready` with
`deployment_id`, `provider` and `endpoint`; warn `service deployment failed`
with `deployment_id`, `provider` and `detail`; info `removed service
deployment`; warn `deleting a deployment on a provider no longer configured;
anything it deployed is left on the platform`; warn `upkeep task failed` with
`task=deploying services` and every failing service's and deployment's error
joined.

### Dispatch runner

One goroutine per dispatch started through `POST /v1/jobs/run` or
`POST /v1/job/{name}/dispatch`, or by a [periodic launch](#periodic-launches).
Runs the job's tasks in order, starting an
[execution runner](#execution-runner) for each attempt, records how it ended,
then waits for every execution to be released and marks the dispatch done
([Dispatch](dispatch.md)).

- Runs on a context detached from the request, so the request returns the
  dispatch ID at once.
- Cancelled only by `DELETE /v1/execution/{id}` on one of its executions: at
  once on this server, or through its lease from another
  ([Cancellation](dispatch.md#cancellation)). Server shutdown does not stop
  it; the process exit does, and the dispatch is resumed after its lease
  lapses.
- Retry submissions wait `backoff.initial` doubling to `backoff.max`
  ([Backoff and polling](dispatch.md#backoff-and-polling)).
- The dispatch's ending and done mark are retried until the store takes them,
  250ms doubling to 10s.

**Logs:** info `dispatch started`; info `dispatch finished` with `tasks` and
`succeeded`, or warn `dispatch finished without an answer` with `tasks` and
`error`, once every execution is released. Every line about the dispatch,
the dispatcher's own included, carries `dispatch_id`, `namespace`, `job` and
`job_version` from the context the dispatch runs on
([Context fields](logging.md#context-fields)).

### Execution runner

One goroutine per execution: started for each attempt a dispatch makes, and
for each unfinished execution a claim restores. It submits, watches, collects,
settles and releases its execution, in that order, and is the only writer of
its record ([Execution runners](dispatch.md#execution-runners)).

| | |
|---|---|
| Polling | `Status` from 2s doubling to 15s while the execution runs or is `lost` |
| Store writes | Checked against the dispatch's lease, 10s timeout each; one that fails otherwise is retried, 250ms doubling to 10s, until it lands |
| Provider calls | `Status`, `Result`, `Cancel` and `Release` 30s timeout each; `Submit` none |
| `Release` | Retried, 250ms doubling to 10s, until it succeeds or the provider reports the execution unknown |
| Stops | Once its execution is released, or when the store refuses a write under the lease |

- Its task waits only for its first answer; settling and releasing go on
  after the task has moved on.
- A `lost` execution's runner polls until a terminal state, until the
  provider no longer knows it, or until a `Status` failure 24 hours after it
  became `lost` fails it ([Lost executions](dispatch.md#lost-executions)).
- A cancelled dispatch stops the watch: the runner cancels the execution at
  its provider, then collects, settles and releases it.
- A refused write means another server claimed the dispatch; the runner stops
  without another provider call.

**Logs:** warn `store write failed, retrying` with `error` for each failed
write; warn `releasing provider leftovers failed, retrying` with `error` for
each failed `Release`. Both are `component=dispatch`, and carry
`execution_id` beside the dispatch's fields.

### Lease renewal

One goroutine per open dispatch, started or resumed, extending its lease until
every execution is released ([Leases](dispatch.md#leases)).

| | |
|---|---|
| Interval | 20s, first renewal 20s after the dispatch starts |
| Extends to | 60s from the renewal |
| Timeout | 10s per write |
| Stops | When the dispatch is done, or when the lease is found taken |

- Any failure but a stale lease is ignored; two renewals can fail before the
  lease lapses.
- A stale lease (the dispatch is done, or another server claimed it) marks the
  lease lost: every runner under it stops, the dispatch starts no further task
  and does not write its ending.
- Each renewal returns any cancel requested from another server; one that
  carries a request cancels the dispatch. The `stopping` event a request
  writes, heard from any server, renews at once, so the dispatch stops without
  waiting for the next tick.
- Runs on a context detached from the dispatch, so a cancelled dispatch keeps
  its lease until every execution is released.

**Logs:** none.

### Output capture

Two goroutines per running execution whose provider holds its output
(`cloud-run`, `cloud-build`, `code-engine`, `pool`), started by its runner once
the provider has the work: one calls `CaptureLogs` until the output is whole,
the other stores what has arrived every second.

| | |
|---|---|
| Interval | Stores every 1s; a call that returns early is made again after 1s doubling to 30s |
| Ends | When a call returns the output whole after the runner saw the execution end; three failed calls after the end, or 5 minutes; the lease moving; shutdown |
| Touches | Provider `CaptureLogs`; store: the execution's output chunks, under the dispatch's lease |

- A capture begins from what the store holds, so one a claimed dispatch
  restores carries on where the last server's stopped.
- A store write that fails is kept for the next; one the lease refused ends
  the capture.
- A capture that ends short sets `LogsTruncated` when the runner records the
  result. It never fails the execution.

**Logs:** warn `capturing output failed` with `error` for every call that
returns early, which on Cloud Run names why the tail ended; warn `reading
stored output back failed, retrying` when a resumed capture cannot read the
store; warn `output left incomplete` when a capture ends short. Each carries
the execution's `execution_id` and its dispatch's fields.

### Output follow

One goroutine per `GET /v1/execution/{id}/logs?follow=true` request, on
whichever server it reaches, reading the execution's stored output and record
and sending new output to the client, flushing every write.

| | |
|---|---|
| Interval | Record and output read again every 1s |
| Ends | After a read made once the record was terminal; at once when the client goes or shutdown begins |
| Touches | Store: the execution record and its output |

- A record that cannot be read is tried again the next second.
- The follow never writes the record, and never reaches the provider.

**Logs:** warn `reading stored output ended early` with `execution_id` and
`error`.

### Agent listener

Accepts agent connections on the `server` block's `agent_bind` address
([configuration](configuration.md#server-block)) and runs one goroutine per
session ([agent](agent.md)).

- Each connection is a yamux session. yamux sends a keepalive every 30s on
  both sides and closes a session whose keepalive fails, which is how a dead
  peer is detected.
- A node is registered while its session holds. When the session ends, the
  node is removed; its executions are `lost` until it returns.
- Every registration is answered with the held workloads whose execution is
  released or was never recorded, one execution record read per workload,
  which the agent releases ([agent](agent.md#releasing-what-nothing-needs)),
  and those it cancels: running past the node's drain deadline, or a service
  instance whose deployment is gone or `removing`. A report holding any
  instance also lists every deployment once; when that read fails, its
  instances are left alone ([Service instances](agent.md#service-instances)).
- An agent reconnecting under the same name replaces its old session.
- A failed accept, such as one out of file descriptors, is retried, waiting
  5ms doubling to 1s while accepts keep failing.
- The listener closing while the server runs stops the server, API included,
  with `serving agents: agent listener closed`, since no agent could connect
  again.
- On shutdown the listener closes and every session is closed.

**Logs:** all `component=nodes`. Info `serving agents` with `listen_addr`;
info `node registered` with `node`, `pool`, `remote_addr`, `cpu`, `memory`
and `held`, only when the node was not already connected; warn `node
disconnected` with `node`; warn `agent connection failed` with `remote_addr`
and `error` when a session cannot be opened; warn `accepting agent
connections failed, retrying` with `error` for each failed accept.

### Peer listener

Accepts other servers' connections on the `server` block's `peer_bind`
address ([configuration](configuration.md#server-block)), one goroutine per
session. Without `peer_bind` there is no listener and no joining.

- Each connection is a yamux session, accepted as an agent's is: a TLS
  handshake within 10s on a `peer_tls` listener, keepalives, and failed
  accepts retried 5ms doubling to 1s.
- On it the server answers three calls: `Watch`, a stream described below;
  `Reserve`, setting aside room on one of them under the same lock its own
  placements take; and `Unreserve`.
- `Watch` first sends this server's own nodes with the room free on each, and
  sends that list again each time a node connects or leaves or room is
  reserved or released. In between, it sends each event this server saves
  ([Stream events](api.md#stream-events)). A caller that falls 1024 events
  behind has its stream ended with `ResourceExhausted`, and dials again.
- A stream the other server opens names one of this server's nodes, and is
  joined to a stream on that node's agent session. Calls to the node and
  requests to its service instances pass this way.
- A session that ends is forgotten; the other server dials again.

**Logs:** all `component=nodes`. Info `serving peers` with `listen_addr`;
warn `peer connection failed` with `remote_addr` and `error`; warn
`accepting peer connections failed, retrying` with `error`.

### Joining peers

Dials every server in `join` and keeps a list of each one's nodes
([Multiple servers](deployment.md#multiple-servers)).

- Every 10s each `join` host is looked up again. An address not yet dialled
  is dialled, presenting the `peer_tls` certificate.
- A server that answers with this server's own name is this server; that
  address is never dialled again.
- Each peer is watched through its `Watch` stream. Its nodes join this
  server's own in plans, placements, `GET /v1/nodes` and the service proxy.
  Its events wake this server's event streams, launch and deploy passes, and
  the lease of a run someone asked to stop. Every server joins every other,
  so an event is never passed on a second time.
- A stream that breaks, or a peer whose yamux keepalive fails, within about
  30s of it going away, drops the peer and its nodes. The address is dialled
  again at the next lookup.
- Room on a peer's node is reserved and released by calling that peer, each
  release with a 5s timeout.

**Logs:** all `component=nodes`. Info `joined a peer` with `peer_addr` and
`peer_name`; warn `looking up a peer failed`, `connecting to a peer failed`
and `lost a peer`, each with `peer_addr` and `error`; warn `relaying to a
peer's node failed` with `node` and `error`.

### Proxy listener

Takes requests for [services](services.md) on the `proxy` block's `bind`
address, default `0.0.0.0:4750`, one goroutine per request
([Service proxy](api.md#service-proxy)). Without a `proxy` block there is no
listener, and no route refresh.

- Each request is matched to a service by its host, its caller checked, and
  sent through each provider in route order until one answers. The answer is
  the service's own, or the proxy's 404, 401, 403, 502 or 503.
- Before a provider takes a request, the proxy holds a quota block for its
  deployment, reserving one when it holds none or the one it holds is 80%
  spent. A provider whose pools refuse the block is left out for 15s.
- A response streams through as it comes, and an upgraded connection is
  carried both ways for as long as it lasts.
- On a `containerd` or `firecracker` provider, a request may wait up to 2m
  for an instance to start and pass its check ([Tunnels](#tunnels)).
- The listener closing while the server runs stops the server, with
  `serving services: ...`.
- On shutdown the listener stops taking requests and gives those in flight
  10s, then the route refresh stops and every block held is settled with what
  it covered.

**Logs:** info `serving` with `listen_addr` and `tls`, and info `stopped`, as
the API listener logs them; warn `a provider failed to answer for a service`
with `namespace`, `service`, `provider` and `error`. Requests are counted and
traced, not logged ([Telemetry](telemetry.md)).

### Service routes

Rebuilds which hostname answers for which service, and through which
deployments, from the store, and keeps the proxy's quota blocks settled.

| | |
|---|---|
| Interval | 2s, with a `proxy` block |
| At startup | Once, before the proxy serves |
| Touches | Store: service jobs, their versions and `deployments`; the ledger, for the blocks it settles or replaces; each newly routed deployment's provider `Transport` |

- Each service is routed to the newest `ready` deployment on each provider,
  the providers ranked as admission ranks them for one block of the
  service's usage. A provider admission rejects, its pools unable to hold one
  more block included, is left out until it would admit again.
- A deployment's transport and meter are built the first time it is routed,
  and kept while it stays routed. One whose transport cannot be built is left
  out, and its service still routes through its other providers.
- A block whose deployment has gone cold, with no request in flight and the
  platform's linger passed, is settled. One held 5m while its deployment is
  busy is replaced, the old one settled. A block whose deployment is routed
  no more is settled, and requests still under way on it finish.
- A failed read keeps the routes last built, so the proxy keeps answering
  through a store outage, but no new block can be reserved.
- The 2s interval is how soon a service registered or stopped, or a
  deployment become `ready` or removed, through any server, is routed.

**Logs:** warn `upkeep task failed` with `task=refreshing service routes`;
the same task names a failure to settle blocks at shutdown.

### Store health

There is no store health loop. `GET /v1/health` pings the store on each
request with a 5s timeout: 200 with `Store` `ok`, or 503 with `Store`
`unreachable` and `StoreError`. The server recovers from an outage without a
loop of its own: runners retry their writes until the store takes them, each
upkeep loop retries on its next tick, and the claim takes dispatches whose
lease lapsed meanwhile ([Store outage](dispatch.md#store-outage)).

### Node reservations

Dispatch holds room on a node between reserving it, before the execution is
recorded, and the node reporting the workload. Nothing sweeps these; they are
checked when a node's free room is computed.

| | |
|---|---|
| Reservation covers | 2m, or until the node reports the workload |
| Removed | When the node reports the workload, past 2m, on `Release`, or when `Submit` fails for any reason: the task did not translate, the node left, refused it for room, or returned any other error |

Room is counted once per node, whichever provider reserved it.

## Agent

### Server connection

Holds one session to the server and dials again whenever it drops.

| | |
|---|---|
| Backoff | 1s, doubling to 30s |
| Reset | To 1s after a session that registered and then dropped |
| Keepalive | yamux, 30s |

- A dial or registration failure counts as a failed connection and grows the
  backoff.
- Workloads keep running while disconnected; they belong to containerd and
  vagabond-firecracker, and the agent reports them when it reconnects.

**Logs:** all `component=agent` with `server_addr`. Info `connected` with
`node` and `pool`; warn `lost the server`; warn `connecting to the server
failed` with `error` and `retry_in` (the next wait).

### Certificate reload (agent)

Reads `-tls-cert` and `-tls-key` again on `SIGHUP`
([Certificates](agent.md#certificates)).

| | |
|---|---|
| Trigger | `SIGHUP`, with the `-tls-*` flags |
| Touches | The certificate and key files |

- The open session carries on; the next connection presents the new pair.
- A pair that cannot be read, or that names another common name, keeps the
  pair before.

**Logs:** `component=agent`. Info `reloaded the certificate`; warn `reloading
the certificate failed` with `error`.

### Workload report

Re-registers the node with every workload its executors hold, each with what
it takes, its declared CPU and memory and its executor's overhead, and
whether it is still running. The server sizes the node's free room from these
reports.

| | |
|---|---|
| Interval | 10s |
| Also | On connecting, after every submit that succeeds, and after every cancel or release, whether or not it succeeded |
| Touches | containerd container list, vagabond-firecracker's `Held`; server `Register` |

- Change signals coalesce: one pending signal covers any number of changes.
- The 10s report catches a workload finishing on its own.
- A failed report is not fatal; the next one carries everything.
- The server's answer lists workloads to release; each is released as the
  server's `Release` would be, which signals another report.
- It also lists workloads to cancel, past the node's drain deadline or
  service instances no longer deployed; each still running is cancelled as
  the server's `Cancel` would be.
- Each report marks the held workloads that are service instances with the
  deployment each serves.

**Logs:** warn `reporting workloads failed` with `error`; info `released a
workload the server has no use for` with `execution_id`, or warn `releasing a
workload the server has no use for failed` with `execution_id` and `error`;
info `cancelled a workload the server stopped` with `execution_id`, or warn
`cancelling a workload the server stopped failed` with `execution_id` and
`error`.

### Idle instance stop

Stops each [service instance](agent.md#service-instances) no request has
used for the provider's `idle`, so an idle service holds no room.

| | |
|---|---|
| Interval | 10s, before each timed report |
| Selects | Instances with no tunnel open whose last tunnel closed, or which started, at least `idle` ago |
| Touches | The instance's executor, as `Cancel` |

- The instance list is in the agent's memory only. After a restart the
  server has the instances released, and the next request starts a new one.
- An instance whose stop fails is tried again on the next report. One that had
  already ended is not logged as stopped.
- A stopped instance stays held until the server's answer to a report
  releases it.

**Logs:** info `stopped an idle service instance` with `execution_id`; warn
`stopping an idle service instance failed` with `execution_id` and `error`.

### Tunnels

One goroutine pair per tunnel the server opens on the session, copying bytes
between it and a service instance's port
([Tunnels](agent.md#tunnels)).

| | |
|---|---|
| Opening | A stream that shows within 10s that it is a tunnel, then names the instance; anything else on the session is gRPC |
| Connect | The instance's address and port, 5s at most |
| Ends | When either side closes |

- A tunnel for a workload the agent does not hold as an instance, or one it
  cannot connect to, is refused with the reason, such as
  `no instance <id> on this node`.
- An open tunnel keeps its instance from the idle stop.

**Logs:** none on the agent; the proxy logs a provider failing to answer.

### Timeout watcher

One goroutine per workload that declares a timeout, stopping it once it has
run that long.

| | |
|---|---|
| Deadline | Workload start plus its timeout |
| Stop | SIGTERM, then SIGKILL 10s later if it has not exited |
| Started | On submit, and for every held workload when the agent starts |

- Start time and timeout are stored as container labels, so a restarted agent
  watches the same deadline.
- A workload without a timeout, or without a recorded start, gets no watcher.
- A watcher that cannot load the task exits and leaves the workload running.

**Logs:** none.

### Log stream

One goroutine per `StreamLogs` call from the server's output capture, copying
the workload's output from the requested offset as it grows: a container's log
file, or a microVM's output through vagabond-firecracker's `ReadLogs`.

| | |
|---|---|
| Interval | 250ms between reads, each followed by a task status check for a container; for a microVM, only when a read brought nothing new |
| Ends | After a last read once the workload is terminal or released, or when the server stops listening |
| Touches | `<data-dir>/logs/<id>.log` and containerd task status; or vagabond-firecracker's `ReadLogs` |

**Logs:** none on the agent; the server logs a broken stream.

### Log trim

Frees the front of every container's log past `-max-log-mib`, so a workload
printing without end cannot fill the disk. vagabond-firecracker trims its
microVMs' logs itself after each write ([Output](firecracker.md#output)).

| | |
|---|---|
| Interval | 10s |
| Touches | Every `<data-dir>/logs/*.log` |
| Frees | Whole 256 KiB chunks before where the kept part begins, as a hole: the file keeps its length, so offsets still count from the first byte |

- A log released between the listing and the trim is skipped.
- A log that cannot be trimmed keeps growing until its workload is released.

**Logs:** `component=executor`. Warn `trimming a workload's output failed`
with `error`.

### Cache save

One goroutine per container released after exiting 0 with a
[`cache`](job-specification.md#cache-block) whose key was not saved yet,
packing and uploading its cache directories, so `Release` returns without
waiting for the upload.

| | |
|---|---|
| Starts | When `Release` moves the cache directories out of the workload's files into `<data-dir>/caches/staging` |
| Ends | When the upload ends, or after 30 minutes |
| Touches | `<data-dir>/caches`; the bucket, through the save URL the server signed |

- The archive is kept under `<data-dir>/caches/copies` once uploaded, so the
  next workload on the node restoring it skips the download
  ([Cache copies](agent.md#cache-copies)).
- The agent does not wait for saves when it stops. A save it cuts off leaves
  the key unsaved, and the next run restores from a restore key.

**Logs:** `component=cache`. Info `saved cache` with `cache_key`; warn
`saving cache failed` with `cache_key` and `error`.

### Image cleanup

Removes the images in each executor's containerd namespace that no container
names and no submission has pulled within `-image-retention`, so a node does
not keep every image it has ever run. Every submission pulls its image, which
updates the image's record even when nothing is downloaded, so an image in
regular use is never removed.

| | |
|---|---|
| Interval | 1h, the first an hour after the agent starts; none with `-image-retention 0` |
| Touches | containerd containers and images in `vagabond`, and in `vagabond-firecracker` with `-firecracker` |
| Removes | Each image whose record was last updated `-image-retention` or more ago, 7 days by default, and that no container names |
| Frees | The image's content and snapshots, which containerd collects before the removal returns |

- A submission holds off a removal from its pull until its container exists,
  so an image is never removed between the two.
- A container made by an agent from before this cleanup names no image, so
  its image can be removed while it runs; the workload keeps running, since
  containerd keeps a container's snapshot and the layers under it.
- An image that cannot be removed is reported; the rest are still removed.

**Logs:** `component=executor`. Info `removed an unused image` with `image`;
warn `removing unused images failed` with `error`.

## Multiple servers

Several servers can share one store. Every loop runs on every server; the
store keeps them apart:

| Service | Coordination |
|---|---|
| Dispatch claim | One `UPDATE ... RETURNING` statement: a lapsed dispatch goes to exactly one server, under a new epoch |
| Periodic launches | One `UPDATE` per launch, guarded by the last launch and version the server read: each launch is made by exactly one server |
| Deployer | One deployment per version and provider: an `INSERT ... ON CONFLICT` returns the row another server stored first. Each state change is an `UPDATE` guarded by the state the server read. Every provider call can be repeated with the same deployment ID |
| Service routes | Per-server reads of the same tables: a change made through one server reaches every proxy within 2s. Each server meters only the requests its own proxy sends, in blocks of its own |
| Execution runners | Every execution and output write is checked against the dispatch's lease, so only the current holder's land; a runner whose write is refused stops |
| Reservation reaper | Row locks with `SKIP LOCKED`: each stale reservation is resolved by one server |
| Garbage collection | Deleting what another server already deleted deletes nothing |
| Disabled provider read | Per-server reads of one table; a change made through one server reaches the rest within 5s |
| Signing key refresh | A rotation inserts only while no recent key exists, so one key is stored; a key signs only once every server has had 10 minutes to read it; deleting a key another server deleted is not an error |
| Usage refresh, capability refresh | Per-server reads; nothing to coordinate |
| Agent sessions | Per server. An agent connects to one server. Servers joined to each other list each other's nodes and reserve room on them through the server holding the node; without `join`, a node's pools exist only on its own server |
| Migrations | A `goose_lock` row with a 30s lease: servers starting together migrate one at a time ([database](database.md#migrations)) |
