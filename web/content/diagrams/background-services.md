---
title: "Background Services"
linkTitle: "Background Services"
description: "Interactive diagram of every loop and long-running goroutine the server and agent run, with its interval, what it touches and how it fails."
weight: 10
---

Every loop the server and the agent run, with its interval and what it touches. The server runs eight upkeep loops, nine with a `vault` block, and with a `proxy` block the proxy listener and its routes refresh, plus one goroutine per dispatch, lease, execution, output capture, agent session, followed log and service instance start; the agent holds one connection to the server, reports its workloads on a timer, stops service instances left idle, cuts its containers' logs back to the cap, and removes images unused past its retention. Both read their TLS certificates again on SIGHUP. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  source: [
    'flowchart LR',
    '    SRV([vagabond<br>server]):::entry',
    '    CAPS[Capability<br>refresh 1m]:::background',
    '    USAGE[Usage<br>refresh 15s]:::background',
    '    DISABLED[Disabled provider<br>and node read 5s]:::background',
    '    REAP[Reservation<br>reaper 5m]:::background',
    '    CLAIM[Dispatch<br>claim 30s]:::background',
    '    GC[Garbage<br>collection 1h]:::background',
    '    LAUNCH[Periodic<br>launches]:::background',
    '    DEPLOY[Deploy<br>pass 5s]:::background',
    '    API([HTTP<br>requests]):::entry',
    '    CALLER([Service<br>requests]):::entry',
    '    PROXYL[Proxy<br>listener]:::process',
    '    ROUTES[Routes<br>refresh 2s]:::background',
    '    HEALTH[Store<br>health]:::filter',
    '    FOLLOW[Output<br>follow]:::process',
    '    EVSTREAM[Event<br>stream]:::process',
    '    BROKER[Event<br>broker]:::process',
    '    CAPTURE[Output<br>capture]:::process',
    '    DISPATCH[Dispatch<br>run]:::process',
    '    LEASE[Lease<br>renewal 20s]:::process',
    '    RUNNER[Execution<br>runner]:::process',
    '    POOLRES[Node<br>reservations]:::filter',
    '    REGSNAP[(Capability<br>snapshots)]:::storage',
    '    LEDSNAP[(Usage<br>snapshot)]:::storage',
    '    PROVIDERS[Providers]:::data',
    '    STORE[(Store)]:::storage',
    '    LISTENER[Agent<br>listener]:::process',
    '    PEERL[Peer<br>listener]:::process',
    '    JOIN[Joining peers:<br>lookup 10s, one stream each]:::background',
    '    PEERSRV([Joined<br>servers]):::entry',
    '    NODES[(Connected<br>nodes)]:::storage',
    '    AGENT([vagabond<br>agent]):::entry',
    '    CONN[Server<br>connection]:::process',
    '    REPORT[Workload<br>report 10s]:::background',
    '    TIMEOUT[Timeout<br>watcher]:::process',
    '    IDLE[Idle<br>stop 10s]:::background',
    '    TRIM[Log<br>trim 10s]:::background',
    '    IMAGES[Image<br>cleanup 1h]:::background',
    '    CONTAINERD[(containerd)]:::data',
    '    FIRECRACKER[(vagabond-firecracker:<br>supervision, timeouts)]:::data',
    '',
    '    SRV --> CAPS',
    '    SRV --> USAGE',
    '    SRV --> DISABLED',
    '    SRV --> REAP',
    '    SRV --> CLAIM',
    '    SRV --> GC',
    '    SRV --> LAUNCH',
    '    SRV --> DEPLOY',
    '    SRV --> LISTENER',
    '    SRV -->|peer_bind| PEERL',
    '    SRV -->|join| JOIN',
    '    SRV -->|proxy block| PROXYL',
    '',
    '    API --> DISPATCH',
    '    API --> HEALTH',
    '    API --> FOLLOW',
    '    API --> EVSTREAM',
    '    API -->|cancel, disable, enable| STORE',
    '    CLAIM -->|resume| DISPATCH',
    '    LAUNCH -->|start| DISPATCH',
    '    STORE -->|"each change this server<br>committed"| BROKER',
    '    BROKER -->|job events: wake| LAUNCH',
    '    BROKER -->|job events: wake| DEPLOY',
    '    BROKER -->|stop events: renew now| LEASE',
    '    BROKER -->|wake| EVSTREAM',
    '    API -->|system gc| GC',
    '    CALLER --> PROXYL',
    '    PROXYL --> ROUTES',
    '    DISPATCH --> LEASE',
    '    DISPATCH -->|per attempt| RUNNER',
    '    LEASE -->|cancel, lease lost| RUNNER',
    '    DISPATCH -->|reserve| POOLRES',
    '    RUNNER -->|give back| POOLRES',
    '',
    '    CAPS --> PROVIDERS',
    '    CAPS --> REGSNAP',
    '    USAGE --> STORE',
    '    USAGE --> LEDSNAP',
    '    DISABLED --> STORE',
    '    DISABLED --> REGSNAP',
    '    REAP --> STORE',
    '    CLAIM --> STORE',
    '    GC --> STORE',
    '    LAUNCH -->|claim| STORE',
    '    DISPATCH --> STORE',
    '    RUNNER --> STORE',
    '    RUNNER --> PROVIDERS',
    '    RUNNER --> CAPTURE',
    '    CAPTURE --> PROVIDERS',
    '    CAPTURE --> STORE',
    '    LEASE --> STORE',
    '    HEALTH --> STORE',
    '    FOLLOW --> STORE',
    '    EVSTREAM --> STORE',
    '    LISTENER --> NODES',
    '    PEERSRV -->|Watch, Reserve, relays| PEERL',
    '    PEERL -->|its own nodes| NODES',
    '    BROKER -->|events saved here| PEERL',
    '    JOIN -->|dials, watches| PEERSRV',
    '    JOIN -->|their nodes| NODES',
    '    JOIN -->|their events| BROKER',
    '    POOLRES --> NODES',
    '    DEPLOY -->|deployments| STORE',
    '    DEPLOY -->|Deploy, Undeploy| PROVIDERS',
    '    DEPLOY -->|plan| REGSNAP',
    '    ROUTES -->|services, deployments,<br>settle, roll blocks| STORE',
    '    ROUTES -->|rank| REGSNAP',
    '    PROXYL -->|reserve blocks| STORE',
    '    PROXYL -->|start instances| POOLRES',
    '    PROXYL -->|instances, tunnels| NODES',
    '',
    '    AGENT --> CONN',
    '    AGENT --> TIMEOUT',
    '    AGENT --> TRIM',
    '    AGENT --> IMAGES',
    '    CONN -->|dials| LISTENER',
    '    CONN --> REPORT',
    '    CONN --> IDLE',
    '    REPORT -->|Node.Register| LISTENER',
    '    REPORT --> CONTAINERD',
    '    REPORT -->|Held| FIRECRACKER',
    '    TIMEOUT --> CONTAINERD',
    '    IDLE -->|Cancel| CONTAINERD',
    '    IDLE -->|Cancel| FIRECRACKER',
    '    IMAGES -->|unused images| CONTAINERD',
  ].join('\n'),

  info: {
    SRV: {
      title: 'vagabond server',
      badge: 'entry', badgeText: 'process',
      body: '<p><code>internal/cli/server.go</code> sets the Go memory limit to 90% of the host&rsquo;s and its cgroups&rsquo; memory unless <code>GOMEMLIMIT</code> is set, builds the registry and refreshes every provider, opens, migrates and verifies the store (or builds memory stores under <code>-dev</code>), and reads quota usage. A server that cannot read usage does not start.</p><p>It then opens the API listener, the agent listener, with <code>peer_bind</code> the peer listener, and with a <code>proxy</code> block the proxy listener, and serves them with the joining of <code>join</code>&rsquo;s servers; any of them stopping on its own stops the others. The API, agent and peer listeners close a connection from a client IP that holds 100 already, as they accept it. <code>Server.Serve</code> reads the disabled providers, with a <code>vault</code> block reads the signing keys, claims lapsed dispatches and reaps stale reservations once, in that order, starts the upkeep loops in <code>internal/server/upkeep.go</code>, eight and with a <code>vault</code> block a ninth that reads and rotates the signing keys every 10 minutes, and serves HTTP. Periodic launches and the deploy pass get their first pass at once, beside serving.</p><p>Each tick runs synchronously; a tick longer than its interval is followed at once by the next, and ticks do not pile up. A failure is logged and waits for the next tick, and one loop failing never stops another. No loop applies jitter or takes a lock across servers: where two servers could collide, the store statement decides. Only migrating at startup takes one, goose&rsquo;s <code>goose_lock</code> row.</p><p><a href="../../docs/background-services/">Background services reference &rarr;</a></p>'
    },
    API: {
      title: 'HTTP API',
      badge: 'entry', badgeText: 'per request',
      body: '<p>Requests start the per-dispatch and per-request goroutines: <code>POST /v1/jobs/run</code> and <code>POST /v1/job/{name}/dispatch</code> start a dispatch, <code>GET /v1/health</code> pings the store (<code>GET /v1/health/live</code> does not), and <code>GET /v1/execution/{id}/logs?follow=true</code> opens a live output stream.</p><p><code>DELETE /v1/execution/{id}</code> cancels a dispatch this server runs at once. For one held elsewhere it writes <code>cancel_requested_at</code> on the dispatch, keeping the first request&rsquo;s time, writes a <code>stopping</code> dispatch event, and returns the execution as it stands; the owner hears the event and renews its lease at once, which reports the request, or finds it at its next renewal if the notice was lost.</p><p><code>POST /v1/system/gc</code> runs garbage collection at once and answers with what it deleted. <code>GET /v1/event/stream</code> opens an event stream. A register (<code>POST /v1/jobs</code>) or stop (<code>DELETE /v1/job/{name}</code>) writes a job event, which wakes the periodic launches and the deploy pass on every joined server through the event broker; a wake already pending covers it.</p><p>On SIGINT or SIGTERM in-flight requests get 10s and every live stream ends at once. Running dispatches are not cancelled.</p><p><a href="../architecture/">Architecture diagram &rarr;</a></p>'
    },
    CAPS: {
      title: 'Capability refresh',
      badge: 'background', badgeText: 'every 1 min',
      body: '<p><code>registry.Refresh</code> asks every enabled provider for <code>Capabilities</code> in parallel, each under a 30s timeout, and applies every answer at once.</p><p><b>At startup:</b> once while loading configuration, before the server is built.<br><b>Skips:</b> providers with <code>enabled = false</code>, and <code>containerd</code> and <code>firecracker</code> providers, whose capabilities are built from connected nodes on every read. A provider disabled through the API is still asked, so its health is current when it is enabled again.</p><p>A provider that answers is marked healthy and its snapshot replaced. One that fails is marked unhealthy and keeps its last snapshot; admission rejects it with <code>provider-unhealthy</code> until a refresh succeeds. Errors from every provider are collected and joined.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>refreshing provider capabilities</code>. At startup the CLI prints <code>Some providers did not answer: ...</code> instead, and the server still starts.</p><p><a href="../../docs/background-services/#capability-refresh">Reference &rarr;</a></p>'
    },
    USAGE: {
      title: 'Usage snapshot refresh',
      badge: 'background', badgeText: 'every 15 s',
      body: '<p><code>ledger.Refresh</code> re-reads settled usage plus outstanding reservations for every quota pool&rsquo;s current period, from <code>quota_usage</code> and <code>quota_reservations</code>, so plans see what every server has charged.</p><p><b>At startup:</b> required. <code>ledger.New</code> loads the first snapshot, and a server that cannot read usage does not start (<code>could not read quota usage</code>).<br><b>Also:</b> before every task a dispatch runs.</p><p>A failed read keeps the last snapshot. Plans keep answering from it, and the reservation at dispatch is what enforces the limit. <code>UsageRefreshed</code> in <code>GET /v1/health</code> is when it was last read, and ages while reads fail.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>refreshing quota usage</code></p><p><a href="../../docs/background-services/#usage-snapshot-refresh">Reference &rarr;</a></p>'
    },
    DISABLED: {
      title: 'Disabled provider and node read',
      badge: 'background', badgeText: 'every 5 s',
      body: '<p><code>Server.refreshDisabled</code> reads the whole <code>disabled</code> table and hands it to the registry, so this server rejects a provider or agent node that any server sharing the store disabled with <code>vagabond provider disable</code>, <code>node disable</code> or <code>node drain</code>, and cancels what a drain overran on its own nodes.</p><p><b>At startup:</b> once, before serving and before the dispatch claim, so resumed dispatches already avoid those providers and nodes.<br><b>Also:</b> after every disable, enable or drain this server takes, before it answers.</p><p>A failed read keeps the last set. Under <code>-dev</code> the set is in memory and only this server sees it.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>reading disabled providers and nodes</code></p><p><a href="../../docs/background-services/#disabled-provider-and-node-read">Reference &rarr;</a></p>'
    },
    REAP: {
      title: 'Reservation reaper',
      badge: 'background', badgeText: 'every 5 min',
      body: '<p><code>Dispatcher.Reap</code> drops quota reservations no execution was recorded for: the process died, or the store refused the record, between reserving and recording. It selects reservations created more than 1h ago (<code>ledger.StaleAfter</code>) and drops, charging nothing, each one whose execution record does not exist.</p><p><b>At startup:</b> once, before serving.</p><p>A reservation whose execution is recorded is left to that execution&rsquo;s runner, and one whose record cannot be read is kept for the next tick. No provider is called.</p><p>On Postgres the pass is one serializable transaction that claims rows <code>FOR UPDATE SKIP LOCKED</code> and holds them while each record is looked up, so two servers never resolve the same reservation.</p><p class="dg-metric">Logs: info <code>resolved abandoned quota reservations</code> with <code>count</code>; warn <code>upkeep task failed</code> with <code>task</code> <code>resolving abandoned quota reservations</code></p><p><a href="../quotas/">Quotas diagram &rarr;</a></p>'
    },
    GC: {
      title: 'Garbage collection',
      badge: 'background', badgeText: 'every 1h, and on POST /v1/system/gc',
      body: '<p><code>Server.collect</code> deletes, through the store&rsquo;s <code>Collect</code>, the stored output of executions that ended longer ago than the server&rsquo;s <code>log_retention</code> (default <code>168h</code>), then every dispatch done longer ago than <code>execution_retention</code> (default <code>720h</code>), with its executions and any output they still have, then every event written longer ago than <code>event_retention</code> (default <code>168h</code>). <code>vagabond system gc</code> runs the same pass at once through <code>POST /v1/system/gc</code>, with a management token.</p><p><b>At startup:</b> no; the first pass is one interval in.</p><p>The deletes run in one serializable transaction. Events go by index, from the oldest up to the newest past <code>event_retention</code>, so those kept have no gap. The output delete is driven from the <code>execution_logs</code> chunks retention keeps; the dispatch delete takes rows whose <code>done_at</code> is past, so a dispatch still running or with an execution still releasing is never deleted. Once output is gone its logs read empty with 200; once a dispatch is gone it and its executions answer 404. Quota usage is never deleted. Deleting what another server already deleted deletes nothing, so several servers running it is harmless.</p><p class="dg-metric">Logs: info <code>collected old executions</code> with <code>logs</code>, <code>dispatches</code>, <code>executions</code> and <code>events</code>; warn <code>upkeep task failed</code> with <code>task</code> <code>collecting old executions</code></p><p><a href="../../docs/background-services/#garbage-collection">Garbage collection &rarr;</a></p>'
    },
    LAUNCH: {
      title: 'Periodic launches',
      badge: 'background', badgeText: 'at each launch, 1 min at most',
      body: '<p><code>Server.launchPass</code> reads every job with a schedule that is not stopped, through <code>PeriodicJobs</code>, and launches each whose next match after its last launch has come. Several missed matches make one launch.</p><p><b>At startup:</b> at once, without holding up serving. Each pass returns when the next should run: the earliest next launch, a minute away at most, so a job registered through a server this one hasn&rsquo;t joined is seen within a minute. The event broker wakes it at once on a register or stop on this server or a joined one.</p><p>Each launch is claimed with <code>ClaimLaunch</code>, one <code>UPDATE</code> that moves the job&rsquo;s <code>periodic_launches.launched_at</code> from the value read to now while the job is at the version read and not stopped. Only the server whose claim changed the row goes on, so the launch is made once however many servers run the loop. With <code>prohibit_overlap</code> it then asks <code>RunningDispatch</code> and skips the launch, still counted as made, while a dispatch of the job runs. Otherwise it loads the claimed version with no metadata and starts it through <code>Server.launch</code>, as <code>job dispatch</code> does.</p><p>One job failing does not hold up the others, and a failed launch waits for the job&rsquo;s next match.</p><p class="dg-metric">Logs: info <code>periodic launch</code> with <code>dispatch_id</code>; info <code>periodic launch skipped</code>; warn <code>upkeep task failed</code> with <code>task</code> <code>launching periodic jobs</code></p><p><a href="../../docs/background-services/#periodic-launches">Periodic launches &rarr;</a></p>'
    },
    DEPLOY: {
      title: 'Deploy pass',
      badge: 'background', badgeText: 'every 5 s, and on register or stop',
      body: '<p><code>Server.deployPass</code> (<code>internal/server/deploy.go</code>) reads every service job not stopped, through <code>ServiceJobs</code>, and every deployment, then brings each service&rsquo;s deployments in line with its current version. That version is planned as a run would be, and gets a deployment on each provider in <code>Plan.Deployable</code>: every admitted provider, then those rejected only for reasons that may clear, such as <code>quota-exhausted</code>, <code>provider-disabled</code> or <code>provider-unhealthy</code>.</p><p><b>At startup:</b> at once, beside serving.<br><b>Also:</b> at once when the event broker hears of a register or stop on this server or a joined one. The 5s pass stays, since it also asks providers whether their deployments are ready.</p><p>Each deployment is moved on a step: <code>deploying</code> asks the provider (<code>Deployment</code>) and deploys when it holds nothing under the ID, then records <code>ready</code> or <code>failed</code>, and <code>failed</code> with the error when the provider refuses the deploy; one not ready within 10 minutes fails with <code>not ready after 10m0s</code>; a failed one is deployed again after 5 minutes. An older version that is ready keeps serving until the current one is ready on the same provider. One no longer wanted is marked <code>removing</code>, undeployed and its record deleted. One on a provider the configuration no longer names is deleted, and what it deployed is left on the platform.</p><p>Creating returns the record another server made first, and every state change is conditional on the state read, so servers running the pass at once never duplicate a deployment. One deployment failing does not hold up the others.</p><p class="dg-metric">Logs: info <code>deploying service</code>; info <code>service deployment ready</code> with <code>endpoint</code>; warn <code>service deployment failed</code> with <code>detail</code>; info <code>removed service deployment</code>; warn <code>deleting a deployment on a provider no longer configured; anything it deployed is left on the platform</code>; warn <code>upkeep task failed</code> with <code>task</code> <code>deploying services</code></p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    CLAIM: {
      title: 'Dispatch claim',
      badge: 'background', badgeText: 'every 30 s',
      body: '<p><code>Server.claim</code> takes over dispatches whose owner stopped renewing the lease. <code>ClaimDispatches</code> gives every dispatch with no <code>done_at</code> whose lease expired, except those this server is running, this server as owner, the next epoch and a lease 60s from now, in one statement, so two servers never claim the same dispatch. That covers running dispatches and ended ones whose executions are still settling or releasing. From the claim on, every write under the previous epoch is refused.</p><p><b>At startup:</b> once, before serving.</p><p>Each claimed dispatch is resumed in its own goroutine on a context that outlives server shutdown. The lease is held, a cancel requested before the claim is acted on at once, and a runner is restored for every execution not yet terminal, collected and released, starting at the first step its record says is left. An ended dispatch keeps its ending; a running one is given one from its executions. Either is recorded done once every runner has finished. A dispatch whose executions cannot be read stays open; its new lease lapses and a later claim tries again.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>claiming abandoned dispatches</code>; per dispatch, info <code>dispatch resumed</code> with <code>epoch</code>, then info <code>resumed dispatch finished</code> with <code>state</code> and <code>reason</code>, or warn <code>resuming the dispatch failed</code></p><p><a href="../task-path/">Task path diagram &rarr;</a> &middot; <a href="../execution-states/">Execution states diagram &rarr;</a></p>'
    },
    DISPATCH: {
      title: 'Dispatch run',
      badge: 'process', badgeText: 'per dispatch',
      body: '<p>One goroutine per dispatch started through <code>POST /v1/jobs/run</code> or <code>POST /v1/job/{name}/dispatch</code>, started by a periodic launch, or resumed by a claim. Runs the job&rsquo;s tasks in order, starting an execution runner for each attempt and waiting for its first answer, and records how the dispatch ended: <code>succeeded</code>, <code>failed</code> or <code>unanswered</code>. It then waits for every runner to finish through release and records the dispatch done (<code>done_at</code>), which ends the lease.</p><p>Runs on a context detached from the request, so the request returns the dispatch ID at once. Cancelled by <code>DELETE /v1/execution/{id}</code> on one of its executions: at once on this server, or through a cancel request its lease renewal reports, at once on the request&rsquo;s <code>stopping</code> event. Shutdown does not stop it; the process exit does, and the dispatch is resumed once its lease lapses.</p><p>Retry submissions wait <code>backoff.initial</code> (default 5s) doubling to <code>backoff.max</code> (default 30s). A resumed dispatch follows only the executions already created: the job file is not stored, so tasks not yet reached are not run.</p><p class="dg-metric">Logs: info <code>dispatch started</code>; once the dispatch is done, info <code>dispatch finished</code> with <code>tasks</code> and <code>succeeded</code>, or warn <code>dispatch finished without an answer</code> with <code>tasks</code> and <code>error</code></p><p>A panic in it ends the dispatch <code>unanswered</code> with the panic as its error, logged as <code>recovered a panic</code> with the stack. A dispatch claimed past 5 resumes is ended without running anything.</p><p><a href="../task-path/">Task path diagram &rarr;</a> &middot; <a href="../execution-states/">Execution states diagram &rarr;</a> &middot; <a href="../../docs/dispatch/#panics">Panics &rarr;</a></p>'
    },
    LEASE: {
      title: 'Lease renewal',
      badge: 'process', badgeText: 'every 20 s per dispatch',
      body: '<p>One goroutine per held dispatch, started or claimed, extending its lease to 60s from each renewal through <code>RenewDispatch</code>. The first renewal is 20s after the lease is taken, and each write has a 10s timeout. A renewal applies only while the owner and epoch match and the dispatch is not done, and returns any cancel requested for it. The dispatch&rsquo;s <code>stopping</code> event, written when someone asks to stop it through any joined server, renews at once, so the cancel is acted on without waiting for the next tick.</p><p>A cancel request stops every runner under the lease, each cancelling its execution, and the dispatch starts no further task. A refused renewal means another server claimed the dispatch: the lease is lost, every runner stops without cancelling or releasing its execution (<code>ErrLeaseLost</code>), and the dispatch writes no ending. Any other failure waits for the next tick: two renewals can fail before the lease lapses.</p><p>Runs on a context detached from the dispatch, so a cancelled dispatch keeps its lease until its executions are released. Stops once the dispatch is recorded done or the lease is lost. A panic in it loses the lease.</p><p class="dg-metric">Logs: none, but <code>recovered a panic</code> for a panic</p><p><a href="../../docs/dispatch/#leases">Leases &rarr;</a></p>'
    },
    RUNNER: {
      title: 'Execution runner',
      badge: 'process', badgeText: 'per execution',
      body: '<p>One goroutine per execution, under its dispatch&rsquo;s lease and the only writer of its record: submit, watch, collect, settle, release. Each step leaves a mark on the record, so a runner restored after a claim starts at the first step not done. The attempt takes the runner&rsquo;s first answer, once the execution is terminal, lost or failed to submit; settling and releasing follow.</p><p><b>Watch:</b> <code>Status</code> polls back off from 2s to 15s. A failed poll makes the execution <code>lost</code>, and polling goes on; one the provider no longer knows, or still failing after 24h lost, is <code>failed</code>.<br><b>Cancel:</b> the provider&rsquo;s <code>Cancel</code>, then one <code>Status</code> for the times it ran.<br><b>Release:</b> retried 250ms doubling to 10s until it succeeds or the provider no longer knows the execution.<br>Every <code>Status</code>, <code>Result</code>, <code>Cancel</code> and <code>Release</code> call has a 30s timeout.</p><p>Every write is checked against the lease. A refused one means another server claimed the dispatch: the runner stops and calls the provider no further. Any other store failure is retried, 250ms doubling to 10s with a 10s timeout per try, until the write lands.</p><p class="dg-metric">Logs: warn <code>releasing provider leftovers</code> with <code>execution</code> and <code>error</code>, per failed release; warn <code>store write failed, retrying</code> with <code>error</code></p><p>A panic in it records the execution <code>failed</code> as <code>internal</code> and answers its task, skipping settle and release.</p><p><a href="../task-path/">Task path diagram &rarr;</a> &middot; <a href="../execution-states/">Execution states diagram &rarr;</a></p>'
    },
    POOLRES: {
      title: 'Node reservations',
      badge: 'filter', badgeText: 'checked on read',
      body: '<p>Not a loop. <code>nodes.Conns</code> holds room on a node between placing a workload and the node reporting it, so two dispatches on this server cannot both take the last room. Counted once per node, whatever providers draw on it. In memory, per server process.</p><p><b>Taken:</b> by dispatch, after the quota reservation and before the execution is recorded, and by a service instance start before it submits. A node without room, or not connected, is refused with <code>plugin.ErrNoRoom</code>, and dispatch or the start goes on to the next node.<br><b>Dropped:</b> when the node&rsquo;s report includes the workload, after 2m, when the task does not translate or <code>Submit</code> fails, and on <code>Release</code>.</p><p>The 2m is compared against the clock when a node&rsquo;s room is read, and a reservation past it is dropped then.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    LISTENER: {
      title: 'Agent listener',
      badge: 'process', badgeText: 'long-running',
      body: '<p><code>Server.ServeAgents</code> runs <code>nodes.Conns.Serve</code> (<code>internal/nodes/serve.go</code>), which accepts agent connections on <code>agent_bind</code> and runs one goroutine per session: on an <code>agent_tls</code> listener a TLS handshake within 10s, then a yamux session serving the <code>Node</code> gRPC endpoint. Every registration is answered with the held workloads the server has no use for, from each one&rsquo;s execution record, or for a service instance from its deployment&rsquo;s. The proxy opens its tunnels on these sessions, and refuses any the agent opens.</p><p>A node is registered while its session holds. yamux sends a keepalive every 30s on both sides and closes a session whose keepalive fails, which is how a dead peer is detected. When the session ends, the node is removed. An agent reconnecting under the same name replaces and closes its old session. A failed accept, such as one out of file descriptors, is retried, 5ms doubling to 1s; the listener closing while the server runs stops the server, API included. On shutdown the listener closes and every session is closed.</p><p class="dg-metric">Logs: info <code>serving agents</code>; info <code>node registered</code>, only for a node not already connected; warn <code>node disconnected</code>; warn <code>agent connection failed</code> when a session cannot be opened; warn <code>accepting agent connections failed, retrying</code> per failed accept</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    CALLER: {
      title: 'Service requests',
      badge: 'entry', badgeText: 'per request',
      body: '<p>HTTP requests to a service&rsquo;s hostname, on the proxy listener rather than the API. Each runs in the listener&rsquo;s own goroutine and, when it finds no instance with room on a pool, starts one.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    PROXYL: {
      title: 'Proxy listener',
      badge: 'process', badgeText: 'long-running, with a proxy block',
      body: '<p><code>Server.ServeProxy</code> (<code>internal/server/proxy.go</code>) on the <code>proxy</code> block&rsquo;s <code>bind</code>, default <code>0.0.0.0:4750</code>, with TLS when its <code>tls</code> block names a certificate and key. Builds the routes once before it serves, then runs the routes refresh beside it. Headers must arrive within 10s.</p><p>Per request it reserves quota blocks through the ledger, reads the node reports for running instances, and opens tunnels on the agents&rsquo; sessions. A request that finds no instance with room starts one in a goroutine that outlives it: the instance is placed and its room reserved, submitted, then checked every 250ms through a tunnel until it is ready, for 2 minutes at most; one that never answers is cancelled. Later requests wait for the same start.</p><p>On shutdown in-flight requests get 10s; then the refresh stops and every block held is settled. The listener stopping on its own stops the server.</p><p class="dg-metric">Logs: info <code>serving</code> with <code>listen_addr</code> and <code>tls</code>; warn <code>a provider failed to answer for a service</code> with <code>namespace</code>, <code>service</code>, <code>provider</code> and <code>error</code>; info <code>stopped</code></p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    ROUTES: {
      title: 'Routes refresh',
      badge: 'background', badgeText: 'every 2 s',
      body: '<p><code>Proxy.Refresh</code> (<code>internal/proxy/routes.go</code>) reads every service job not stopped and every deployment, and builds the routing table: each service by its hostnames, with the newest ready deployment on each provider, the providers ranked as a plan ranks them. A provider the plan rejects, as one turned off or without room for another quota block, takes none of the service&rsquo;s requests until the reason clears. A deployment ready or gone is routed within 2s.</p><p><b>At startup:</b> once before the proxy serves.<br><b>Skips:</b> a service whose version does not load, which keeps no route until it does; a deployment on a provider that hosts no services, while the service&rsquo;s other providers are routed.</p><p>Each deployment keeps its transport and meter from one refresh to the next. The refresh also sweeps every meter: a deployment gone cold has its block settled, one busy with a block 5 minutes old has it replaced, and one routed no more has its block settled and its meter dropped.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>refreshing service routes</code></p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    HEALTH: {
      title: 'Store health',
      badge: 'filter', badgeText: 'per request',
      body: '<p>Not a loop. <code>GET /v1/health</code> pings the store on each request with a 5s timeout: 200 with <code>Store</code> <code>ok</code>, or 503 with <code>Store</code> <code>unreachable</code> and <code>StoreError</code>. It also reports <code>UsageRefreshed</code> and how many dispatches this server is running.</p><p>The server recovers from an outage on its own: execution runners retry each write until the store takes it, a dispatch whose lease lapsed meanwhile is claimed and its runners restored while the old owner&rsquo;s writes are refused, the loops retry on their next tick, and the reaper drops reservations whose execution was never recorded.</p><p><a href="../../docs/dispatch/#store-outage">Store outage &rarr;</a></p>'
    },
    FOLLOW: {
      title: 'Output follow',
      badge: 'process', badgeText: 'per request',
      body: '<p><code>Server.sendLogs</code>, one per open <code>?follow=true</code> request, on whichever server it reaches. Sends the execution&rsquo;s stored output from <code>offset</code>, then reads the record and the store again every 1s and sends what was stored since, flushing every write. It never reaches the provider.</p><p>It ends after a read made once the record was terminal, which the runner writes only after the last of the output; at once when the client goes or shutdown begins. A record that cannot be read is tried again.</p><p class="dg-metric">Logs: warn <code>reading stored output ended early</code> when a read fails after the body began</p><p><a href="../live-output/">Live output diagram &rarr;</a></p>'
    },
    EVSTREAM: {
      title: 'Event stream',
      badge: 'process', badgeText: 'per request',
      body: '<p><code>Server.sendEvents</code>, one per open <code>GET /v1/event/stream</code>, on whichever server it reaches. It starts listening to the event broker before its first read of the <code>events</code> table, so nothing written between the two is missed, then reads the table again, up to 1000 events at a time, each time the broker hears of an event it picks. <code>job run</code>, <code>job dispatch</code> and <code>execution logs -f</code> follow a run this way.</p><p>With nothing heard for 10s it reads anyway, in case a notice was lost, and sends <code>{}</code> if it has sent nothing for 10s. A read that fails is tried again at the next notice or 10s later. It ends when the client goes, when shutdown begins, or when the events after its index were collected.</p><p><a href="../../docs/api/#stream-events">Stream events &rarr;</a></p>'
    },
    BROKER: {
      title: 'Event broker',
      badge: 'process', badgeText: 'in memory',
      body: '<p><code>events.Broker</code> (<code>internal/events/broker.go</code>), held by the store. Once a write that changes a job, dispatch, execution or deployment commits, the store hands its event to the broker, which wakes every waiter on this server that picked such an event and hands the event to the peer listener for every joined server. Events joined servers send in wake this server&rsquo;s waiters and are not sent on again.</p><p>Waiters: event streams, periodic launches and the deploy pass on job events, and a held lease on its dispatch&rsquo;s <code>stopping</code> event. A waiter re-reads the store when woken, and also reads on its own timer, so a lost or merged wake-up only costs time.</p><p><a href="../../docs/deployment/#joining">Joining &rarr;</a></p>'
    },
    CAPTURE: {
      title: 'Output capture',
      badge: 'process', badgeText: 'per execution',
      body: '<p><code>capture.run</code>, one per running execution whose provider holds its output (<code>cloud-run</code>, <code>cloud-build</code>, <code>code-engine</code>, <code>containerd</code>, <code>firecracker</code>), started by its runner once the provider has the work and ended by <code>collect</code>. Calls <code>CaptureLogs</code> until the output is whole, and a second goroutine stores what has arrived every 1s, so the store is never more than a second behind.</p><p>A call that returns early is made again after 1s doubling to 30s; once the execution has ended, three failed calls or 5 minutes end it with what it has, marked truncated. A capture a claimed dispatch restores begins from what the store holds. A write the lease refused stops it.</p><p class="dg-metric">Logs: warn <code>capturing output</code> with <code>execution</code> and <code>error</code> per call that returned early; warn <code>reading stored output back</code>; warn <code>output left incomplete</code></p><p><a href="../live-output/">Live output diagram &rarr;</a></p>'
    },
    AGENT: {
      title: 'vagabond agent',
      badge: 'entry', badgeText: 'node process',
      body: '<p><code>internal/cli/agent.go</code> reads the node (<code>agent/fingerprint</code>), delegates its cgroup unless <code>-cgroup-parent</code> is set, connects to containerd, re-arms the timeout of every workload already in the <code>vagabond</code> namespace, asks each executor what it is, vagabond-firecracker too with <code>-firecracker</code>, then dials the server until SIGINT or SIGTERM.</p><p>A failure before the dial exits with status 1. A server that cannot be reached is not a startup failure; the agent keeps retrying.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    CONN: {
      title: 'Server connection',
      badge: 'process', badgeText: 'reconnect 1 s to 30 s',
      body: '<p><code>Agent.Run</code> holds one session to a server and dials again whenever it drops, trying each <code>-server</code> address in turn from the last that answered, each within 10s. When none connects and registers, the attempt fails and doubles the wait, from 1s to 30s. A session that registered and then dropped resets it to 1s.</p><p>Keepalive is yamux&rsquo;s, every 30s. Workloads keep running while disconnected; they belong to containerd, and the agent reports them when it reconnects.</p><p>The session also carries the server&rsquo;s tunnels to service instances, one goroutine each: the agent dials the instance&rsquo;s address and port, within 5s, and copies bytes both ways until either side closes. A stream that has not shown what it is within 10s is closed.</p><p class="dg-metric">Logs: info <code>connected</code> with <code>pool</code> and <code>connected_to</code>, every agent line carrying <code>node</code> and <code>server_addr</code>; warn <code>lost the server</code>; warn <code>connecting to the server failed</code> with <code>error</code> and <code>retry_in</code>, the next wait</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    REPORT: {
      title: 'Workload report',
      badge: 'background', badgeText: 'every 10 s',
      body: '<p>Re-registers the node through <code>Node.Register</code> with its executors and every workload they hold, containerd&rsquo;s containers and vagabond-firecracker&rsquo;s <code>Held</code>, each with what it takes, its declared CPU and memory plus its executor&rsquo;s overhead, and whether it is still running. The server sizes the node&rsquo;s free room from these reports.</p><p><b>Interval:</b> 10s, which catches a workload finishing on its own.<br><b>Also:</b> on connecting, after a <code>Submit</code> that started a workload, and after every <code>Cancel</code> or <code>Release</code>.</p><p>Change signals coalesce: one pending signal covers any number of changes. A failed report is not fatal; the next one carries everything, and a connection that is really gone ends through the session closing.</p><p>Each report is answered with the held workloads the server has no use for: released, never recorded, or not an execution ID, and a service instance that has stopped. The agent releases each through its own <code>Release</code>; a failed one is answered again on the next report. A service instance is reported with the deployment it serves, and one the server answers to cancel, its deployment gone, is stopped.</p><p class="dg-metric">Logs: warn <code>reporting workloads failed</code> with <code>error</code>; info <code>released a workload the server has no use for</code> with <code>execution_id</code>; warn <code>releasing a workload the server has no use for failed</code> with <code>execution_id</code> and <code>error</code></p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    TIMEOUT: {
      title: 'Timeout watcher',
      badge: 'process', badgeText: 'per workload',
      body: '<p>One goroutine per container that declares a timeout, stopping it once it has run that long: SIGTERM, then SIGKILL 10s later if it has not exited. A microVM&rsquo;s timeout is vagabond-firecracker&rsquo;s to watch.</p><p><b>Deadline:</b> the workload&rsquo;s start plus its timeout, both stored as container labels (<code>vagabond.started</code>, <code>vagabond.timeout</code>), so a restarted agent watches the same deadline.<br><b>Started:</b> on submit, and for every held workload when the agent starts.</p><p>A workload without a timeout gets no watcher. A watcher that cannot load the task exits and leaves the workload running.</p><p class="dg-metric">Logs: none</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    IDLE: {
      title: 'Idle stop',
      badge: 'background', badgeText: 'every 10 s, and on every change',
      body: '<p><code>Agent.stopIdle</code> runs before each workload report and cancels every service instance with no tunnel open that has gone its pool&rsquo;s <code>idle</code> (default 5m) since its last tunnel closed, or since it started. The cancel is the executor&rsquo;s: SIGTERM, then SIGKILL 10s later, for a container.</p><p><b>At startup:</b> no; it runs only while the agent is connected, so an instance keeps running while the agent is away.</p><p>The stop shows on the next report, and the server answers by having the instance released. One that fails to stop is logged and left running; the next pass does not try it again. After an agent restart its instances are no longer known as instances, and the server has them released.</p><p class="dg-metric">Logs: info <code>stopped an idle service instance</code> with <code>execution_id</code>; warn <code>stopping an idle service instance failed</code> with <code>execution_id</code> and <code>error</code></p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    TRIM: {
      title: 'Log trim',
      badge: 'background', badgeText: 'every 10 s',
      body: '<p><code>Containerd.trim</code> frees the front of every container&rsquo;s log in <code>&lt;data-dir&gt;/logs</code> past <code>-max-log-mib</code>, in whole 256 KiB chunks, as a hole: the file keeps its length, so offsets still count from the first byte. vagabond-firecracker trims its microVMs&rsquo; logs itself after each write.</p><p>A log released meanwhile is skipped. One that cannot be trimmed grows until its workload is released.</p><p class="dg-metric">Logs: warn <code>trimming a workload&rsquo;s output failed</code> with <code>error</code></p>'
    },
    IMAGES: {
      title: 'Image cleanup',
      badge: 'background', badgeText: 'every 1 h',
      body: '<p><code>namespace.sweep</code>, one per executor&rsquo;s containerd namespace: <code>vagabond</code>, and <code>vagabond-firecracker</code> with <code>-firecracker</code>. Removes each image no container names whose record was last updated <code>-image-retention</code> or more ago, 7 days by default; containerd frees its content and snapshots before the removal returns.</p><p>Every submission pulls its image, which updates its record even when nothing is downloaded, so an image in regular use stays. A submission holds off a removal from its pull until its container exists. With <code>-image-retention 0</code> it never runs.</p><p class="dg-metric">Logs: info <code>removed an unused image</code> with <code>image</code>; warn <code>removing unused images failed</code> with <code>error</code></p>'
    },
    STORE: {
      title: 'Store (Postgres or CockroachDB)',
      badge: 'storage', badgeText: 'shared state',
      body: '<p><code>state/postgres</code>, or memory stores under <code>-dev</code>. The loops and runners read and write <code>dispatches</code> (owner, epoch, lease, cancel request, <code>done_at</code>), <code>executions</code> (the record and its <code>logs_at</code> and <code>released_at</code> marks), <code>execution_logs</code>, <code>quota_usage</code>, <code>quota_reservations</code>, for periodic launches <code>jobs</code> and <code>periodic_launches</code>, for the deploy pass and the routes refresh <code>jobs</code> and <code>deployments</code>, and with a <code>vault</code> block <code>signing_keys</code>, where a rotation inserts a key only while none younger than 30 days exists, so servers rotating together store one.</p><p>Several servers can share one store. Every loop runs on every server, and the store keeps them apart: the claim is one <code>UPDATE ... RETURNING</code> that moves the dispatch to its next epoch, so a lapsed dispatch goes to exactly one server and every write under the old lease is refused; the reaper resolves each stale reservation under a <code>SKIP LOCKED</code> row lock; a periodic launch is one <code>UPDATE</code> guarded by the last launch the server read, so one server makes it; a deployment is created by an insert that returns the row already there, and changed by an <code>UPDATE</code> guarded by the state the server read; the refreshes are per-server reads.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    PROVIDERS: {
      title: 'Providers',
      badge: 'data', badgeText: 'external',
      body: '<p>The configured plugins and the platforms behind them: <code>cloud-run</code>, <code>cloud-build</code>, <code>code-engine</code>, <code>lambda</code>, <code>oci-functions</code>, <code>containerd</code> and <code>firecracker</code>. The capability refresh calls <code>Capabilities</code> (<code>containerd</code> and <code>firecracker</code> providers excepted); execution runners call <code>Submit</code>, <code>Status</code>, <code>Cancel</code>, <code>Result</code> and <code>Release</code>, and their output captures <code>CaptureLogs</code>. The deploy pass calls <code>Deploy</code>, <code>Deployment</code> and <code>Undeploy</code> on a provider that hosts services, and the proxy sends requests through each deployment&rsquo;s <code>Transport</code>. The reaper and the output follow call none.</p><p>A call made through dispatch that the platform rejects as unauthorized has the provider&rsquo;s credential resolved again from its source, at most once a minute, and is made once more.</p>'
    },
    REGSNAP: {
      title: 'Capability snapshots',
      badge: 'storage', badgeText: 'server memory',
      body: '<p>Held by the registry: each provider&rsquo;s capabilities with their observation time, and whether it answered its last refresh. Admission reads them on every plan, dispatch, deploy pass and routes refresh without calling anything. Beside them, the providers an operator disabled through the API, as the disabled provider read last found them.</p><p>Not persisted; rebuilt by the startup refresh and read. A <code>containerd</code> provider&rsquo;s capabilities are built from connected nodes on every read instead.</p>'
    },
    LEDSNAP: {
      title: 'Usage snapshot',
      badge: 'storage', badgeText: 'server memory',
      body: '<p>Held by the ledger: settled usage plus outstanding reservations per pool and period. Admission reads it for the quota check and <code>provider.free_quota_percent</code>, and <code>GET /v1/providers</code> reports it.</p><p>Up to 15s old in a plan. Reserving is decided by the store in one statement, so a stale snapshot never lets two dispatches over-commit a pool.</p><p><a href="../quotas/">Quotas diagram &rarr;</a></p>'
    },
    NODES: {
      title: 'Connected nodes',
      badge: 'storage', badgeText: 'server memory',
      body: '<p><code>nodes.Conns</code>: each connected node with its last report and session, and the room reserved on each. Filled by the agent listener, read and reserved on by the <code>containerd</code> and <code>firecracker</code> providers, read by <code>GET /v1/nodes</code>. The proxy reads the reports for each deployment&rsquo;s running instances and opens tunnels on the sessions.</p><p>Beside its own nodes it holds every joined server&rsquo;s, as each last listed them; room on those is reserved by calling the server holding the node.</p><p>Not persisted. After a server restart, agents reconnect with backoff and report again.</p>'
    },
    PEERL: {
      title: 'Peer listener',
      badge: 'process', badgeText: 'with peer_bind',
      body: '<p><code>Server.ServePeers</code> runs <code>nodes.Conns.ServePeers</code> (<code>internal/nodes/peers.go</code>), which accepts other servers&rsquo; sessions on <code>peer_bind</code> the way the agent listener accepts agents: mutual TLS with <code>peer_tls</code> beyond loopback, a 10s handshake, yamux, failed accepts retried 5ms doubling to 1s.</p><p>On each session it answers <code>Peer.Watch</code>, a stream of this server&rsquo;s nodes with the room free on each, sent again whenever a node connects or leaves or room is reserved or released, and between them each event this server saves; <code>Reserve</code>, holding room under the same lock its own placements take; and <code>Unreserve</code>. A caller 1024 events behind has its stream ended with <code>ResourceExhausted</code>. A stream naming one of its nodes is joined to a stream on that node&rsquo;s session.</p><p class="dg-metric">Logs: info <code>serving peers</code>; warn <code>peer connection failed</code>; warn <code>accepting peer connections failed, retrying</code></p><p><a href="../../docs/background-services/#peer-listener">Peer listener &rarr;</a></p>'
    },
    JOIN: {
      title: 'Joining peers',
      badge: 'background', badgeText: 'lookup 10s',
      body: '<p><code>Server.Join</code> runs <code>nodes.Conns.Join</code>: every 10s it looks up each <code>join</code> host and dials each address not yet dialled, one goroutine per peer. A peer that answers with this server&rsquo;s own name is never dialled again.</p><p>Each goroutine opens its peer&rsquo;s <code>Watch</code> stream. Each node list replaces what that peer listed before, and each event goes to this server&rsquo;s event broker, which wakes its waiters without sending the event on. A broken stream, or a session whose yamux keepalive fails, within about 30s of the peer going away, forgets the peer and its nodes; its address is dialled again at the next lookup.</p><p class="dg-metric">Logs: info <code>joined a peer</code> with <code>peer_addr</code> and <code>peer_name</code>; warn <code>looking up a peer failed</code>, <code>connecting to a peer failed</code>, <code>lost a peer</code>, <code>relaying to a peer&rsquo;s node failed</code></p><p><a href="../../docs/background-services/#joining-peers">Joining peers &rarr;</a></p>'
    },
    PEERSRV: {
      title: 'Joined servers',
      badge: 'entry', badgeText: 'other servers',
      body: '<p>Other servers on the same store, each with its own agents. Each dials this one as this one dials it; each calls only on the session it dialled.</p><p><a href="../../docs/deployment/#multiple-servers">Multiple servers &rarr;</a></p>'
    },
    CONTAINERD: {
      title: 'containerd',
      badge: 'data', badgeText: 'node runtime',
      body: '<p>The node&rsquo;s containerd, <code>vagabond</code> namespace. It owns the workloads, so they keep running while the agent is disconnected. The workload report lists its containers; the timeout watcher stops their tasks; the image cleanup removes the images they no longer use.</p>'
    },
    FIRECRACKER: {
      title: 'vagabond-firecracker',
      badge: 'data', badgeText: 'microVMs',
      body: '<p>The daemon the agent starts to run its microVMs, with loops of its own, so a microVM&rsquo;s deadline holds and its output is kept while the agent is down:</p><p><b>Supervision:</b> one task per running microVM, copying its output to the execution&rsquo;s log, saving its end, and shutting the microVM down.<br><b>Timeout:</b> one per microVM with a timeout, from its saved start: SIGTERM, then SIGKILL 10 s later.<br><b>Recovery:</b> once at start, taking back what a previous daemon left.</p><p>The workload report reads its <code>Held</code>.</p><p><a href="../firecracker/">Firecracker diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | Processes, the API and service requests that start the loops |
| <span class="dg-swatch dg-background"></span> | Periodic loop |
| <span class="dg-swatch dg-process"></span> | Listener, or goroutine per dispatch, execution, session, request or workload |
| <span class="dg-swatch dg-filter"></span> | Checked when read; not a loop |
| <span class="dg-swatch dg-storage"></span> | State the loops read and write |
| <span class="dg-swatch dg-success"></span> | External systems: provider platforms, containerd, vagabond-firecracker |

## Service summary

| Service | Runs in | Interval | At startup | Code |
|---------|---------|----------|------------|------|
| Capability refresh | Server | 1m | Yes, before the server is built | `registry.Refresh` |
| Usage snapshot refresh | Server | 15s, and before each task | Yes, required | `ledger.Refresh` |
| Disabled provider read | Server | 5s, and after each disable or enable | Yes, before serving | `Server.refreshDisabled` |
| Reservation reaper | Server | 5m | Yes, before serving | `Dispatcher.Reap` |
| Dispatch claim | Server | 30s | Yes, before serving | `Server.claim` |
| Garbage collection | Server | 1h, and on `POST /v1/system/gc` | No | `Server.collect` |
| Periodic launches | Server | At the next launch, 1m at most, and after each register or stop on any joined server | Yes, beside serving | `Server.launchPass` |
| Deploy pass | Server | 5s, and after each register or stop on any joined server | Yes, beside serving | `Server.deployPass` |
| Signing key refresh | Server | 10m, with a `vault` block | Yes, before serving | `Keyring.Refresh` |
| Routes refresh | Server | 2s, with a `proxy` block | Yes, before the proxy serves | `Proxy.Refresh` |
| Certificate reload | Server | On SIGHUP, with a `tls`, `agent_tls`, `peer_tls` or proxy `tls` block | No | `Server.ReloadCertificates` |
| Dispatch run | Server | Per dispatch | | `Dispatcher.Run`, `Dispatcher.Resume` |
| Execution runner | Server | Per execution, `Status` every 2s to 15s | | `runner.run` |
| Lease renewal | Server | 20s per dispatch, and at once on its `stopping` event, until it is done | | `Dispatcher.hold` |
| Agent listener | Server | Long-running | Yes | `Server.ServeAgents`, `Conns.Serve` |
| Peer listener | Server | Long-running, with `peer_bind` | Yes | `Server.ServePeers`, `Conns.ServePeers` |
| Joining peers | Server | Lookup every 10s; one `Watch` stream per peer | Yes | `Server.Join`, `Conns.Join` |
| Proxy listener | Server | Long-running, with a `proxy` block | Yes | `Server.ServeProxy` |
| Instance start | Server | Per start, checked every 250ms, 2m at most | | `router.startInstance` |
| Output capture | Server | Per running execution, storing every 1s | For a claimed dispatch's running executions | `capture.run` |
| Output follow | Server | Per request, record and output read every 1s | | `Server.sendLogs` |
| Event stream | Server | Per request, read on each event it picks, and every 10s | | `Server.sendEvents` |
| Server connection | Agent | Backoff 1s to 30s | Yes | `Agent.Run` |
| Workload report | Agent | 10s, and on every change | On connecting | `Agent.connect` |
| Idle stop | Agent | Before each workload report, while connected | No | `Agent.stopIdle` |
| Tunnel | Agent | Per tunnel the server opens | | `streams.serveTunnel` |
| Certificate reload | Agent | On SIGHUP, with TLS | No | `reloadCertificate` |
| Timeout watcher | Agent | Per container | For every held container | `Containerd.watch` |
| Log trim | Agent | 10s | No | `Containerd.trim` |
| Image cleanup | Agent | 1h per containerd namespace, none with `-image-retention 0` | No | `namespace.sweep` |
| MicroVM supervision and timeout | vagabond-firecracker | Per microVM | Taken back at start | `Executor::supervise`, `Executor::watch` |
