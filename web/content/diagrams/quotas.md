---
title: "Quota Accounting"
linkTitle: "Quota Accounting"
description: "Interactive diagram of how a task, or a service's requests, is charged against provider pools and namespace shares, admitted on headroom, reserved, settled and reaped in the ledger."
weight: 4
---

How a task's declared shape becomes a charge against every pool of a provider and the namespace's share of it, and how the ledger admits, reserves, settles and reaps that charge. A service is charged differently: the proxy estimates each deployment's instance time and requests, and charges them in blocks it reserves, settles and replaces as requests come. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  source: [
    'flowchart TD',
    '    subgraph CFG [Configuration]',
    '        TOTAL[Provider pools<br>provider pool blocks]:::storage',
    '        SHARE[Namespace share<br>namespace quota blocks]:::storage',
    '    end',
    '    TOTAL --> LIMITS[Compiled pools<br>meter, limit, period]:::process',
    '    SHARE --> LIMITS',
    '    TASK([Task declaration<br>cpu, memory, timeout]):::entry --> CHARGE[Charge per pool<br>meter over declared shape]:::process',
    '    LIMITS --> CHARGE',
    '',
    '    REFRESH[Usage snapshot refresh<br>start, every 15 s, each task]:::background --> SNAP[(Usage snapshot<br>settled + reserved)]:::storage',
    '    CHARGE --> HEADROOM[free_quota_percent<br>tightest pool free]:::check',
    '    CHARGE --> QCHECK[Admission quota check<br>used + charge within limit]:::check',
    '    SNAP --> HEADROOM',
    '    SNAP --> QCHECK',
    '    QCHECK -->|does not fit, will not pay| EXHAUSTED[quota-exhausted<br>rejection]:::reject',
    '    QCHECK -->|fits, or job pays| RESERVE[Reserve<br>declared charge]:::process',
    '',
    '    RESERVE -->|zero rows| REFUSAL[Refusal<br>next ranked provider]:::reject',
    '    RESERVE -->|rows inserted| RESV[(quota_reservations)]:::storage',
    '    RESV -->|runner settles| RAN{What<br>ran?}:::decision',
    '    RAN -->|nothing| DROP[Drop<br>charged nothing]:::process',
    '    RAN -->|a result| BILLED{Billed<br>amount?}:::decision',
    '    BILLED -->|yes| BILLEDCHG[Billed memory and CPU<br>over billed duration]:::process',
    '    BILLED -->|no| DECLCHG[Declared CPU and memory<br>over result duration]:::process',
    '    RAN -->|never answered| RESERVEDCHG[Declared shape<br>over declared timeout]:::process',
    '    RAN -->|otherwise| SEENCHG[Declared shape<br>over time seen running]:::process',
    '    BILLEDCHG --> SETTLE[Settle<br>reservation replaced]:::process',
    '    DECLCHG --> SETTLE',
    '    RESERVEDCHG --> SETTLE',
    '    SEENCHG --> SETTLE',
    '    SETTLE --> USAGE[(quota_usage)]:::storage',
    '',
    '    RESV -->|no execution record| REAPER[Reservation reaper<br>every 5 min, over 1 h old]:::background',
    '    REAPER --> DROP',
    '    REFRESH -->|reads| USAGE',
    '',
    '    PROXYREQ([Service request<br>at the proxy]):::entry --> BLOCK{Block held<br>with room?}:::decision',
    '    BLOCK -->|yes| METER[Estimate per deployment<br>instances, linger, increment]:::process',
    '    BLOCK -->|"none, or 80% spent"| ROLL[Reserve a block<br>a minute of every instance,<br>a full load of requests]:::process',
    '    CHARGE -->|a block| ROLL',
    '    ROLL -->|zero rows| LEFTOUT[Provider left out 15 s<br>next ranked provider]:::reject',
    '    ROLL -->|rows inserted| RESV',
    '    ROLL --> METER',
    '    ROLL -->|block replaced| SETTLEBLK[Settle the block<br>instance time, requests]:::process',
    '    METER -->|what the block covered| SETTLEBLK',
    '    SWEEP[Routes refresh sweep<br>every 2 s]:::background -->|"gone cold, or<br>5 min old"| SETTLEBLK',
    '    SETTLEBLK --> USAGE',
  ].join('\n'),

  info: {
    TOTAL: {
      title: 'Provider Pools',
      badge: 'storage', badgeText: 'configuration',
      body: '<p>Each <code>pool</code> block inside a <code>provider</code> is one budget: a <code>meter</code>, a positive whole-number <code>limit</code> in the meter&rsquo;s unit, and a <code>period</code>. All three are required and nothing has a default; no provider ships preset pools.</p><p>Pools are additive. An execution charges every pool whose meter it touches and must fit all of them, so a daily pool can sit inside a monthly one. A provider with no pools is unlimited and is never reserved, settled or reaped.</p><p>Usage is counted under the pool&rsquo;s name, so renaming a pool starts its count from zero.</p><p><a href="../../docs/configuration/#pool-block">pool block &rarr;</a></p>'
    },
    SHARE: {
      title: 'Namespace Share',
      badge: 'storage', badgeText: 'configuration',
      body: '<p><code>namespace &quot;ci&quot; { quota &quot;aws-lambda&quot; { pool ... } }</code> declares the namespace&rsquo;s own slice of one provider, in the same syntax as a provider pool. It is counted under the namespace on that provider.</p><p>An execution charges the provider total and its namespace&rsquo;s share, and must fit both. Shares may add up past the total; the total still binds, so a namespace can be refused by the total while its share has room. A namespace with no share is limited by the provider&rsquo;s pools alone.</p><p>Every execution runs in a namespace, <code>default</code> unless the job names one. A job naming an undeclared namespace is refused.</p><p><a href="../../docs/configuration/#namespace-block">namespace block &rarr;</a></p>'
    },
    LIMITS: {
      title: 'Compiled Pools',
      badge: 'process', badgeText: 'quota.NewLimits',
      body: '<p><code>quota.NewLimits</code> validates each pool when the configuration loads and multiplies its limit into the meter&rsquo;s base unit, so it compares directly against an integer counter: &times; 1,024,000 for <code>gb_seconds</code>, &times; 1,000,000 for <code>cpu_seconds</code>, &times; 1000 for <code>seconds</code>. A limit that would overflow the counter is refused.</p><p><code>quota.Budgets</code> holds every provider&rsquo;s total and every namespace&rsquo;s shares.</p><p>Periods are <code>daily</code> (key <code>YYYY-MM-DD</code>) and <code>monthly</code> (key <code>YYYY-MM</code>), both UTC. A new period is a key nothing is counted under yet, so reset needs no job.</p>'
    },
    TASK: {
      title: 'Task Declaration',
      badge: 'entry', badgeText: 'entry point',
      body: '<p>A charge is computed from what the task declares, not from what it uses: <code>resources.cpu</code> (millicores), <code>resources.memory</code> (MiB) and <code>timeout</code>, held as a <code>quota.Usage</code>. That is what lets <code>job plan</code> price a task it is not going to run.</p><p>The same value prices the admission check, <code>free_quota_percent</code> and the dispatch reservation. An unparseable timeout counts as none.</p><p>A service&rsquo;s task has no timeout. Admission prices it as one block, the size the proxy reserves before a provider takes its requests (<code>plugin.ServiceBlock</code>), so a provider is checked and ranked by its room for one more block. What a service actually uses is charged by the proxy, as below.</p>'
    },
    CHARGE: {
      title: 'Charge per Pool',
      badge: 'process', badgeText: 'meters',
      body: '<p><b>executions</b>: 1.<br><b>requests</b>: 0 for a task; for a service, each request sent to a deployment.<br><b>gb_seconds</b>: memory &times; timeout, counted in MiB-milliseconds.<br><b>cpu_seconds</b>: CPU &times; timeout, counted in millicore-milliseconds.<br><b>seconds</b>: timeout, counted in milliseconds.</p><p>The timeout is rounded up to a whole millisecond. GB means GiB: 1024 MiB for one second is one GB-second.</p><p>A task with no <code>timeout</code> charges 0 to every meter but <code>executions</code>; one with no memory charges 0 to <code>gb_seconds</code>, one with no CPU 0 to <code>cpu_seconds</code>. A pool charged 0 is skipped: it cannot reject the task and does not lower <code>free_quota_percent</code>.</p><p>A service&rsquo;s block is priced by the same meters, its instance time standing in for the timeout and its requests counted on <code>requests</code>. It charges 0 to <code>executions</code>: a service&rsquo;s use never counts as an execution.</p>'
    },
    HEADROOM: {
      title: 'free_quota_percent',
      badge: 'check', badgeText: 'headroom',
      body: '<p>Per pool: 100 when nothing is counted, otherwise <code>floor((limit &minus; used) &times; 100 / limit)</code>, 0 once used reaches the limit. <code>free_quota_percent</code> is the minimum over the pools this task charges, in the provider&rsquo;s pools and the namespace&rsquo;s share; 100 when it charges none.</p><p>It depends on the task, so one provider reports different values to tasks that meter differently. <code>used</code> includes open reservations.</p><p>Published as <code>provider.free_quota_percent</code> for constraints and affinities, and the <code>headroom</code> scorer ranks on <code>clamp(free_quota_percent / 100)</code>.</p><p><a href="../admission/">Admission and ranking diagram &rarr;</a></p>'
    },
    QCHECK: {
      title: 'Admission Quota Check',
      badge: 'check', badgeText: 'check 17',
      body: '<p>The <code>quota</code> checker, last of the 17 admission checks, finds the first pool where <code>used + charge &gt; limit</code>: the provider&rsquo;s pools in configured order, then the namespace&rsquo;s share. Exactly reaching the limit fits.</p><p>It applies only when <code>max_cost_usd</code> is unset or 0. A job with <code>max_cost_usd &gt; 0</code> passes at any usage. It reads the usage snapshot, not the store. A service is checked for one block: a provider without room for it is rejected, and the proxy routes the service no requests there until the reason clears, while its deployment stays.</p><p><a href="../admission/">Admission and ranking diagram &rarr;</a></p>'
    },
    EXHAUSTED: {
      title: 'quota-exhausted',
      badge: 'reject', badgeText: 'transient',
      body: '<p>The provider is rejected for this task. The detail names the pool, in its unit:</p><p><code>Pool &quot;compute&quot; has 1000 of 200000 GB-seconds left and this task needs 1800, and the job will not pay for capacity beyond it.</code> A share begins <code>Namespace &quot;ci&quot;\'s pool</code>. Amounts are written out in full, so one million prints as <code>1000000</code>.</p><p>Transient: when no provider is admitted, the plan is marked retryable, since a period reset can admit the same job.</p>'
    },
    RESERVE: {
      title: 'Reserve',
      badge: 'process', badgeText: 'ledger.Reserve',
      body: '<p>Before each submission attempt, dispatch reserves the declared charge under the attempt&rsquo;s execution ID: one row per pool of both layers, zero charges included, so settlement knows each pool&rsquo;s period. The period key is the one current at reservation.</p><p>The headroom test and the insert are one <code>INSERT ... SELECT</code>: rows are written only if every pool with a non-zero charge has <code>settled + reserved + charge &le; limit</code>. It runs in a serializable transaction, up to 10 attempts on a serialization failure with jittered backoff capped at 500 ms, so two servers cannot both see room. Without a <code>store</code> block the in-memory store applies the same rule under one mutex.</p><p>A job that pays is reserved with no ceiling and never refused; its usage still counts.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    },
    REFUSAL: {
      title: 'Refusal',
      badge: 'reject', badgeText: 'ledger.Refusal',
      body: '<p>Zero rows inserted. The store reads usage in the same transaction and the ledger names the first pool without room, the provider&rsquo;s total before the namespace&rsquo;s share:</p><p><code>pool &quot;compute&quot; of provider &quot;aws-lambda&quot; has 1000 of 400000 GB-seconds left; this task needs 1800</code></p><p>Dispatch moves to the next ranked provider without spending a retry attempt. When every candidate refuses, the task fails with <code>no provider can run this task</code>. This is how a task admitted on a snapshot that missed another server&rsquo;s charges is caught.</p>'
    },
    RESV: {
      title: 'quota_reservations',
      badge: 'storage', badgeText: 'table',
      body: '<p>Open reservations: <code>execution_id</code>, <code>namespace</code> (<code>&#39;&#39;</code> for the provider&rsquo;s own pools), <code>provider</code>, <code>pool</code>, <code>period</code>, <code>amount</code> in base units, and <code>created_at</code>.</p><p>Counted in the usage snapshot alongside settled usage, so <code>free_quota_percent</code> and the next reservation see a run while it is open. Never delete these rows by hand; each execution&rsquo;s runner settles its own, the proxy settles its blocks, and the reaper drops those with no execution record.</p><p>A proxy block&rsquo;s rows sit under an ID of its own that no execution has.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    RAN: {
      title: 'What Ran?',
      badge: 'decision', badgeText: 'execution runner',
      body: '<p>The execution&rsquo;s runner settles its reservation after it has answered the attempt, and only while the reservation is still held (<code>Ledger.Reserved</code>), so a runner restored after a claim settles once. The cost is the first of these that applies:</p><p><b>Nothing ran</b>: a <code>Submit</code> refused as <code>internal</code>, or one the provider never heard of that was never seen running.<br><b>A result</b>: what it says the run used.<br><b>Never answered</b>: still lost after 24 hours, or a failed <code>Submit</code> or a cancel after which <code>Status</code> cannot be asked and the record never saw a start.<br><b>Otherwise</b>: a run Vagabond cancelled, one the provider forgot after it was seen running, or one whose result could not be read.</p><p>Until then the reservation stands at the declared charge, the over-count the ledger errs toward.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    },
    DROP: {
      title: 'Drop',
      badge: 'process', badgeText: 'ledger.Drop',
      body: '<p>The reservation rows are deleted and nothing is added to <code>quota_usage</code>: the settle statement with no amounts.</p><p>The runner drops the reservation of an execution that never ran; the reaper drops one whose execution was never recorded.</p>'
    },
    BILLED: {
      title: 'Billed Amount?',
      badge: 'decision', badgeText: 'result.Billed',
      body: '<p>A result can carry what the platform billed. When it does, it supersedes the estimate, above the reservation included.</p><p>AWS Lambda reports one when the invocation&rsquo;s <code>REPORT</code> log line carries both <code>Billed Duration</code> and <code>Memory Size</code>. Every other provider settles at the declared shape.</p>'
    },
    BILLEDCHG: {
      title: 'Billed Charge',
      badge: 'process', badgeText: 'platform figure',
      body: '<p>Billed memory &times; billed duration, and billed CPU &times; billed duration, with CPU 0 when the platform reports none. <code>executions</code> pools are charged 1.</p><p>On Lambda the memory is the function&rsquo;s configured size, not the task&rsquo;s declaration, and no CPU is reported, so <code>cpu_seconds</code> pools are charged 0 for that execution. OCI Functions reports the same way: the function&rsquo;s configured memory over the measured invocation, with no CPU.</p>'
    },
    DECLCHG: {
      title: 'Declared Charge',
      badge: 'process', badgeText: 'estimate',
      body: '<p>The declared CPU and memory &times; the duration in the result, rather than its timeout. <code>executions</code> pools are charged 1.</p><p>A task with no timeout reserved 0 on duration meters and is charged its real duration here.</p>'
    },
    RESERVEDCHG: {
      title: 'Charged as Reserved',
      badge: 'process', badgeText: 'never answered',
      body: '<p>The declared CPU and memory &times; the declared timeout (<code>executions.timeout_ms</code>), which is what was reserved. <code>executions</code> pools are charged 1.</p><p>Charged when nothing says what ran: an execution whose <code>Status</code> still fails after 24 hours lost, or a failed <code>Submit</code> or a cancel the provider cannot be asked about, with no start on the record. A failed <code>Submit</code> on AWS Lambda or OCI Functions, where <code>Status</code> is unsupported, is charged this way.</p>'
    },
    SEENCHG: {
      title: 'Time Seen Running',
      badge: 'process', badgeText: 'no result',
      body: '<p>The declared CPU and memory &times; the time from <code>StartedAt</code> to <code>EndedAt</code>, or to now when there is no end; zero when it never started. <code>executions</code> pools are charged 1.</p><p>A run Vagabond cancelled, and a failed <code>Submit</code> the provider reports on, take both times from the provider&rsquo;s <code>Status</code>. One the provider no longer knows, as Cloud Run and Code Engine after their <code>Cancel</code>, is charged from when the runner saw it start to when it ended.</p>'
    },
    SETTLE: {
      title: 'Settle',
      badge: 'process', badgeText: 'ledger.Settle',
      body: '<p>One statement deletes the execution&rsquo;s reservation rows and adds the actual charge to <code>quota_usage</code>, in the periods the reservation was made in. A run that ends after midnight UTC is charged to the day it was reserved in.</p><p>Not checked against the limit: settled usage can pass it, and later tasks are refused. Settling an execution with no reservation rows does nothing, so settling twice charges once.</p><p>The runner retries a failed settle write until the store takes it.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    },
    USAGE: {
      title: 'quota_usage',
      badge: 'storage', badgeText: 'table',
      body: '<p>Settled usage, one row per <code>(namespace, provider, pool, period)</code>, in base units. Settlement upserts it additively.</p><p>Past periods stay in the table and are no longer read; rows for ended periods are safe to prune by hand. In the in-memory store (no <code>store</code> block, or <code>server -dev</code>) usage is empty at every start.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    REAPER: {
      title: 'Reservation Reaper',
      badge: 'background', badgeText: 'every 5 min',
      body: '<p>On <code>vagabond server</code> start, then every 5 minutes, claims reservations created more than 1 hour ago (<code>FOR UPDATE SKIP LOCKED</code>, one serializable transaction) and drops each one with no execution record, charging nothing. A process that died, or a record the store refused, between reserving and recording leaves these.</p><p>A reservation whose execution is recorded is its runner&rsquo;s to settle, and one whose record cannot be read is kept for the next pass. No provider is asked.</p><p>A proxy block has no execution record either. A running server settles or replaces each block within about 5 minutes, and settles every block when it stops, so the reaper finds only what a server left when it died: its last block per deployment, dropped an hour on, its use never charged.</p><p>Logs <code>resolved abandoned quota reservations</code> with a count.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    REFRESH: {
      title: 'Usage Snapshot Refresh',
      badge: 'background', badgeText: 'every 15 s',
      body: '<p>Re-reads settled plus reserved usage for every pool&rsquo;s current period, in one statement over both tables. Read at server start, which fails if the read does (<code>could not read quota usage</code>); every 15 seconds; and before each task a dispatch runs.</p><p>A failed read keeps the previous snapshot; the timer logs a warning, <code>refreshing quota usage</code>. Reserving, settling and reaping do not update it.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    SNAP: {
      title: 'Usage Snapshot',
      badge: 'storage', badgeText: 'in memory',
      body: '<p>The ledger&rsquo;s in-memory copy of settled plus reserved usage, which admission and ranking read instead of the store. <code>job plan</code> uses it as it stands; dispatch refreshes it first.</p><p>A plan can be up to 15 seconds behind other servers&rsquo; charges, or older while the store is unreachable. <code>GET /v1/health</code> reports when it was last read as <code>UsageRefreshed</code>.</p>'
    },
    PROXYREQ: {
      title: 'Service Request',
      badge: 'entry', badgeText: 'proxy',
      body: '<p>A request the proxy is about to send to one ranked provider&rsquo;s ready deployment. Before it goes, that deployment&rsquo;s meter must hold a block with room, so the provider&rsquo;s pools cover it. Each deployment has its own meter on each server, kept from one routes refresh to the next.</p><p>A provider with no pools reserves nothing, and every request passes.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    BLOCK: {
      title: 'Block Held with Room?',
      badge: 'decision', badgeText: 'meter.admit',
      body: '<p>A block has room while the larger share used, of its instance time or of its requests, is below 80%. With room, the request goes on and the block covers it.</p><p>With no block held, or one 80% spent, a new block is reserved first. A provider whose pools refused a block within the last 15s is skipped at once, without asking the store.</p>'
    },
    METER: {
      title: 'Instance-Time Estimate',
      badge: 'process', badgeText: 'proxy/meter.go',
      body: '<p>What the deployment costs, from the requests this server has in flight: enough instances for them at the service&rsquo;s <code>concurrency</code>, never more than <code>max_instances</code>, held at their peak until the deployment goes cold, each counted until the platform&rsquo;s linger has passed after the last request. Once it has, the busy stretch is rounded up to the platform&rsquo;s billing increment, at least its minimum per instance, and the next request counts as a cold start.</p><p>For the <code>containerd</code> and <code>firecracker</code> providers the linger is the pool&rsquo;s <code>idle</code> (default 5m) and the increment 1ms, with no minimum, which follows the agent keeping an instance until it has gone <code>idle</code>.</p><p>Each request sent adds one to the block&rsquo;s requests, whether or not the deployment answers it. A server counts only its own traffic.</p><p class="dg-metric">Metrics: <code>vagabond_proxy_cold_starts_total</code> by provider</p>'
    },
    ROLL: {
      title: 'Reserve a Block',
      badge: 'process', badgeText: 'meter.roll',
      body: '<p>Reserves, under a fresh ID and through the same <code>Ledger.Reserve</code> as a run, a block sized for a minute at full load, the same size admission prices the service at (<code>plugin.ServiceBlock</code>): one minute of instance time for each of <code>max_instances</code>, at the task&rsquo;s declared CPU and memory, and <code>concurrency</code> &times; <code>max_instances</code> requests. A block is never reserved as paid for, so a full pool refuses it whatever the job&rsquo;s <code>max_cost_usd</code>.</p><p>Once the new block is held, the block it replaces is settled. A refusal keeps the block held as it was.</p><p>A block is replaced when a request finds it 80% spent, and by the routes refresh once it is 5 minutes old while the deployment is busy.</p>'
    },
    LEFTOUT: {
      title: 'Provider Left Out',
      badge: 'reject', badgeText: 'refused block',
      body: '<p>The provider&rsquo;s pools, or the namespace&rsquo;s share, had no room for a block. The provider takes none of this deployment&rsquo;s requests on this server for 15s, then a request tries to reserve again.</p><p>The request goes on to the next ranked provider; with none left it is answered 503, <code>No provider can answer for service &lt;name&gt; now.</code></p><p class="dg-metric">Metrics: <code>vagabond_proxy_attempts_total</code> with <code>outcome</code> <code>refused</code></p>'
    },
    SETTLEBLK: {
      title: 'Settle a Block',
      badge: 'process', badgeText: 'meter.settle',
      body: '<p>Replaces the block&rsquo;s reservation with what it covered, through the same <code>Ledger.Settle</code> as a run: the instance time estimated since it was reserved, at the declared CPU and memory, and the requests sent. The charge goes to <code>quota_usage</code> in the period the block was reserved in.</p><p>Settled when a new block replaces it, when the deployment has gone cold, when the deployment is routed no more, and for every block when the proxy stops.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    SWEEP: {
      title: 'Routes Refresh Sweep',
      badge: 'background', badgeText: 'every 2 s',
      body: '<p>The proxy&rsquo;s routes refresh sweeps every meter it holds, so a block is settled even when no request comes: a deployment gone cold has its block settled, and a busy one whose block is 5 minutes old has it replaced. A deployment routed no more has its block settled and its meter dropped.</p><p>A failure is logged as <code>upkeep task failed</code> with <code>task</code> <code>refreshing service routes</code>, and the block stays held for the next sweep.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | Entry point |
| <span class="dg-swatch dg-storage"></span> | Declared budget or stored usage |
| <span class="dg-swatch dg-process"></span> | Processing step |
| <span class="dg-swatch dg-filter"></span> | Admission headroom and quota check |
| <span class="dg-swatch dg-decision"></span> | Decision |
| <span class="dg-swatch dg-reject"></span> | Rejection or refusal |
| <span class="dg-swatch dg-background"></span> | Background service |
