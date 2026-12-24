---
title: "Database Schema"
linkTitle: "Database Schema"
description: "Interactive map of the Postgres store's tables and how they relate, with columns, keys, indexes and the queries that read and write each table."
weight: 11
---

The tables of the Postgres store. CockroachDB runs the same migrations against the same schema; eighteen of them run outside a transaction so CockroachDB applies each schema change on its own, and `execution_logs.data` reads back as `BYTES` there. Under `-dev` in-memory stores replace the database and none of these tables exist. **Hover over any table** for column details and usage context.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  // Tables and their relationships only, grouped by area; each table's
  // columns, keys and indexes are in its hover panel.
  roles: {
    registry: 'storage', runs: 'entry', ledger: 'filter', operators: 'decision', identity: 'process', schema: 'background',
    services: 'success', events: 'background',
  },

  source: [
    'flowchart TB',
    '    subgraph REGISTRY [Registered jobs]',
    '        jobs[jobs]:::registry',
    '        job_versions[job_versions]:::registry',
    '        periodic_launches[periodic_launches]:::registry',
    '    end',
    '    subgraph RUNS [Runs]',
    '        dispatches[dispatches]:::runs',
    '        executions[executions]:::runs',
    '        execution_logs[execution_logs]:::runs',
    '    end',
    '    subgraph SERVICES [Services]',
    '        deployments[deployments]:::services',
    '    end',
    '    subgraph LEDGER [Quota ledger]',
    '        quota_reservations[quota_reservations]:::ledger',
    '        quota_usage[quota_usage]:::ledger',
    '    end',
    '    subgraph OPERATORS [Operator switches]',
    '        disabled[disabled]:::operators',
    '    end',
    '    subgraph IDENTITY [Workload identity]',
    '        signing_keys[signing_keys]:::identity',
    '    end',
    '    subgraph EVENTS [Event log]',
    '        events[events]:::events',
    '        event_head[event_head]:::events',
    '    end',
    '    subgraph SCHEMA [Migrations]',
    '        goose_db_version[goose_db_version]:::schema',
    '        goose_lock[goose_lock]:::schema',
    '    end',
    '',
    '    jobs -->|namespace, name| job_versions',
    '    jobs -->|namespace, name| periodic_launches',
    '    job_versions -->|namespace, job, job_version| dispatches',
    '    dispatches -->|dispatch_id| executions',
    '    executions -->|previous_id| executions',
    '    executions -->|execution_id| execution_logs',
    '    job_versions -->|namespace, job, version| deployments',
    '    jobs -.->|namespace, job| dispatches',
    '    jobs -.->|namespace, job| executions',
    '    executions -->|execution_id| quota_reservations',
    '    quota_reservations -->|namespace, provider, pool, period| quota_usage',
    '    event_head -->|head, the newest idx| events'
  ].join('\n'),

  info: {
    jobs: {
      title: 'jobs',
      badge: 'registry', badgeText: 'job registry',
      body: '<p>One row per registered job: which version is current, whether the job is stopped, the schedule that version launches by, and whether it is a service. Registering an unchanged running job writes nothing; a changed one, or any register of a stopped job, inserts the next <code>job_versions</code> row and points this row at it. A purge, <code>DELETE /v1/job/{name}?purge=true</code>, deletes this row with its versions and last launch in one transaction. A job run from a file through <code>POST /v1/jobs/run</code> is never registered and has no row.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">namespace</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">name</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td>version</td><td>BIGINT</td><td>Current version, a key into <code>job_versions</code></td></tr>' +
        '<tr><td>stopped</td><td>BOOLEAN</td><td>Set by <code>DELETE /v1/job/{name}</code>; cleared by the next register</td></tr>' +
        '<tr><td>updated_at</td><td>TIMESTAMPTZ</td><td>Last register or stop</td></tr>' +
        '<tr><td>crons</td><td>TEXT[]</td><td>The current version&rsquo;s <code>periodic</code> crons; <code>\'{}\'</code> for a job with no block or a disabled one</td></tr>' +
        '<tr><td>time_zone</td><td>TEXT</td><td>The zone the crons are read in, <code>UTC</code> when the job file names none</td></tr>' +
        '<tr><td>prohibit_overlap</td><td>BOOLEAN</td><td>Skip a launch while a dispatch of the job runs</td></tr>' +
        '<tr><td>service</td><td>BOOLEAN</td><td>The current version is a service job, which the deployer deploys rather than dispatches. DEFAULT FALSE, the value on rows from before migration 18</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (namespace, name), which serves the single-job read, the per-namespace listing ordered by name, and the register upsert. The periodic and service listings read the whole table</div>' +
        '<p>Used by: <code>Store.Register</code> (CurrentJobVersion, then PointJobAt, an upsert on <code>(namespace, name)</code> that sets the version, schedule and <code>service</code> and clears <code>stopped</code>) &bull; <code>Store.Job</code> (GetJob, for job status, a stop, and before a <a href="../task-path/">dispatch</a>, where <code>jobs.Current</code> refuses a stopped job) &bull; <code>Store.Jobs</code> (ListJobs, for <code>GET /v1/jobs</code>) &bull; <code>Store.PeriodicJobs</code> (ListPeriodicJobs, every job with crons that is not stopped, for each pass of <a href="../background-services/">periodic launches</a>) &bull; <code>Store.ServiceJobs</code> (ListServiceJobs, every service job that is not stopped, by namespace and name, for each <a href="../background-services/">deploy pass</a> and routes refresh) &bull; <code>Store.Stop</code> (StopJob; zero rows is not found). Every read joins <code>periodic_launches</code> for the last launch. See <a href="../../docs/database/#jobs-and-job_versions">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: CurrentJobVersion, PointJobAt, GetJob, ListJobs, ListPeriodicJobs, ListServiceJobs, StopJob, PurgeJob</p>'
    },
    periodic_launches: {
      title: 'periodic_launches',
      badge: 'registry', badgeText: 'job registry',
      body: '<p>One row per job that has been periodic: when it last launched, or when it became periodic if it has not launched since. A row stays when its job stops or loses its schedule, and is overwritten when the job becomes periodic again; a purge deletes it (PurgeJobLaunch).</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">namespace</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">name</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td>launched_at</td><td>TIMESTAMPTZ</td><td>Last launch, or when the job became periodic</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (namespace, name), which serves the claim and the join from every <code>jobs</code> read</div>' +
        '<p>Used by: <code>Store.Register</code> (ResetLaunch, an upsert of the registration time, when the new version makes the job periodic and the old one was not or the job was stopped) &bull; <code>Store.ClaimLaunch</code> (ClaimLaunch, one <code>UPDATE</code> that moves <code>launched_at</code> from the value the server read to now while <code>jobs</code> has the version it read and the job is not stopped; zero rows means another server launched it or the job changed). See <a href="../../docs/database/#periodic_launches">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: ResetLaunch, ClaimLaunch</p>'
    },
    job_versions: {
      title: 'job_versions',
      badge: 'registry', badgeText: 'job registry',
      body: '<p>Every version of every registered job, kept after a stop and deleted by a purge (PurgeJobVersions). The source is stored as submitted, with the job plugins&rsquo; patches to it beside it; the fingerprint is the SHA-256 of its <code>hclwrite</code>-formatted form followed by the patches, so a register that only reformats the file creates no version. Register reads the current version and inserts the next in one serializable transaction, so two registers racing cannot take the same number: they conflict and one is retried whole.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">namespace</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">name</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">version</td><td>BIGINT</td><td>PRIMARY KEY (composite); counts from 1 per job</td></tr>' +
        '<tr><td>source</td><td>TEXT</td><td>Job file as submitted</td></tr>' +
        '<tr><td>patches</td><td>TEXT</td><td>JSON array of the job plugins&rsquo; RFC 6902 patches, applied in order after each parse; <code>[]</code> for none</td></tr>' +
        '<tr><td>fingerprint</td><td>TEXT</td><td>Hex SHA-256 of the formatted source and the patches; compared with the new one on register</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>Register time</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (namespace, name, version), which serves the join in CurrentJobVersion, the single-version read, and the listing newest first</div>' +
        '<p>Used by: <code>Store.Register</code> (CurrentJobVersion joins <code>jobs</code> to its current row for the fingerprint; InsertJobVersion) &bull; <code>Store.Version</code> (GetJobVersion: <code>jobs.Current</code> loads the current source to dispatch it through <code>POST /v1/job/{name}/dispatch</code>; the deploy pass loads each service version it deploys, once a pass, and the proxy each version it routes, once while it runs) &bull; <code>Store.Versions</code> (ListJobVersions, without the source or patches, for <code>GET /v1/job/{name}</code>).</p>' +
        '<p class="dg-metric">Key queries: CurrentJobVersion, InsertJobVersion, GetJobVersion, ListJobVersions</p>'
    },
    dispatches: {
      title: 'dispatches',
      badge: 'runs', badgeText: 'run record',
      body: '<p>One row per run of a job, above its executions. A run refused before any task was submitted has no executions, so this row is its only trace. The server running the dispatch holds a lease on the row and renews it until every execution of the run is released; another server claims a row whose lease lapsed and resumes the run.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">dispatch_id</td><td>TEXT</td><td>PRIMARY KEY; UUIDv7 minted when the run starts</td></tr>' +
        '<tr><td>namespace</td><td>TEXT</td><td>Namespace the job runs in</td></tr>' +
        '<tr><td>job</td><td>TEXT</td><td>Job name</td></tr>' +
        '<tr><td>job_version</td><td>BIGINT</td><td>Registered version; 0 for a job run from a file</td></tr>' +
        '<tr><td>state</td><td>TEXT</td><td><code>running</code>, <code>succeeded</code>, <code>failed</code>, <code>unanswered</code></td></tr>' +
        '<tr><td>error</td><td>TEXT</td><td>Why an unanswered run got no answer; <code>\'\'</code> otherwise, and on insert</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>Run start</td></tr>' +
        '<tr><td>ended_at</td><td>TIMESTAMPTZ</td><td>Nullable; null while running</td></tr>' +
        '<tr><td>tasks</td><td>BIGINT</td><td>Tasks the job declares; resume compares it with the executions to decide how the run ended. DEFAULT 0, the value on rows from before migration 6</td></tr>' +
        '<tr><td>owner</td><td>TEXT</td><td>Lease holder, <code>server:&lt;host&gt;:&lt;pid&gt;</code>. DEFAULT <code>\'\'</code></td></tr>' +
        '<tr><td>lease_until</td><td>TIMESTAMPTZ</td><td>Lease expiry, renewed every 20s to 60s ahead. DEFAULT <code>1970-01-01 00:00:00+00</code>, so a row left running before migration 6 is claimed at once</td></tr>' +
        '<tr><td>epoch</td><td>BIGINT</td><td>Claims of the row, 1 at insert; each claim adds one, so every write under an earlier lease is refused. DEFAULT 1</td></tr>' +
        '<tr><td>cancel_requested_at</td><td>TIMESTAMPTZ</td><td>Nullable; when a cancel was first requested by a server not holding the lease, for the owner to act on</td></tr>' +
        '<tr><td>done_at</td><td>TIMESTAMPTZ</td><td>Nullable; when every execution finished through release, which ends the lease. Migration 10 backfilled it for ended dispatches whose executions were all released</td></tr>' +
        '<tr><td>meta</td><td>JSONB</td><td>The metadata the run&rsquo;s tasks saw, an object of strings: the job&rsquo;s <code>meta</code> block overridden by what the run supplied, each secret key&rsquo;s value stored as <code>[redacted]</code>. DEFAULT <code>\'{}\'</code>, the value for none and on rows from before migration 15</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on dispatch_id &bull; dispatches_lease (lease_until) WHERE done_at IS NULL, a partial index holding only the rows a claim can take &bull; dispatches_running (namespace, job) WHERE state = \'running\', which RunningDispatch reads for a schedule with <code>prohibit_overlap</code> &bull; dispatches_job (namespace, job, created_at), which ListDispatches reads newest first</div>' +
        '<p>Every write under the lease matches the caller&rsquo;s owner and epoch: finishing also requires <code>state = \'running\'</code>, renewing and closing <code>done_at IS NULL</code>. Zero rows is <code>ErrStale</code>, so a server whose lease was taken over cannot overwrite how the run ended.</p>' +
        '<p>Used by: the dispatcher (CreateDispatch as a run starts, FinishDispatch as it ends, CloseDispatch once every execution is released; <a href="../task-path/">task path</a>) &bull; <a href="../background-services/">lease renewal</a> (RenewDispatch every 20s, returning <code>cancel_requested_at</code>; stale marks the lease lost and every runner under it stops) &bull; <a href="../background-services/">dispatch claim</a> (ClaimDispatches at startup and every 30s: one <code>UPDATE ... RETURNING</code> takes every row with no <code>done_at</code> whose <code>lease_until</code> is past, except the ones this server runs, under <code>epoch + 1</code>, so two servers never claim the same row) &bull; the API (RequestCancel for <code>DELETE /v1/execution/{id}</code> on a dispatch held elsewhere, keeping the first request&rsquo;s time; GetDispatch for <code>GET /v1/dispatch/{id}</code>; ListDispatches for <code>GET /v1/dispatches</code> and a job&rsquo;s status) &bull; <a href="../background-services/">garbage collection</a> (CollectDispatches every hour and on <code>POST /v1/system/gc</code>: one statement deletes every row whose <code>done_at</code> is over <code>execution_retention</code> ago, with its executions and any output they still have). See <a href="../../docs/database/#dispatches">Database</a> and <a href="../../docs/dispatch/#leases">leases</a>.</p>' +
        '<p class="dg-metric">Key queries: CreateDispatch, FinishDispatch, CloseDispatch, RenewDispatch, RequestCancel, ClaimDispatches, GetDispatch, ListDispatches, RunningDispatch, CollectDispatches</p>'
    },
    executions: {
      title: 'executions',
      badge: 'runs', badgeText: 'run record',
      body: '<p>One row per attempt: one task submitted to one provider. The row is written before <code>Submit</code>, so a crash between dispatching and recording leaves a row to resume from. Every write after it is the execution runner&rsquo;s, carries every column that changes after creation, and applies only while the dispatch&rsquo;s owner and epoch match and it is not done, so a server whose lease was taken over cannot overwrite the new owner&rsquo;s record, and repeating a write changes nothing.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">id</td><td>TEXT</td><td>PRIMARY KEY; UUIDv7, also the submission idempotency key</td></tr>' +
        '<tr><td>namespace</td><td>TEXT</td><td>Namespace of the run</td></tr>' +
        '<tr><td>job</td><td>TEXT</td><td>Job name</td></tr>' +
        '<tr><td>job_version</td><td>BIGINT</td><td>As on the dispatch</td></tr>' +
        '<tr><td>task</td><td>TEXT</td><td>Task name</td></tr>' +
        '<tr><td>provider</td><td>TEXT</td><td>Provider the attempt was submitted to</td></tr>' +
        '<tr><td>node</td><td>TEXT</td><td>The agent node it runs on, for a <code>containerd</code> or <code>firecracker</code> provider; <code>\'\'</code> otherwise</td></tr>' +
        '<tr><td>attempt</td><td>BIGINT</td><td>1 for a task\'s first submission</td></tr>' +
        '<tr><td class="fk">previous_id</td><td>TEXT</td><td>The <code>id</code> of the attempt before this one on the same task; <code>\'\'</code> on the first</td></tr>' +
        '<tr><td>state</td><td>TEXT</td><td><code>pending</code>, <code>submitted</code>, <code>accepted</code>, <code>running</code>, <code>succeeded</code>, <code>failed</code>, <code>cancelled</code>, <code>lost</code></td></tr>' +
        '<tr><td>provider_id</td><td>TEXT</td><td>The provider\'s own identifier; <code>\'\'</code> until Submit returns</td></tr>' +
        '<tr><td>failure</td><td>TEXT</td><td><code>infrastructure</code> or <code>internal</code> when the attempt ended without an answer; <code>\'\'</code> otherwise</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>Read from the UUIDv7 in id</td></tr>' +
        '<tr><td>started_at</td><td>TIMESTAMPTZ</td><td>Nullable; set on reaching running</td></tr>' +
        '<tr><td>ended_at</td><td>TIMESTAMPTZ</td><td>Nullable; set on a terminal state</td></tr>' +
        '<tr><td>updated_at</td><td>TIMESTAMPTZ</td><td>When the state last changed; the 24 hours a <code>lost</code> execution is given count from it</td></tr>' +
        '<tr><td>exit_code</td><td>BIGINT</td><td>Nullable</td></tr>' +
        '<tr><td>duration_ms</td><td>BIGINT</td><td>Nullable; null means no result is recorded</td></tr>' +
        '<tr><td>billed_cpu</td><td>BIGINT</td><td>Nullable; billed millicores, 0 when the provider bills no CPU</td></tr>' +
        '<tr><td>billed_memory</td><td>BIGINT</td><td>Nullable; billed MiB</td></tr>' +
        '<tr><td>billed_ms</td><td>BIGINT</td><td>Nullable; billed duration. All three are null unless the provider reported a billed amount</td></tr>' +
        '<tr><td>logs_truncated</td><td>BOOLEAN</td><td>The provider gave less output than the task printed</td></tr>' +
        '<tr><td class="fk">dispatch_id</td><td>TEXT</td><td>The <code>dispatches</code> row it belongs to. DEFAULT <code>\'\'</code>, the value on rows from before migration 4</td></tr>' +
        '<tr><td>cpu</td><td>BIGINT</td><td>Declared millicores, so a resumed execution is charged without its job. DEFAULT 0</td></tr>' +
        '<tr><td>memory</td><td>BIGINT</td><td>Declared MiB. DEFAULT 0</td></tr>' +
        '<tr><td>released_at</td><td>TIMESTAMPTZ</td><td>Nullable; when what the provider left behind was released. Migration 7 backfilled it to <code>updated_at</code> for rows with a result, and migration 10 for rows with no dispatch</td></tr>' +
        '<tr><td>reason</td><td>TEXT</td><td>Why the platform ended the workload, in its words. DEFAULT <code>\'\'</code>, the value on rows from before migration 8 and when the platform did not say</td></tr>' +
        '<tr><td>logs_start</td><td>BIGINT</td><td>First byte of output still in <code>execution_logs</code>; above 0 once the front was dropped past <code>max_log_mib</code>. DEFAULT 0</td></tr>' +
        '<tr><td>logs_at</td><td>TIMESTAMPTZ</td><td>Nullable; when the output was captured. Null tells a restored runner the output is still to be captured. Migration 9 backfilled it for rows with a result</td></tr>' +
        '<tr><td>timeout_ms</td><td>BIGINT</td><td>Declared timeout, what an execution that never answered is charged for. DEFAULT 0, the value on rows from before migration 10</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on id &bull; executions_job (namespace, job, created_at) for the job\'s newest executions &bull; executions_dispatch (dispatch_id, created_at), which ListDispatchExecutions reads oldest first</div>' +
        '<p>Used by: the dispatcher (CreateExecution after the quota reservation and before Submit, where a failure means nothing is submitted) &bull; execution runners (SaveExecution at every step, retried until the store takes it: each state change, the result with <code>logs_at</code> once the output is stored, then <code>released_at</code>; <a href="../task-path/">task path</a>, <a href="../execution-states/">execution states</a>) &bull; resume (ListDispatchExecutions on a claimed dispatch, restoring a runner for every row not yet terminal, collected and released) &bull; the API (GetExecution for <code>GET /v1/execution/{id}</code>, where its stored logs begin, and a cancel; ListExecutions, the newest 20 narrowed by job, for <code>GET /v1/job/{name}</code> and narrowed by job, state and provider for <code>GET /v1/executions</code>; ListDispatchExecutions for <code>GET /v1/dispatch/{id}</code>) &bull; the <a href="../background-services/">reservation reaper</a> (GetExecution, to find reservations with no record) &bull; <a href="../live-output/">live output</a> (GetExecution every second, to see the execution end) &bull; <a href="../background-services/">garbage collection</a> (CollectDispatches deletes a dispatch&rsquo;s rows with it, through <code>executions_dispatch</code>, <code>execution_retention</code> after the dispatch is done). See <a href="../../docs/database/#executions">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: CreateExecution and SaveExecution (each applied only under the dispatch\'s lease; zero rows is ErrStale), ExecutionState (read before each save, so a change of state writes an event), HoldsExecution, GetExecution, ListDispatchExecutions, ListExecutions</p>'
    },
    execution_logs: {
      title: 'execution_logs',
      badge: 'runs', badgeText: 'run output',
      body: '<p>An execution\'s output in 256 KiB chunks, kept off its <code>executions</code> row so the reads of a record every second never carry it. Chunk <code>seq</code> holds bytes <code>seq &times; 256 KiB</code> onward of the output, so a byte offset names its chunk and a read from any offset needs no index beyond the key. Migration 9 moved each older row\'s output, at most 64 KiB, into chunk 0.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk fk">execution_id</td><td>TEXT</td><td>PRIMARY KEY (composite); the <code>executions.id</code> the output belongs to</td></tr>' +
        '<tr><td class="pk">seq</td><td>BIGINT</td><td>PRIMARY KEY (composite); chunk number from the start of the output</td></tr>' +
        '<tr><td>data</td><td>BYTEA</td><td>Up to 256 KiB. BYTEA because output need not be valid UTF-8</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (execution_id, seq), which serves the chunk-at-a-time read and both deletes</div>' +
        '<p>Used by: the execution runner\'s output capture while an execution runs (HoldsExecution checks the dispatch\'s lease, then DropExecutionLogs and InsertExecutionLog, in one transaction per write, at most one a second while output arrives: the chunks from <code>seq</code> on go, so the last chunk grows in place, and those before <code>keep_from</code> go past <code>max_log_mib</code>; NextExecutionLog to read back what another server stored before a takeover) &bull; the API (NextExecutionLog, one chunk per query, for <code>GET /v1/execution/{id}/logs</code> and its follow; <a href="../live-output/">live output</a>) &bull; <a href="../background-services/">garbage collection</a> (PruneExecutionLogs every hour and on <code>POST /v1/system/gc</code>, for executions that ended over <code>log_retention</code> ago; CollectDispatches, for the executions of a dispatch it deletes). See <a href="../../docs/database/#execution_logs">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: HoldsExecution, DropExecutionLogs, InsertExecutionLog, NextExecutionLog, PruneExecutionLogs</p>'
    },
    deployments: {
      title: 'deployments',
      badge: 'services', badgeText: 'services',
      body: '<p>One row per version of a service job on one provider: where it stands, and where the platform serves it. The deployer inserts a row before asking the platform to deploy, and deletes it once the platform no longer holds the deployment, so the table holds only what is deploying, ready, failed or being removed. A service&rsquo;s instances on an agent pool have no rows; their nodes report them. Every write is one statement in a serializable transaction, which also writes the <code>events</code> row for a new row, a change of state, or a delete.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">id</td><td>TEXT</td><td>PRIMARY KEY; UUIDv7, the deployment&rsquo;s name on the platform</td></tr>' +
        '<tr><td>namespace</td><td>TEXT</td><td>UNIQUE (composite); namespace of the service job</td></tr>' +
        '<tr><td>job</td><td>TEXT</td><td>UNIQUE (composite); job name</td></tr>' +
        '<tr><td class="fk">version</td><td>BIGINT</td><td>UNIQUE (composite); the <code>job_versions</code> version deployed</td></tr>' +
        '<tr><td>provider</td><td>TEXT</td><td>UNIQUE (composite); provider label from the configuration</td></tr>' +
        '<tr><td>state</td><td>TEXT</td><td><code>deploying</code>, <code>ready</code>, <code>failed</code>, <code>removing</code></td></tr>' +
        '<tr><td>endpoint</td><td>TEXT</td><td>Where the platform serves it; <code>\'\'</code> on insert, and for an agent pool, whose instances are reached through their nodes</td></tr>' +
        '<tr><td>detail</td><td>TEXT</td><td>Why a <code>failed</code> deployment failed; <code>\'\'</code> on insert and otherwise</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>Insert time</td></tr>' +
        '<tr><td>updated_at</td><td>TIMESTAMPTZ</td><td>Last state change; the 10 minutes a <code>deploying</code> row has to become ready, and the 5 minutes a <code>failed</code> one waits to be deployed again, count from it</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on id, which serves the change and the delete &bull; the unique key (namespace, job, version, provider), which CreateDeployment names in <code>ON CONFLICT</code>, so a version has one deployment per provider. The listing reads the whole table</div>' +
        '<p><b>Create</b> (CreateDeployment) inserts the row <code>deploying</code>; when the version already has a row on the provider, <code>ON CONFLICT ... DO UPDATE</code> changes nothing and <code>RETURNING</code> gives that row, so a second server deploying at once takes the first one&rsquo;s ID. <b>Change</b> (ChangeDeployment) is one <code>UPDATE</code> by id that applies only while <code>state</code> is the one the server read; zero rows is <code>ErrStale</code>, and the next pass reads the row again. <b>Delete</b> (DeleteDeployment) of a row already gone is no error.</p>' +
        '<p>Used by: the <a href="../background-services/">deploy pass</a> on every server, every 5s and after a register or stop (ListDeployments, then CreateDeployment, ChangeDeployment and DeleteDeployment) &bull; the proxy&rsquo;s routes refresh, every 2s with a <code>proxy</code> block, routing each service to its newest <code>ready</code> row per provider (ListDeployments; <a href="../services/">services</a>) &bull; the answer to an agent&rsquo;s report that holds a service instance, which has an instance cancelled once its row is gone or <code>removing</code> (ListDeployments) &bull; the API (ListDeployments for <code>GET /v1/job/{name}</code> on a service). Under <code>-dev</code> the rows are in memory and gone at exit, with the registered jobs. See <a href="../../docs/database/#deployments">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: CreateDeployment, ChangeDeployment, ListDeployments, DeleteDeployment</p>'
    },
    quota_reservations: {
      title: 'quota_reservations',
      badge: 'ledger', badgeText: 'quota ledger',
      body: '<p>What running executions are expected to cost: one row per pool the execution charges, in both layers, the provider\'s total and the namespace\'s share. Zero amounts are included so settling knows the period each pool was charged in. Inserted before each submission attempt, ahead of the execution row; deleted when the execution&rsquo;s runner settles, or by the reaper when no execution was recorded. The proxy reserves blocks for a service&rsquo;s requests here too, each under an ID no execution has: settled when replaced or once the deployment goes cold, and reaped when a server that died left one. A provider with no pools reserves nothing.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk fk">execution_id</td><td>TEXT</td><td>PRIMARY KEY (composite); the <code>executions.id</code> of the attempt, or a proxy block&rsquo;s own UUIDv7</td></tr>' +
        '<tr><td class="pk">namespace</td><td>TEXT</td><td>PRIMARY KEY (composite); <code>\'\'</code> for the provider\'s total, otherwise that namespace\'s share. DEFAULT <code>\'\'</code></td></tr>' +
        '<tr><td class="pk">pool</td><td>TEXT</td><td>PRIMARY KEY (composite); pool label from the configuration</td></tr>' +
        '<tr><td>provider</td><td>TEXT</td><td>Provider label from the configuration</td></tr>' +
        '<tr><td>period</td><td>TEXT</td><td>Calendar key current at reserve, UTC: <code>2026-09</code> monthly, <code>2026-09-22</code> daily</td></tr>' +
        '<tr><td>amount</td><td>BIGINT</td><td>Declared charge in the pool\'s base unit</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>Reserve time; the reaper takes rows older than 1 hour</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (execution_id, namespace, pool), which serves the settle delete and the reserved check &bull; quota_reservations_pool (namespace, provider, pool, period) for the per-pool sum in ReserveQuota &bull; quota_reservations_created (created_at), so the reaper\'s ClaimStaleReservations locks the rows past its cutoff rather than the whole table</div>' +
        '<p><b>Reserve</b> (ReserveQuota) is one <code>INSERT ... SELECT</code> that inserts every row only if, for every pool with a non-zero amount, settled + reserved + amount &le; limit. Zero rows is a refusal, and ReadQuotaUsage then runs in the same serializable transaction so the refusal names a pool that was full. <b>Settle</b> (SettleQuota) deletes the rows and adds the actual amounts to <code>quota_usage</code> in the periods they were reserved in, in one statement; settling twice, or after the reaper, finds no rows and charges nothing.</p>' +
        '<p>Used by: the ledger\'s Reserve and Settle (<a href="../quotas/">quotas</a>, <a href="../admission/">admission</a>) &bull; execution runners (ExecutionReserved before settling, so a restored runner settles once) &bull; the <a href="../background-services/">reservation reaper</a> (ClaimStaleReservations at startup and every 5m: rows older than 1 hour, <code>FOR UPDATE SKIP LOCKED</code>, held while each execution record is looked up, so two servers never resolve the same execution; one with no record is dropped through SettleQuota with no amounts). See <a href="../../docs/database/#quota_usage-and-quota_reservations">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: ReserveQuota, SettleQuota, ClaimStaleReservations, ExecutionReserved, ReadQuotaUsage</p>'
    },
    quota_usage: {
      title: 'quota_usage',
      badge: 'ledger', badgeText: 'quota ledger',
      body: '<p>What settled executions cost: one counter per pool per period, in both layers. A new period is a key nothing has written yet, so rollover needs no job; past periods stay and are no longer read. Settlement is not checked against the limit, so <code>used</code> can pass it, and later tasks are refused.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">namespace</td><td>TEXT</td><td>PRIMARY KEY (composite); <code>\'\'</code> for the provider\'s total. DEFAULT <code>\'\'</code></td></tr>' +
        '<tr><td class="pk">provider</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">pool</td><td>TEXT</td><td>PRIMARY KEY (composite)</td></tr>' +
        '<tr><td class="pk">period</td><td>TEXT</td><td>PRIMARY KEY (composite); <code>YYYY-MM</code> or <code>YYYY-MM-DD</code>, UTC</td></tr>' +
        '<tr><td>used</td><td>BIGINT</td><td>Settled total in base units: executions; requests; MiB&middot;ms for <code>gb_seconds</code>; millicore&middot;ms for <code>cpu_seconds</code>; ms for <code>seconds</code></td></tr>' +
        '<tr><td>updated_at</td><td>TIMESTAMPTZ</td><td>Last settle into the counter, the database\'s <code>NOW()</code></td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (namespace, provider, pool, period), which serves the lookup in ReserveQuota and the upsert in SettleQuota</div>' +
        '<p>Used by: SettleQuota (<code>INSERT ... ON CONFLICT DO UPDATE</code> adding the amount; zero amounts write nothing) &bull; ReserveQuota (settled usage in the headroom test) &bull; ReadQuotaUsage, which sums this table and <code>quota_reservations</code> per pool in one statement, so a settle moving an amount between them is seen whole. That read fills the usage snapshot at startup, every 15s and before each task, and <a href="../admission/">admission</a> and ranking read the snapshot. See <a href="../quotas/">quotas</a> and <a href="../../docs/quotas/#ledger">Ledger</a>.</p>' +
        '<p class="dg-metric">Key queries: SettleQuota, ReserveQuota, ReadQuotaUsage</p>'
    },
    disabled: {
      title: 'disabled',
      badge: 'operators', badgeText: 'operator switches',
      body: '<p>One row per provider an operator turned off with <code>vagabond provider disable</code>, and per agent node turned off with <code>vagabond node disable</code> or <code>node drain</code>. Enabling it deletes the row. A provider turned off with <code>enabled = false</code> in the configuration has none.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">kind</td><td>TEXT</td><td>PRIMARY KEY with name; <code>provider</code> or <code>node</code></td></tr>' +
        '<tr><td class="pk">name</td><td>TEXT</td><td>PRIMARY KEY with kind; provider label from the configuration, or the node name its agent registered with</td></tr>' +
        '<tr><td>disabled_at</td><td>TIMESTAMPTZ</td><td>When the server took the first disable or drain request</td></tr>' +
        '<tr><td>disabled_by</td><td>TEXT</td><td>Name of the token the request carried or, on a server without tokens, the common name on its client certificate; <code>\'\'</code> when it presented neither</td></tr>' +
        '<tr><td>drain_deadline</td><td>TIMESTAMPTZ</td><td>When a drained node&rsquo;s running workloads are cancelled; NULL otherwise</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK (kind, name), which serves the enable delete and the conflict check on disable</div>' +
        '<p>Used by: Disable (<code>INSERT ... ON CONFLICT DO UPDATE</code> of the deadline alone, so a second disable keeps the first time and name, a drain replaces the deadline and a plain disable keeps it) &bull; Enable (delete by kind and name) &bull; ListDisabled, which every server runs at startup, every 5s and after each change it takes, and hands to <a href="../admission/">admission</a> and the answers to agent reports. See <a href="../../docs/database/#disabled">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: Disable, Enable, ListDisabled</p>'
    },
    signing_keys: {
      title: 'signing_keys',
      badge: 'identity', badgeText: 'workload identity',
      body: '<p>The RSA keys every server signs task identity tokens with, for a server with a <code>vault</code> block. A handful of rows: the key in use, and for a day after a rotation the one it replaced. A server without a <code>vault</code> block never reads it.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">id</td><td>TEXT</td><td>PRIMARY KEY; the public key&rsquo;s RFC 7638 thumbprint, the <code>kid</code> each token and the key set carry</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>When a server made the key</td></tr>' +
        '<tr><td>private_key</td><td>BYTEA</td><td>RSA-2048 private key, PKCS#8 DER, unencrypted</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on id, which serves the delete; the listing reads the table whole, newest first</div>' +
        '<p>Used by: ListSigningKeys, which every server runs at startup and every 10 minutes, keeping the keys to sign with and to publish at <code>/.well-known/jwks.json</code> &bull; SigningKeySince and InsertSigningKey, in one serializable transaction, when the newest key is older than 30 days, so servers rotating together insert one &bull; DeleteSigningKey, for every key older than the newest key more than a day old; deleting one already gone is not an error. See <a href="../../docs/database/#signing_keys">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: ListSigningKeys, SigningKeySince, InsertSigningKey, DeleteSigningKey</p>'
    },
    events: {
      title: 'events',
      badge: 'events', badgeText: 'event log',
      body: '<p>One row per change an <a href="../../docs/api/#stream-events">event stream</a> sends: a job registered as a new version, stopped or purged; a dispatch started or ended; an execution created or changing state; a deployment created, changing state or deleted. The transaction that makes the change writes the row as its last statement, numbered from <code>event_head</code>, so indexes follow commit order without gaps. <code>key</code> holds a job&rsquo;s name or a dispatch, execution or deployment ID by <code>topic</code>, so no join is drawn.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">idx</td><td>BIGINT</td><td>PRIMARY KEY; from 1, across every namespace</td></tr>' +
        '<tr><td>created_at</td><td>TIMESTAMPTZ</td><td>The database&rsquo;s <code>now()</code> in the writing transaction</td></tr>' +
        '<tr><td>topic</td><td>TEXT</td><td><code>job</code>, <code>dispatch</code>, <code>execution</code>, <code>deployment</code></td></tr>' +
        '<tr><td>namespace</td><td>TEXT</td><td>Namespace of the job</td></tr>' +
        '<tr><td>job</td><td>TEXT</td><td>Job name</td></tr>' +
        '<tr><td>job_version</td><td>BIGINT</td><td>Version the change belongs to; 0 for a run of a job file</td></tr>' +
        '<tr><td>key</td><td>TEXT</td><td>The job&rsquo;s name, or the dispatch, execution or deployment ID</td></tr>' +
        '<tr><td>provider</td><td>TEXT</td><td>Where an execution ran or a deployment is; <code>\'\'</code> for jobs and dispatches</td></tr>' +
        '<tr><td>state</td><td>TEXT</td><td>The state reached: a record&rsquo;s state, or <code>registered</code>, <code>stopped</code>, <code>purged</code>, <code>removed</code></td></tr>' +
        '<tr><td>detail</td><td>TEXT</td><td>Why a dispatch, execution or deployment failed; <code>\'\'</code> otherwise</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on idx, which serves the stream&rsquo;s read from an index on &bull; events_created_at (created_at), for the newest row past <code>event_retention</code></div>' +
        '<p>Used by: every store write that changes a job, dispatch, execution or deployment (InsertEvent, after AdvanceEventHead) &bull; the API (EventBounds and ListEvents in one transaction for each open <code>GET /v1/event/stream</code>, each time an event it picks is saved on any joined server and every 10 seconds otherwise, up to 1000 rows a read) &bull; <a href="../background-services/">garbage collection</a> (PruneEvents every hour and on <code>POST /v1/system/gc</code>: every row up to the newest written over <code>event_retention</code> ago, so what is kept has no gap). See <a href="../../docs/database/#events-and-event_head">Database</a>.</p>' +
        '<p class="dg-metric">Key queries: InsertEvent, ListEvents, EventBounds, PruneEvents</p>'
    },
    event_head: {
      title: 'event_head',
      badge: 'events', badgeText: 'event log',
      body: '<p>One row: the index of the newest event written. Every transaction that writes events adds their number to it, creating the row on the first, and numbers them up to the new head. All such transactions update this one row, so each waits for the one before to commit, which is what keeps indexes in commit order without gaps; a sequence hands out numbers before commit and loses them on rollback.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">one</td><td>BOOLEAN</td><td>PRIMARY KEY; DEFAULT TRUE, CHECK (one), so the table holds one row</td></tr>' +
        '<tr><td>head</td><td>BIGINT</td><td>The newest index written; never goes back, as garbage collection deletes events and leaves it</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on one</div>' +
        '<p>Used by: AdvanceEventHead (<code>INSERT ... ON CONFLICT DO UPDATE ... RETURNING head</code>) in every transaction that writes events &bull; EventBounds, which reads the head with the oldest <code>events.idx</code> kept, 0 before any event, so a stream knows how far it read and whether the events after its index are still kept.</p>' +
        '<p class="dg-metric">Key queries: AdvanceEventHead, EventBounds</p>'
    },
    goose_db_version: {
      title: 'goose_db_version',
      badge: 'schema', badgeText: 'migrations',
      body: '<p>goose\'s record of applied migrations. goose creates it on the first migrate; no migration defines it, and its layout is the goose v3.30 Postgres dialect\'s.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">id</td><td>INTEGER</td><td>PRIMARY KEY, GENERATED BY DEFAULT AS IDENTITY</td></tr>' +
        '<tr><td>version_id</td><td>BIGINT</td><td>Migration number, 1 to 21 in this release</td></tr>' +
        '<tr><td>is_applied</td><td>BOOLEAN</td><td>Whether the migration is applied</td></tr>' +
        '<tr><td>tstamp</td><td>TIMESTAMP</td><td>DEFAULT now(); no time zone</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on id</div>' +
        '<p>Used by: <code>Store.Migrate</code> (goose applies the embedded migrations not yet recorded, at every server start, over a <code>database/sql</code> connection opened for it) &bull; <code>Store.VerifySchema</code> (reads <code>MAX(version_id)</code> where <code>is_applied</code> and requires it to equal <code>SchemaVersion</code>, 21; lower means a migration failed partway, higher means the binary is older than the database, and either stops the server from starting). See <a href="../../docs/database/#migrations">Migrations</a>.</p>'
    },
    goose_lock: {
      title: 'goose_lock',
      badge: 'schema', badgeText: 'migration lock',
      body: '<p>The lock a server holds while it migrates, so servers starting together take turns. goose&rsquo;s table locker creates it on the first migrate; no migration defines it. It works on CockroachDB, which has no advisory locks.</p>' +
        '<table class="dg-cols"><tr><th>Column</th><th>Type</th><th>Notes</th></tr>' +
        '<tr><td class="pk">lock_id</td><td>BIGINT</td><td>PRIMARY KEY; one row, 4097083626</td></tr>' +
        '<tr><td>locked</td><td>BOOLEAN</td><td>DEFAULT false</td></tr>' +
        '<tr><td>locked_at</td><td>TIMESTAMPTZ</td><td>Nullable</td></tr>' +
        '<tr><td>locked_by</td><td>TEXT</td><td>Nullable; the holder</td></tr>' +
        '<tr><td>lease_expires_at</td><td>TIMESTAMPTZ</td><td>Nullable; 30s after the last renewal</td></tr>' +
        '<tr><td>updated_at</td><td>TIMESTAMPTZ</td><td>Nullable</td></tr></table>' +
        '<div class="dg-idx"><b>Indexes:</b> PK on lock_id</div>' +
        '<p>Used by: <code>Store.Migrate</code>, through <code>lock.NewPostgresTableLocker</code>. Taking the lock is one upsert that succeeds only while the row is unlocked or its lease has run out. The holder renews it every 5s and clears it when done; a server waiting for it retries every 5s for up to 5 minutes. See <a href="../../docs/database/#migrations">Migrations</a>.</p>'
    }
  }
};
</script>

## Legend

| Node | Area |
|------|------|
| <span class="dg-swatch dg-storage"></span> | Registered jobs |
| <span class="dg-swatch dg-entry"></span> | Runs |
| <span class="dg-swatch dg-success"></span> | Services |
| <span class="dg-swatch dg-filter"></span> | Quota ledger |
| <span class="dg-swatch dg-decision"></span> | Operator switches |
| <span class="dg-swatch dg-process"></span> | Workload identity |
| <span class="dg-swatch dg-background"></span> | Event log, migrations |

An arrow joins two tables on the columns in its label, from the table that holds the key to the one that carries it. The schema has no foreign keys, so nothing enforces these joins. The dotted arrows are the job status read, which goes from a job straight to its most recent dispatches and executions. The arrow from `quota_reservations` to `quota_usage` is settlement, which moves a reservation's amounts into the counter with the same key. The arrow from `event_head` to `events` is numbering: each event's `idx` is taken from the head as it advances. In a table's hover panel, every column is `NOT NULL` unless its notes say nullable, and a column holding another table's key has no constraint behind it.

### Table Summary

| Table | Purpose | Primary Key |
|-------|---------|-------------|
| **jobs** | Each registered job's current version, whether it is stopped, its schedule, and whether it is a service | `(namespace, name)` |
| **job_versions** | Every registered version's source and fingerprint | `(namespace, name, version)` |
| **periodic_launches** | When each periodic job last launched, or became periodic | `(namespace, name)` |
| **dispatches** | One row per run of a job, with its lease | `dispatch_id` |
| **executions** | One row per attempt of one task on one provider, with its result and where its output stands | `id` |
| **execution_logs** | Each execution's output in 256 KiB chunks, up to `max_log_mib`, for `log_retention` | `(execution_id, seq)` |
| **deployments** | One version of a service job on one provider, with its state and where the platform serves it; unique on `(namespace, job, version, provider)` | `id` |
| **quota_reservations** | Declared charges held by executions not yet settled, and the proxy's blocks | `(execution_id, namespace, pool)` |
| **quota_usage** | Settled usage per pool per period | `(namespace, provider, pool, period)` |
| **disabled** | Providers and agent nodes an operator turned off with `provider disable`, `node disable` or `node drain`, with when, by whom, and a drain's deadline | `(kind, name)` |
| **signing_keys** | The private keys every server signs task identity tokens with | `id` |
| **events** | One row per change an event stream sends, for `event_retention` | `idx` |
| **event_head** | One row: the index of the newest event written | `one` |
| **goose_db_version** | Applied migrations, written by goose | `id` |
| **goose_lock** | The migration lock, written by goose | `lock_id` |

### Schema Migrations

| Migration | Description |
|-----------|-------------|
| `00001_quota` | `quota_usage` and `quota_reservations`, and index `quota_reservations_pool` |
| `00002_quota_namespaces` | `namespace` on both quota tables, moved into their primary keys and into `quota_reservations_pool`. Outside a transaction |
| `00003_executions` | `executions` |
| `00004_jobs` | `jobs`, `job_versions`, `executions.dispatch_id`, and index `executions_job`. Outside a transaction |
| `00005_dispatches` | `dispatches` |
| `00006_dispatch_leases` | `dispatches.tasks`, `owner` and `lease_until`, index `dispatches_lease`, and `executions.cpu` and `memory`. Outside a transaction |
| `00007_execution_release` | `executions.released_at`, backfilled for rows with a result, and partial index `executions_unreleased`. Outside a transaction |
| `00008_execution_reason` | `executions.reason`, `''` for existing rows. Outside a transaction |
| `00009_execution_logs` | `execution_logs`, holding each existing row's output as chunk 0; `executions.logs_start` and `logs_at`, backfilled for rows with a result; `executions.logs` dropped. Outside a transaction |
| `00010_dispatch_ownership` | `dispatches.epoch`, `cancel_requested_at` and `done_at`, `done_at` backfilled for ended dispatches whose executions are all released; `executions.timeout_ms`; `quota_reservations.cpu` and `memory` dropped; executions with no dispatch marked released; `dispatches_lease` rebuilt as `(lease_until) WHERE done_at IS NULL`; `executions_unreleased` dropped. Outside a transaction |
| `00011_execution_node` | `executions.node`, `''` for existing rows. Outside a transaction |
| `00012_disabled_providers` | `disabled_providers`, empty. Outside a transaction |
| `00013_periodic_jobs` | `jobs.crons` (`'{}'` for existing rows), `time_zone` and `prohibit_overlap`; `periodic_launches`, empty; partial index `dispatches_running`. Outside a transaction |
| `00014_signing_keys` | `signing_keys`, empty. Outside a transaction |
| `00015_dispatch_meta` | `dispatches.meta` (`'{}'` for existing rows); index `dispatches_job`. Outside a transaction |
| `00016_dispatch_and_reaper_indexes` | Indexes `executions_dispatch` and `quota_reservations_created`. Outside a transaction |
| `00017_disabled` | `disabled_providers` renamed `disabled`, with `kind` (`'provider'` for existing rows) and `drain_deadline`; primary key `(kind, name)`. Outside a transaction |
| `00018_deployments` | `jobs.service` (`FALSE` for existing rows); `deployments`, empty, unique on `(namespace, job, version, provider)`. Outside a transaction |
| `00019_events` | `events` and its index `events_created_at`; `event_head`, empty until the first event is written. Outside a transaction |
