---
title: "Database"
seoTitle: "Database: Postgres, CockroachDB and Migrations"
description: "The PostgreSQL or CockroachDB store: connection strings, migrations, the schema, the in-memory -dev store, outages and backups."
weight: 430
---

`vagabond server` keeps registered jobs, dispatch and execution records, and
quota usage in PostgreSQL or CockroachDB. One implementation serves both over
the Postgres wire protocol, through pgx v5. Every server sharing a deployment
points at the same database.

## `store` block

```hcl
store {
  dsn = "postgres://vagabond@db.internal:5432/vagabond?sslmode=verify-full"
}
```

| Name | Type | Required | Description |
|---|---|---|---|
| `dsn` | string | yes | Connection string, parsed by `pgxpool.ParseConfig` |

The block is required unless the server runs with `-dev`. Full syntax and
diagnostics: [configuration](configuration.md#store-block).

### DSN forms

URL and `key=value` forms are both accepted:

```hcl
dsn = "postgres://vagabond@db.internal:5432/vagabond?sslmode=require"
dsn = "host=db.internal port=5432 user=vagabond dbname=vagabond sslmode=require"

# CockroachDB
dsn = "postgres://vagabond@crdb.internal:26257/vagabond?sslmode=verify-full&sslrootcert=/etc/vagabond/ca.crt"
```

| Parameter | Default here | Notes |
|---|---|---|
| `connect_timeout` | 5s when the DSN sets none | Bounds each connection attempt, so an unreachable database fails a request quickly |
| `sslmode` | libpq default (`prefer`) | Use `verify-full` across an untrusted network |
| `pool_max_conns` | pgx default: the greater of 4 and the CPU count | pgxpool parameter |
| `pool_min_conns` | 0 | pgxpool parameter |
| `pool_max_conn_lifetime` | 1h | pgxpool parameter |
| `pool_max_conn_idle_time` | 30m | pgxpool parameter |
| `pool_health_check_period` | 1m | pgxpool parameter; a background check of idle connections |

Standard libpq environment variables fill anything the DSN leaves out
(`PGHOST`, `PGUSER`, `PGSSLMODE`, ...).

### Passwords

Keep the password out of the configuration file:

| Source | Example |
|---|---|
| `PGPASSWORD` in the server's environment | `Environment=PGPASSWORD=...` or `EnvironmentFile=` in the systemd unit |
| `~/.pgpass` of the user the server runs as, mode `0600` | `db.internal:5432:vagabond:vagabond:secret` |
| `PGPASSFILE` naming another passfile | `PGPASSFILE=/etc/vagabond/pgpass` |

A password in the DSN also works and ends up in the configuration file.

## Startup

In order, before the server listens:

| Step | Failure |
|---|---|
| Parse the DSN | `could not open the store: parse dsn: ...` |
| Connect and ping | `could not open the store: the store is unreachable: ...` |
| Apply pending migrations | `could not prepare the store: apply migrations: ...` |
| Verify the schema version | `could not prepare the store: database schema is at version N, ...` |
| Read current quota usage | `could not read quota usage: ...` |

Any failure exits with status 1. There is no retry loop at startup; run the
server under a supervisor that restarts it.

## Migrations

| | |
|---|---|
| Tool | [goose](https://github.com/pressly/goose) v3, Postgres dialect |
| Source | `internal/state/postgres/migrations/*.sql`, embedded in the binary |
| Applied | At every `vagabond server` start, pending ones only |
| Version table | `goose_db_version`, created by goose |
| Lock | One row in `goose_lock`, created by goose, held while migrating |
| Expected version | `21` in this release (`SchemaVersion`) |
| Connection | A separate `database/sql` connection opened from the DSN as written and closed after; the 5s `connect_timeout` default does not apply to it |

After migrating, the server reads `MAX(version_id)` from `goose_db_version`
where `is_applied` is true, and requires it to equal the version it was built
for:

| Database version | Result |
|---|---|
| Equal | Starts |
| Lower | Refuses: `older than the 21 this binary expects; a migration may have failed partway` |
| Higher | Refuses: `newer than the 21 this binary expects; upgrade vagabond` |

- There is no command to migrate down. The files carry `Down` sections, but
  the binary never runs them. Rolling back a release means restoring a backup
  taken before the upgrade.
- Servers take turns migrating. Each checks for pending migrations only while
  it holds the `goose_lock` row, so servers starting together on a new release
  apply each migration once.
- The lock has a 30-second lease, renewed every 5 seconds while the server
  migrates. A server that dies holding it blocks the others until the lease
  runs out.
- A server waiting for the lock retries every 5 seconds. After 5 minutes it
  exits: `could not prepare the store: apply migrations: acquire lock ... after
  retries: ...`.
- The version is checked at startup only. A server already running when a
  newer binary migrates the database keeps running.

| Version | File | Change |
|---|---|---|
| 1 | `00001_quota.sql` | `quota_usage`, `quota_reservations`; index `quota_reservations_pool (provider, pool, period)` |
| 2 | `00002_quota_namespaces.sql` | `namespace` on both quota tables, in their primary keys; `quota_reservations_pool` rebuilt as `(namespace, provider, pool, period)` |
| 3 | `00003_executions.sql` | `executions` |
| 4 | `00004_jobs.sql` | `jobs`, `job_versions`, `executions.dispatch_id`; index `executions_job` |
| 5 | `00005_dispatches.sql` | `dispatches` |
| 6 | `00006_dispatch_leases.sql` | `dispatches.tasks`, `owner`, `lease_until`; index `dispatches_lease`; `executions.cpu`, `memory` |
| 7 | `00007_execution_release.sql` | `executions.released_at`, backfilled for rows with a result; index `executions_unreleased` |
| 8 | `00008_execution_reason.sql` | `executions.reason`, `''` for existing rows |
| 9 | `00009_execution_logs.sql` | `execution_logs`, holding each existing row's output as chunk 0; `executions.logs_start` and `logs_at`, backfilled for rows with a result; `executions.logs` dropped |
| 10 | `00010_dispatch_ownership.sql` | `dispatches.epoch` (`1` for existing rows), `cancel_requested_at` and `done_at`, the last backfilled for ended dispatches whose executions are all released, so one with an unreleased execution is claimed and finished; `executions.timeout_ms`, `0` for existing rows; executions with no dispatch marked released; `quota_reservations.cpu` and `memory` dropped; index `dispatches_lease` rebuilt as `(lease_until) WHERE done_at IS NULL`; index `executions_unreleased` dropped |
| 11 | `00011_execution_node.sql` | `executions.node`, `''` for existing rows |
| 12 | `00012_disabled_providers.sql` | `disabled_providers`, empty |
| 13 | `00013_periodic_jobs.sql` | `jobs.crons` (`'{}'` for existing rows), `time_zone` and `prohibit_overlap`; `periodic_launches`, empty; index `dispatches_running` |
| 14 | `00014_signing_keys.sql` | `signing_keys`, empty |
| 15 | `00015_dispatch_meta.sql` | `dispatches.meta` (`'{}'` for existing rows); index `dispatches_job` |
| 16 | `00016_dispatch_and_reaper_indexes.sql` | Indexes `executions_dispatch` and `quota_reservations_created` |
| 17 | `00017_disabled.sql` | `disabled_providers` renamed `disabled`, with `kind` (`'provider'` for existing rows) and `drain_deadline`; primary key `(kind, name)` |
| 18 | `00018_deployments.sql` | `jobs.service`, `FALSE` for existing rows; `deployments`, empty, unique on `(namespace, job, version, provider)` |
| 19 | `00019_events.sql` | `events`, empty; index `events_created_at`; `event_head`, empty until the first event is written |
| 20 | `00020_job_patches.sql` | `job_versions.patches`, `'[]'` for existing rows |
| 21 | `00021_event_detail.sql` | `events.task`, `node` and `dispatch_id`, `''` for existing rows; `events.meta`, `'{}'` for existing rows |

## Schema

No sequences, triggers or foreign keys; relationships are by ID only. Every
timestamp is `TIMESTAMPTZ`.

Interactive version, with columns and indexes on each table:
[Database schema](https://vagabond.munchbox.cc/diagrams/database-schema/).

| Table | Primary key | Holds |
|---|---|---|
| `jobs` | `(namespace, name)` | Each registered job's current version, whether it is stopped, and the schedule that version launches by |
| `job_versions` | `(namespace, name, version)` | Every registered version's source as written, the job plugins' patches to it, and the fingerprint of both |
| `periodic_launches` | `(namespace, name)` | When each periodic job last launched |
| `dispatches` | `dispatch_id` | One row per run of a job: state, error, task count, lease owner, epoch and expiry, a requested cancel, when it was done |
| `executions` | `id` | One row per attempt of one task on one provider, with its result and stored output |
| `deployments` | `id` | One row per version of a service job on one provider, with where it stands and where the platform serves it |
| `quota_usage` | `(namespace, provider, pool, period)` | Settled usage per pool per period |
| `quota_reservations` | `(execution_id, namespace, pool)` | Usage held by executions not yet settled |
| `disabled` | `(kind, name)` | Providers and agent nodes an operator turned off with `provider disable`, `node disable` or `node drain`, with when, by whom, and a drain's deadline |
| `signing_keys` | `id` | The private keys the servers sign workload identity tokens with |
| `events` | `idx` | One row per change an [event stream](api.md#stream-events) sends: a job registered, stopped or purged, a run started or ended, an execution or deployment changing state |
| `event_head` | `one` | One row: the index of the newest event written |
| `goose_db_version` | goose's | Applied migrations |
| `goose_lock` | goose's | The migration lock: who holds it and until when |

### `jobs` and `job_versions`

| Column | Meaning |
|---|---|
| `jobs.version` | Current version, pointing into `job_versions` |
| `jobs.stopped` | Set by `DELETE /v1/job/{name}`; cleared by the next register, which always creates a version |
| `jobs.crons`, `time_zone`, `prohibit_overlap` | The current version's [`periodic`](job-specification.md#periodic-block) block, with the zone and overlap rule filled in. `crons` is `'{}'` for a job with no block or a disabled one |
| `jobs.service` | Whether the current version is a service job, which the deployer deploys rather than dispatches |
| `job_versions.source` | Job file as submitted |
| `job_versions.patches` | JSON array of the [job plugins'](job-plugins.md) changes, `{"plugin", "ops"}` each, `ops` an RFC 6902 JSON patch; applied in order after the source is parsed, at every launch. `'[]'` for a version no plugin changed |
| `job_versions.fingerprint` | SHA-256 of the `hclwrite`-formatted source, followed by each patch's plugin name and operations; registering an unchanged, running job creates no version |

Registering reads the current version and inserts the next in one
serializable transaction. When the new version makes the job periodic, and the
old one was not or the job was stopped, the same transaction writes the
registration time to `periodic_launches`.

A purge (`DELETE /v1/job/{name}?purge=true`) deletes the job's `jobs` row,
every `job_versions` row and its `periodic_launches` row in one serializable
transaction. Its `dispatches` and `executions` name the job as text and stay
until [garbage collection](background-services.md#garbage-collection).

### `periodic_launches`

| Column | Meaning |
|---|---|
| `namespace`, `name` | The job |
| `launched_at` | When the job last launched, or when it became periodic if it has not launched since |

A launch is claimed with one `UPDATE` that moves `launched_at` from the value
the server read to the current time, while `jobs` still has the version the
server read and the job is not stopped. Of several servers making the same
launch, only one changes the row, and only that one dispatches. A row stays
when its job stops or loses its schedule, and is overwritten when the job
becomes periodic again; a purge deletes it.

### `dispatches`

| Column | Meaning |
|---|---|
| `state` | `running`, `succeeded`, `failed`, `unanswered` |
| `error` | Why an `unanswered` run got no answer; `''` otherwise |
| `tasks` | Tasks the job declares |
| `meta` | The metadata the run's tasks saw, a JSONB object of strings: the job's `meta` block overridden by what the run supplied, with each [secret](job-specification.md#secret-metadata) key's value stored as `[redacted]`; `'{}'` for none |
| `owner` | Process holding the lease, `server:<host>:<pid>` |
| `epoch` | Claims of the lease: `1` when the dispatch starts, one more at each claim. A claim to `7` ends the dispatch rather than resuming it ([Resuming](dispatch.md#resuming)) |
| `lease_until` | Lease expiry; renewed every 20s to 60s ahead until the dispatch is done |
| `ended_at` | When the verdict was written; null while running |
| `cancel_requested_at` | When a server that does not hold the dispatch asked for it to be cancelled; the first request's time is kept. Null otherwise |
| `done_at` | When every execution was released, which ends the lease; null until then |

Index `dispatches_lease (lease_until) WHERE done_at IS NULL` serves the claim
query. Index `dispatches_running (namespace, job) WHERE state = 'running'`
answers whether a job still has a dispatch running, for a schedule with
`prohibit_overlap`. Index `dispatches_job (namespace, job, created_at)` lists a
job's dispatches newest first. Finishing matches `state = 'running'`, and renewing and closing match
`done_at IS NULL`, each with the caller's `owner` and `epoch`, so only the
lease holder can end a run or keep it. Claiming is one `UPDATE ... RETURNING`
that increments `epoch`. See [dispatch](dispatch.md#leases). Garbage
collection reads the whole table for rows whose `done_at` is past
`execution_retention`, a table that retention keeps small, and deletes them
with their executions ([Retention](#retention)).

### `executions`

| Column | Meaning |
|---|---|
| `dispatch_id` | The run it belongs to |
| `task`, `provider`, `attempt` | What ran where; attempts count from 1 |
| `node` | The agent node it runs on, for a `containerd` or `firecracker` provider; `''` otherwise |
| `previous_id` | The attempt this one rerouted from; `''` on the first |
| `state` | `pending`, `submitted`, `accepted`, `running`, `succeeded`, `failed`, `cancelled`, `lost` |
| `provider_id` | The provider's own identifier for the run |
| `failure` | Failure class that ended it without an answer; `''` otherwise |
| `cpu`, `memory`, `timeout_ms` | Declared millicores, MiB and timeout, for charging without the job |
| `exit_code`, `duration_ms` | Null until a result is recorded |
| `billed_cpu`, `billed_memory`, `billed_ms` | What the provider reported billing, when it reports it |
| `logs_at` | When the output was captured into `execution_logs`; null until then |
| `logs_start` | First byte of output still stored; above 0 once the front was dropped past the ceiling |
| `logs_truncated` | The provider gave less output than the task printed |
| `reason` | Why the platform ended the workload, in its words; `''` when it did not say |
| `released_at` | When what the provider left behind was released; null until then |
| `created_at`, `started_at`, `ended_at` | From the ID; on reaching `running`; on a terminal state |
| `updated_at` | Last state change |

Every write, the insert, each save and each output chunk, applies only while
the execution's dispatch is held under the writer's `owner` and `epoch` and is
not done; a write that matches no row is refused as stale. A save carries the
whole record, `released_at` included, so making it twice changes nothing.
Index `executions_job (namespace, job, created_at)` serves job status and an
execution listing narrowed by job; a listing of a whole namespace reads its
rows newest first without an index of its own. Index
`executions_dispatch (dispatch_id, created_at)` lists one dispatch's
executions oldest first, for `GET /v1/dispatch/{id}`, which the CLI reads every
second while it follows a run, for resuming a claimed dispatch, and for
deleting a collected dispatch's executions.

### `execution_logs`

| Column | Meaning |
|---|---|
| `execution_id` | The `executions.id` the output belongs to |
| `seq` | Chunk number; chunk `seq` holds bytes `seq * 256 KiB` onward of the output |
| `data` | Up to 256 KiB of output (`BYTEA`, since output need not be valid UTF-8) |

Primary key `(execution_id, seq)`. Output is kept apart from `executions` so
that reading a record, which the CLI does every second while a job runs, never
reads its output. A byte offset names its chunk, so a read from any offset
needs no index beyond the key.

- A write of chunk `seq` deletes the chunks from `seq` on in the same
  transaction, so a capture that starts again at chunk 0 replaces the last one.
- Past the server's output ceiling the oldest chunks are deleted in the same
  transaction, and `executions.logs_start` records the first byte kept.
- A read takes one chunk per query, so serving 16 MiB holds 256 KiB.

### `quota_usage` and `quota_reservations`

| Column | Meaning |
|---|---|
| `namespace` | `''` for the provider's own pools; otherwise that namespace's share |
| `provider`, `pool` | Labels from the configuration |
| `period` | Calendar key: `2026-09` for monthly, `2026-09-22` for daily, UTC |
| `used`, `amount` | Base units: executions; MiB-ms for `gb_seconds`; millicore-ms for `cpu_seconds`; ms for `seconds` |
| `quota_reservations.created_at` | A reservation older than 1 hour with no execution record is dropped by the reaper |

Index `quota_reservations_pool (namespace, provider, pool, period)` serves the
per-pool sum in the reserve statement. Nothing indexes `period` alone, so the
usage read scans both tables. Index `quota_reservations_created (created_at)`
serves the reaper's select, so inside its serializable transaction it locks the
rows past its cutoff rather than the whole table, and a reserve or settle
running at the same time is less likely to fail as a serialization conflict.

A new period is a key no row has yet, so rollover needs no job. Reserving is
one `INSERT ... SELECT` that writes rows only when every pool has room;
settling deletes the reservation and upserts `quota_usage` in one statement.
Semantics: [Quotas](quotas.md).

### `deployments`

| Column | Meaning |
|---|---|
| `id` | UUIDv7, the deployment's name on the platform |
| `namespace`, `job`, `version` | The service job and the version deployed |
| `provider` | Provider label from the configuration |
| `state` | `deploying`, `ready`, `failed`, `removing` |
| `endpoint` | Where the platform serves it; `''` for an agent pool, whose instances are reached through their nodes |
| `detail` | Why a `failed` deployment failed; `''` otherwise |
| `created_at`, `updated_at` | When the row was written and last changed |

The deployer inserts a row before asking the platform to deploy. An insert for
a version and provider that already has a row returns that row instead
(`ON CONFLICT ... RETURNING`), so servers deploying at once share one. Every
change is one `UPDATE` conditional on the state the server read; a server that
lost the race changes nothing and reads again. A row is deleted once the
platform no longer holds the deployment, so the table holds only what is
deployed, failed or being removed.

### `disabled`

| Column | Meaning |
|---|---|
| `kind` | `provider` or `node` |
| `name` | Provider label from the configuration, or the node name its agent registered with |
| `disabled_at` | When the server took the first `disable` or `drain` request |
| `disabled_by` | Name of the token the request carried or, on a server without tokens, the common name on its client certificate; `''` when it presented neither |
| `drain_deadline` | When a drained node's running workloads are cancelled; `NULL` for a provider and for a node only disabled |

A row means the provider or node is disabled, and
[`provider enable`](cli.md#provider-disable-and-provider-enable) or
[`node enable`](cli.md#node-disable-and-node-enable) deletes it. A disable or
drain of one that already has a row keeps `disabled_at` and `disabled_by`, so
the row shows the first; a drain replaces `drain_deadline`, and a plain disable
keeps it (`ON CONFLICT ... COALESCE`). Every server reads the whole table at
startup and every 5 seconds. A row for a provider no longer in the
configuration, or a node that never reconnects, is ignored; delete it by hand,
or keep it in case the provider or node comes back.

### `signing_keys`

| Column | Meaning |
|---|---|
| `id` | Key ID, carried by every token the key signs and served with its public key |
| `created_at` | When a server made the key |
| `private_key` | The RSA private key, PKCS#8 DER (`BYTEA`), unencrypted |

Every server reads the same keys, so a token one server signs verifies against
the keys any server publishes. The table holds a handful of rows and has no
index beyond its key; a listing reads it whole, newest first.

- A rotation checks for a key made at or after its cutoff and inserts only
  when there is none, in one serializable transaction. Of several servers
  rotating at once with the same cutoff, one inserts its key and the rest find
  that one.
- Deleting a key that is already gone is not an error, so servers deleting the
  same key at once all succeed.
- Keys are not wrapped or encrypted. Anyone who can read this table, or a
  backup of it, can sign tokens Vault accepts for any job; restrict access to
  the database and its backups accordingly.

### `events` and `event_head`

| Column | Meaning |
|---|---|
| `events.idx` | The event's index, from 1, across every namespace |
| `events.created_at` | When the transaction wrote it; garbage collection reads it against `event_retention` |
| `topic` | `job`, `dispatch`, `execution` or `deployment` |
| `namespace`, `job`, `job_version` | What the event belongs to; `job_version` is 0 for a run of a job file |
| `key` | The dispatch, execution or deployment ID, or the job's name |
| `task`, `node`, `dispatch_id` | An execution's task, agent node and dispatch; `''` for the other topics, and `node` off agent pools |
| `provider` | Where an execution ran or a deployment is; `''` for jobs and dispatches |
| `meta` | JSONB object of strings: the metadata a dispatch's `running` event carries, as `dispatches.meta` holds it; `'{}'` for every other event |
| `state` | The state reached |
| `detail` | Why a dispatch, execution or deployment failed; `''` otherwise |
| `event_head.one` | Always `TRUE`, so the table holds one row |
| `event_head.head` | The index of the newest event written |

Events are written by the transaction that makes the change, as its last
statement: it adds the number of events to `event_head.head`, creating the
row on the first write, and inserts them numbered up to the new head. Every
such transaction updates that one row, so the next waits for it to commit,
and indexes follow commit order without gaps. A sequence would not: its
numbers are handed out before commit and lost on rollback. The price is that
writes of events never run in parallel; each holds the row only for the
transaction's last two statements.

A stream reads `event_head` and `events` in one transaction, so the head it
reports covers every event it could have read. The `events_created_at` index
serves garbage collection, which deletes every row up to the newest one
written more than `event_retention` ago, so what is kept never has a gap.

### Retention

Five things are deleted: settled reservations, signing keys once every token
they signed has expired, `execution_logs` rows of executions that ended more
than the server's `log_retention` ago (7 days by default), `dispatches`
done more than `execution_retention` ago (30 days by default), with their
`executions` and any `execution_logs` rows those still have, and `events`
written more than `event_retention` ago (7 days by default)
([Garbage collection](background-services.md#garbage-collection)).
`execution_logs` dominates while it is kept: up to `max_log_mib` (16 MiB by
default) per attempt. `dispatches` and `executions` are a few hundred bytes a
row; a periodic job due every minute keeps 1,440 dispatches a day. A dispatch
that has ended but is not done still has executions being released, and is
kept until it is done.

`jobs`, `job_versions` and past periods of `quota_usage` grow without bound,
a few hundred bytes a row. Deleting `quota_usage` rows for periods that have
ended is safe by hand.

Never delete `quota_reservations` rows by hand. Each is settled by its
execution's runner, or dropped by the reaper when no execution was recorded
for it.

## Transactions

Every write runs in a `SERIALIZABLE` transaction, except single statements:
disabling and enabling a provider, claiming a periodic launch, and deleting a
signing key. Serializable is what makes the quota reservation exact
on Postgres, and a signing key rotation store one key: under its default
isolation two reservations could both read room, and two rotations could both
find no recent key and both insert.

A serialization failure (SQLSTATE `40001`) is retried whole, up to 10
attempts in all. Before retry *n* the wait is random, up to
min(5 ms * 2^n, 500 ms): up to 10 ms before the first, 500 ms from the seventh.
A context cancelled during the wait ends the call with its error. After 10
attempts the call fails with `gave up after 10 serialization failures: ...`.
Other errors are not retried.

## sqlc

Queries are written in SQL and compiled to Go with [sqlc](https://sqlc.dev):

| | |
|---|---|
| Configuration | `sqlc.yaml` at the repository root |
| Queries | `internal/state/postgres/sqlc/queries/*.sql` |
| Schema input | The goose migrations |
| Output | `internal/state/postgres/sqlc/`, package `db`, pgx/v5 |
| Generator version | v1.30.0 |

`make generate` does not run sqlc. After changing a query or adding a
migration, run `sqlc generate` from the repository root and commit the output.
A new migration also raises `SchemaVersion` in
`internal/state/postgres/store.go`.

## In-memory store (`-dev`)

`vagabond server -dev` replaces every store with an in-memory one and ignores
any `store` block (with a warning). The memory stores follow the same rules as
Postgres: writes checked against the dispatch's lease, lease claims,
reservations that refuse past a limit.

What is lost:

| | With `-dev` |
|---|---|
| Registered jobs | Gone at exit |
| Dispatch and execution records | Gone at exit; `execution status` for an old ID is 404 |
| Quota usage | Starts at zero every start, so every budget resets on restart |
| Disabled providers | Enabled again at every start |
| Deployments | Gone at exit; the next start deploys every service again under new IDs, and what the last one deployed to a cloud platform is left behind |
| Signing keys | Gone at exit |
| Events | Gone at exit; indexes start again at 1, so a stream resuming across a restart is refused |
| Running dispatches | Not resumed by the next server; work still running at a provider is left untracked and unsettled |
| Multiple servers | Each has its own state; nothing is shared |
| `GET /v1/health` | Always `"Store": "ok"` |

Use it for trying configuration, fakes and pools. Against a real provider, a
restart forgets what was spent.

## Store outage

The server fails closed while the database is unreachable. A connection that
cannot be opened, breaks, or times out is reported as `the store is
unreachable`.

| | During the outage |
|---|---|
| New dispatch or run, register, stop | 503 |
| Status, list, logs | 503, as every query's connection failure is classified unreachable |
| Plan of a job file | Answers from the last usage snapshot |
| Plan of a registered job by name | 503: the job is read from the store |
| Dispatch already running | Continues; each record, quota and dispatch write is retried until the store answers, and its runner waits on it |
| `GET /v1/health` | 503, `"Store": "unreachable"` |
| Usage refresh (15s) | Fails with a warning, keeps the last snapshot |
| Disabled provider read (5s) | Fails with a warning, keeps the last set |
| Signing key read (10m) | Fails with a warning. The keys last read keep signing and stay published at `/.well-known/jwks.json`; a rotation or retirement due meanwhile waits for the first read after the store answers |
| Periodic launches | None; each pass fails with a warning and the next comes within a minute. A launch missed meanwhile is made once when the store answers |
| `provider disable`, `provider enable` | 503; nothing changes |

Recovery needs no action. The pool reconnects on the next call and the writes
being retried land. A dispatch whose lease lapsed meanwhile can be claimed by
another server, which continues it; the old owner's writes are then refused
and its runners stop. A reservation whose execution record was never created
is dropped by the reaper once it is an hour old. Details:
[dispatch](dispatch.md#store-outage),
[background services](background-services.md).

## Backups

Any Postgres backup works (`pg_dump`, base backups with WAL archiving); on
CockroachDB use `BACKUP`. Back up the whole database.

```bash
pg_dump --format=custom --file=vagabond-$(date +%F).dump \
  "postgres://vagabond@db.internal:5432/vagabond"
pg_restore --clean --if-exists --dbname="postgres://vagabond@db.internal:5432/vagabond" \
  vagabond-2026-09-28.dump
```

| Tables | Loss means |
|---|---|
| `quota_usage`, `quota_reservations` | Budgets count from zero; the current period can be overspent |
| `jobs`, `job_versions` | Registered jobs must be registered again |
| `periodic_launches` | A periodic job with no row never launches; stop it and register it again |
| `signing_keys` | Each server's next read, within 10 minutes, finds no key and makes one; servers reading together store one. Until then a server signs with the keys it last read. The new key signs at once, so until every server has read it a login can fail where Vault fetches the key set from a server without it. Tokens signed by the old keys, at most 15 minutes old, stop verifying once Vault reads a key set without them |
| `dispatches`, `executions` | History, stored output, and resumption of running dispatches |
| `goose_db_version` | The server re-runs migrations against existing tables and fails |

Restoring an older backup:

- Usage settled after the backup is not counted, so the period under-counts.
- Dispatches not done at backup time have lapsed leases and are claimed and
  resumed; each unfinished execution is asked about by ID.
- Signing keys made after the backup are gone. Each server signs with the
  backup's keys from its next read, or makes a new key if the newest is due,
  as when the table is lost.
- Stop every server before restoring, and start them on a binary whose
  `SchemaVersion` matches the backup or is newer.

## CockroachDB

Supported with the same code and migrations. Differences the code accounts for:

- Migrations 2, 4 and 6 to 21 run outside a transaction (`-- +goose NO
  TRANSACTION`). CockroachDB refuses a primary key change in the same
  transaction as the column it adds (2 and 17); the others follow suit so each
  schema change applies on its own.
- The schema uses no sequences, triggers or foreign keys.
- The migration lock is a table row, not an advisory lock, which CockroachDB
  does not have.
- CockroachDB raises `40001` for any contended transaction, not only under
  serializable conflicts on Postgres; the same retry covers both.
- `BYTEA` is read as `BYTES`.

The integration tests run the store against `postgres:17` and
`cockroachdb/cockroach:latest-v24.3` (`make integration-test`, requires
Docker).
