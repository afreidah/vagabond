---
title: "System Architecture"
linkTitle: "Architecture"
description: "Interactive diagram of the CLI, the server's API and internals, the service proxy and deployer, the store, and the providers and agent nodes it dispatches and deploys to, with implementation notes."
weight: 1
---

The components of a Vagabond deployment: the CLI and the server's `/v1` API, the server's internals, the proxy that takes service requests and the deployer that keeps services deployed, the store, the providers it dispatches to, agent nodes included, and the other servers it joins. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  source: [
    'flowchart TD',
    '    CLI([vagabond CLI]):::entry',
    '    CALLER([Service<br>callers]):::entry',
    '    STORE[("Store<br>Postgres / CockroachDB")]:::storage',
    '    JOBPLUGIN[Job plugins<br>gRPC]:::data',
    '    CACHEBKT[(Cache bucket<br>S3)]:::storage',
    '    PEERSRV([Joined<br>servers]):::entry',
    '',
    '    subgraph SRV [vagabond server]',
    '        AUTHN[API authentication<br>tokens, certificates]:::filter',
    '        API[HTTP API<br>/v1]:::process',
    '        JOBS[Job loading<br>jobspec, jobs]:::process',
    '        SCHED{Admission<br>and ranking}:::decision',
    '        DISP[Dispatcher]:::process',
    '        LEDGER[Quota<br>ledger]:::process',
    '        REG[Provider<br>registry]:::process',
    '        UPKEEP[Upkeep<br>loops]:::background',
    '        FOLLOW[Output follow<br>from the store]:::process',
    '        PROXYL[Proxy listener<br>hostnames, tokens]:::filter',
    '        PROXY[Service proxy<br>routes, meters]:::process',
    '        DEPLOYER[Deployer]:::process',
    '        BROKER[Event broker<br>in memory]:::process',
    '        PLUGIN[plugin.Provider]:::filter',
    '        PSERVICE[plugin.Service]:::filter',
    '        CTRDP[containerd<br>provider]:::process',
    '        FCP[firecracker<br>provider]:::process',
    '        NODES[(Connected<br>nodes)]:::storage',
    '        AGENTL[Agent listener<br>mTLS, yamux]:::filter',
    '        PEERL[Peer listener<br>and joining]:::filter',
    '    end',
    '',
    '    subgraph CLOUD [Cloud platforms]',
    '        CLOUDRUN[cloud-run<br>Cloud Run Jobs]:::data',
    '        CLOUDBUILD[cloud-build<br>Cloud Build]:::data',
    '        CLOG[Cloud Logging]:::data',
    '        CODEENGINE[code-engine<br>Code Engine Jobs]:::data',
    '        CEKUBE[Code Engine<br>Kubernetes API]:::data',
    '        LAMBDA[lambda<br>AWS Lambda]:::data',
    '        OCIFN[oci-functions<br>OCI Functions]:::data',
    '    end',
    '',
    '    subgraph AGENTNODE [Agent node]',
    '        AGENT([vagabond agent]):::entry',
    '        CONTAINERD[(containerd)]:::data',
    '        FIRECRACKER[(vagabond-firecracker)]:::data',
    '        INSTANCE[Service instance<br>container or microVM]:::data',
    '    end',
    '',
    '    CLI -->|HTTP/JSON, token| AUTHN',
    '    AUTHN -->|token and its access| API',
    '    API -->|register, run, plan| JOBS',
    '    JOBS -->|Describe, Mutate, Validate| JOBPLUGIN',
    '    JOBS -->|plan| SCHED',
    '    JOBS -->|run, dispatch| DISP',
    '    DISP -->|each task| SCHED',
    '    REG -->|capabilities| SCHED',
    '    LEDGER -->|usage snapshot| SCHED',
    '    DISP -->|reserve, settle| LEDGER',
    '    DISP -->|submit, poll, capture, release| PLUGIN',
    '    API -->|logs follow| FOLLOW',
    '    FOLLOW -->|stored output| STORE',
    '    REG -->|Capabilities| PLUGIN',
    '    UPKEEP -->|refresh| REG',
    '    UPKEEP -->|refresh| LEDGER',
    '    UPKEEP -->|reap, claim| DISP',
    '    UPKEEP -->|collect old runs| STORE',
    '    UPKEEP -->|delete old caches| CACHEBKT',
    '    DISP -->|look a cache up,<br>sign its URLs| CACHEBKT',
    '    UPKEEP -->|deploy pass| DEPLOYER',
    '    STORE -->|"each change this server<br>committed"| BROKER',
    '    BROKER -->|job events: wake| DEPLOYER',
    '    BROKER -->|job events: wake launches| UPKEEP',
    '    BROKER -->|stop events: renew the lease| DISP',
    '    BROKER -->|wake event streams| API',
    '    BROKER <-->|events out and in| PEERL',
    '    DEPLOYER -->|deployable providers| SCHED',
    '    DEPLOYER -->|Deploy, Undeploy| PSERVICE',
    '    CALLER -->|HTTP at a service hostname| PROXYL',
    '    PROXYL -->|routed, caller checked| PROXY',
    '    PROXY -->|rank| SCHED',
    '    PROXY -->|reserve, settle blocks| LEDGER',
    '    PROXY -->|Transport| PSERVICE',
    '',
    '    PLUGIN --> CLOUDRUN',
    '    PLUGIN --> CLOUDBUILD',
    '    PLUGIN --> CODEENGINE',
    '    PLUGIN --> LAMBDA',
    '    PLUGIN --> OCIFN',
    '    PLUGIN --> CTRDP',
    '    PLUGIN --> FCP',
    '    PSERVICE --> CTRDP',
    '    PSERVICE --> FCP',
    '    CLOUDRUN -->|output| CLOG',
    '    CLOUDBUILD -->|output| CLOG',
    '    CODEENGINE -->|exit code, output| CEKUBE',
    '    CTRDP -->|room, reserve| NODES',
    '    FCP -->|room, reserve| NODES',
    '    AGENTL -->|register, remove| NODES',
    '    AGENTL <-->|session the agent dials| AGENT',
    '    PEERL -->|their nodes, room| NODES',
    '    PEERL <-->|"sessions both ways:<br>Watch, Reserve, relays"| PEERSRV',
    '    CTRDP -->|AgentExecutions gRPC,<br>tunnels| AGENT',
    '    FCP -->|AgentExecutions gRPC,<br>tunnels| AGENT',
    '    AGENT -->|containers, images| CONTAINERD',
    '    AGENT -->|microVMs| FIRECRACKER',
    '    AGENT -->|tunnel to its port| INSTANCE',
    '    AGENT -->|restore, save<br>through signed URLs| CACHEBKT',
    '',
    '    JOBS -->|jobs, versions| STORE',
    '    DISP -->|dispatches, executions, output| STORE',
    '    LEDGER -->|usage, reservations| STORE',
    '    DEPLOYER -->|deployments| STORE',
    '    PROXY -->|services, deployments| STORE',
  ].join('\n'),

  info: {
    AUTHN: {
      title: 'API authentication',
      badge: 'filter', badgeText: 'every request',
      body: '<p><code>internal/server/auth.go</code>. With a <code>tls</code> <code>ca</code>, a request without a verified client certificate is a 401. With <code>token</code> blocks, so is one carrying none of the tokens, in <code>X-Vagabond-Token</code> or as a bearer token; its secret is compared as a SHA-256 digest, in constant time, with every token&rsquo;s. <code>/v1/health</code>, <code>/v1/health/live</code> and the <code>/.well-known</code> routes need neither: a health check, Vault and a cloud present none.</p><p>Each route declares the access it needs: any token, read, write or management. A management route is checked before it runs. A read or write route is checked once it knows its namespace, the one the request resolves to or the dispatch&rsquo;s or execution&rsquo;s, so a token outside its namespaces is a 403.</p><p>The token&rsquo;s name goes on with the request: what its handler logs carries <code>token</code>, and a provider disabled through it records the name as <code>By</code>.</p><p><a href="../../docs/api/#authentication">Authentication &rarr;</a></p>'
    },
    CLI: {
      title: 'vagabond CLI',
      badge: 'entry', badgeText: 'client',
      body: '<p>Every command is in <code>internal/cli</code>: <code>job validate</code>, <code>plan</code>, <code>run</code>, <code>register</code>, <code>dispatch</code>, <code>status</code>, <code>stop</code>, <code>inspect</code> and <code>revert</code>; <code>execution list</code>, <code>status</code> and <code>logs</code>; <code>dispatch list</code>, <code>status</code> and <code>cancel</code>; <code>event stream</code>; <code>node status</code>, <code>disable</code>, <code>enable</code> and <code>drain</code>; <code>provider status</code>, <code>disable</code> and <code>enable</code>; <code>system gc</code>; and the <code>server</code> and <code>agent</code> processes. For a service, <code>job register</code> deploys it, <code>job stop</code> has its deployments removed, and <code>job run</code> and <code>job dispatch</code> refuse it.</p><p>Parses and validates a job file locally with <code>jobspec</code> before sending it, and the server runs both again. <code>job validate</code> never contacts the server. Holds no state.</p><p>Calls the server through the <code>api</code> client at <code>-address</code>, then <code>VAGABOND_ADDR</code>, then <code>http://127.0.0.1:4747</code>. Over <code>https://</code> it verifies the server against <code>-tls-ca</code> or the system&rsquo;s roots and presents <code>-tls-cert</code> and <code>-tls-key</code> when given, each defaulting to its <code>VAGABOND_TLS_*</code> variable. Sends <code>-token</code>, then <code>VAGABOND_TOKEN</code>, in <code>X-Vagabond-Token</code> on every request when one is set. <code>job run</code> follows the run to its end, streaming output through the logs route.</p><p><a href="../../docs/cli/">CLI reference &rarr;</a></p>'
    },
    API: {
      title: 'HTTP API (/v1)',
      badge: 'process', badgeText: 'server',
      body: '<p><code>net/http</code> mux in <code>internal/server</code>, on the <code>server</code> block&rsquo;s <code>bind</code> (default <code>127.0.0.1:4747</code>), with TLS when its <code>tls</code> block names a certificate and key. Every request but the health routes and <code>/.well-known/jwks.json</code> passes API authentication first. Routes that read or write jobs take <code>?namespace=</code>; routes addressed by an ID, <code>/v1/nodes</code>, <code>/v1/providers</code> and the health routes ignore it.</p><p><b>Jobs:</b> <code>POST /v1/jobs</code>, <code>GET /v1/jobs</code>, <code>POST /v1/jobs/run</code>, <code>POST /v1/jobs/plan</code>, <code>GET</code> and <code>DELETE /v1/job/{name}</code>, <code>GET /v1/job/{name}/source</code>, <code>POST /v1/job/{name}/dispatch</code>.<br><b>Runs:</b> <code>GET /v1/dispatches</code>, <code>GET</code> and <code>DELETE /v1/dispatch/{id}</code>, <code>GET /v1/executions</code>, <code>GET</code> and <code>DELETE /v1/execution/{id}</code>, <code>GET /v1/execution/{id}/logs</code>.<br><b>Events:</b> <code>GET /v1/event/stream</code>, each change to a job, dispatch, execution or deployment as newline-delimited JSON, read from the store when the broker hears of one, and every 10s in case a notice was lost.<br><b>Fleet:</b> <code>GET /v1/nodes</code>, <code>POST /v1/node/{name}/disable</code>, <code>/enable</code> and <code>/drain</code>, <code>GET /v1/providers</code>, <code>POST /v1/provider/{name}/disable</code> and <code>/enable</code>, <code>POST /v1/system/gc</code>, <code>GET /v1/health</code>, <code>GET /v1/health/live</code>.<br><b>Identity:</b> <code>GET /.well-known/jwks.json</code>, the public signing keys task identities are verified against, and <code>GET /.well-known/openid-configuration</code>, discovery for the <code>oidc_issuer</code>; 404 without one.</p><p><code>POST /v1/jobs/run</code> and <code>POST /v1/job/{name}/dispatch</code> refuse a service with 400. <code>GET /v1/job/{name}</code> answers for a service with its deployments in place of runs. Services&rsquo; own requests go to the proxy listener, not here.</p><p>JSON request bodies are capped at 1 MiB and headers must arrive within 10s. <code>GET /v1/health</code> pings the store with a 5s timeout and answers 503 when it does not answer; <code>GET /v1/health/live</code> always answers 200. On SIGINT or SIGTERM in-flight requests get 10s; running dispatches are left to their leases.</p><p><a href="../../docs/api/">API reference &rarr;</a></p>'
    },
    JOBS: {
      title: 'Job loading (jobspec, jobs)',
      badge: 'process', badgeText: 'parse and load',
      body: '<p><code>jobspec</code> decodes the HCL, substitutes <code>${meta.*}</code> and validates, reporting diagnostics against source lines. An invalid job is a 400 carrying them.</p><p><code>jobs</code> loads a job for <code>run</code>, <code>register</code> and <code>dispatch</code>, and checks dispatch metadata against <code>parameterized</code>. Registered jobs are stored as numbered versions; a file that differs only in formatting adds none. A stopped job cannot be dispatched until it is registered again; a purged one is deleted with its versions, and registering it again starts at version 1. <code>job revert</code> reads an earlier version&rsquo;s source and registers it again as a new version.</p><p>Every job registered, dispatched, run or planned passes the configured job plugins first, through <code>submission</code>. A version keeps the source as sent and the plugins&rsquo; patches beside it, and every launch applies them again after parsing, so launches never wait on a plugin.</p><p>A job file sent to <code>POST /v1/jobs/run</code> is not registered, and its dispatch records <code>JobVersion</code> 0.</p><p><a href="../../docs/job-specification/">Job specification &rarr;</a></p>'
    },
    JOBPLUGIN: {
      title: 'Job plugins',
      badge: 'data', badgeText: 'operator programs',
      body: '<p>gRPC servers an operator runs and declares in <code>job_plugin</code> blocks, called in order over mutual TLS, or in plain text on loopback. Each describes the hooks it takes, <code>mutate</code> and <code>validate</code>, and the operations it wants; the server asks again whenever its connection ends.</p><p><code>Mutate</code> is sent the job&rsquo;s JSON form and answers with an RFC 6902 patch, loaded back as a job file before the next plugin sees it. <code>Validate</code> is sent the final job and answers with violations; every plugin is asked, so a 400 lists every reason. A plugin that gets no usable answer within its <code>timeout</code> fails the submission with a 503, or is skipped with a warning under <code>failure_policy = "ignore"</code>.</p><p><a href="../../docs/job-plugins/">Job plugins &rarr;</a></p>'
    },
    CACHEBKT: {
      title: 'Cache bucket',
      badge: 'storage', badgeText: 'S3-compatible',
      body: '<p>The bucket a <code>cache</code> block in the <code>server</code> block names, reached by <code>internal/cache</code> through <code>minio-go</code>. Each task&rsquo;s cache is one archive, named for its namespace and key.</p><p>At each submission of a task with a <code>cache</code> block to a provider with <code>provider.caches</code>, the dispatcher looks the key up. A saved key is restored and never written again; otherwise the newest cache under the first matching restore key is restored and the key is saved. It signs a <code>GET</code> and a <code>PUT</code> URL for the run, lasting its timeout plus an hour, at most 7 days. The agent restores and saves through them and holds no credentials. Garbage collection deletes everything older than <code>max_age</code>, 7 days by default.</p><p>A bucket that fails at submit leaves the task running without its cache.</p><p><a href="../../docs/job-specification/#cache-block">Cache block &rarr;</a></p>'
    },
    SCHED: {
      title: 'Admission and ranking',
      badge: 'decision', badgeText: 'scheduler',
      body: '<p><code>scheduler.Admit</code> runs 16 checks in 4 tiers (policy, availability, mismatch, capacity) against every provider, each node of a <code>containerd</code> or <code>firecracker</code> provider on its own. Every check runs; the first rejection carries the reason code and the rest ride along.</p><p><code>scheduler.Rank</code> scores each candidate with <code>headroom</code>, any affinities and, under weighted tiers, <code>tier</code>; the score is their mean. Under strict tiers candidates order by tier, then score.</p><p>A pure function over the registry&rsquo;s capability snapshots and the ledger&rsquo;s usage snapshot: no network call, so a plan needs no provider credentials. <code>job plan</code> stops here and reserves nothing; a dispatch admits and ranks each task again when it runs. For a service, the deployer plans where to deploy (<code>Plan.Deployable</code>), the proxy ranks the providers holding a ready deployment, and a pool places each instance on a node with the same two steps.</p><p><a href="../admission/">Admission diagram &rarr;</a></p>'
    },
    DISP: {
      title: 'Dispatcher',
      badge: 'process', badgeText: 'dispatch',
      body: '<p><code>dispatch.Dispatcher</code>. <code>Begin</code> records the dispatch <code>running</code>, leased to this server, and the request returns its ID; the run continues in its own goroutine on a context detached from the request.</p><p>Per task, in declaration order: re-read usage, admit and rank, then for each candidate reserve quota, and room on the node for a node of a <code>containerd</code> provider, record the attempt <code>pending</code> with its node and start an execution runner, which submits, polls <code>Status</code> from 2s backing off to 15s, collects the result and output, settles and releases. The task takes the runner&rsquo;s first answer, and the runner settles and releases after. A refused reservation moves to the next candidate without spending an attempt; an <code>infrastructure</code> failure moves to the next ranked candidate within the task&rsquo;s <code>retry</code> budget. An exit code is an answer and is never rerouted.</p><p>The lease runs 60s and is renewed every 20s until every execution is released, and every write to an execution is checked against it. A dispatch whose lease lapses is claimed by a server, which restores a runner for each execution not yet done.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    },
    LEDGER: {
      title: 'Quota ledger',
      badge: 'process', badgeText: 'ledger',
      body: '<p><code>ledger.Ledger</code> charges each attempt&rsquo;s declared worst case against every pool it meters, in the provider total and the namespace share, before it is submitted. The store decides each reservation in one statement, so two dispatches cannot both take the last room. A refusal skips the provider without spending a retry.</p><p>Each execution&rsquo;s runner replaces the reservation with what the run cost: nothing when nothing ran, what the platform billed when it says, otherwise the declared shape over the time it ran, or over its timeout when it never answered. The reaper drops a reservation over 1h old whose execution was never recorded. Only providers with quota pools reserve anything.</p><p>Holds the usage snapshot admission reads, refreshed every 15s and before each task a dispatch runs.</p><p><a href="../quotas/">Quotas diagram &rarr;</a></p>'
    },
    REG: {
      title: 'Provider registry',
      badge: 'process', badgeText: 'registry',
      body: '<p><code>registry</code> builds every <code>provider</code> block into its plugin, the one package that imports them all: <code>cloud-run</code>, <code>cloud-build</code>, <code>code-engine</code>, <code>lambda</code>, <code>oci-functions</code>, <code>containerd</code>, <code>firecracker</code>, and the <code>fake-container</code>, <code>fake-function</code> and <code>fake-worker</code> test providers, each one row of a table. It holds each one&rsquo;s capability snapshot, health, tags, tier and quota pools. A disabled provider is kept, so a plan can say why it was not used.</p><p><code>Refresh</code> asks every enabled provider for <code>Capabilities</code> in parallel, 30s each, at startup and every minute. One that fails is marked unhealthy and keeps its last snapshot. <code>containerd</code> and <code>firecracker</code> providers are skipped: their capabilities are built from connected nodes on every read.</p><p>Resolves a provider&rsquo;s credential again when the platform rejects it, at most once a minute. Gives each <code>containerd</code> and <code>firecracker</code> provider the placer its service instances start through: admission and ranking over the pool&rsquo;s nodes alone.</p>'
    },
    UPKEEP: {
      title: 'Upkeep loops',
      badge: 'background', badgeText: 'timers',
      body: '<p>Nine loops in <code>internal/server/upkeep.go</code>, started when the server begins serving and stopped at shutdown: capability refresh (1m), usage snapshot refresh (15s), disabled provider read (5s), reservation reaper (5m), dispatch claim (30s), garbage collection (1h), periodic launches (at each launch, 1m at most), the deploy pass (5s) and signing key refresh (10m). With a <code>proxy</code> block the proxy runs one more, its routes refresh (2s).</p><p>Capabilities and usage are read while the server is built; the disabled providers, the signing keys, the claim and the reaper are read or run once before HTTP is served, so their first tick is one interval in. Periodic launches and the deploy pass get their first pass at once, beside serving, and a register or stop on this server runs both again at once. Garbage collection has no startup pass; <code>POST /v1/system/gc</code> runs it on demand. With a <code>cache</code> block it also deletes caches older than the block&rsquo;s <code>max_age</code>. A failure is logged and waits for the next tick.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    FOLLOW: {
      title: 'Output follow from the store',
      badge: 'process', badgeText: 'per request',
      body: '<p><code>GET /v1/execution/{id}/logs</code> sends the execution&rsquo;s stored output from <code>offset</code>, up to <code>max_log_mib</code>, the end of it. With <code>follow=true</code> the record and the store are read again every second and new output sent, flushing every write, until a read made once the record was terminal; at once when the client goes or shutdown begins.</p><p>The output gets there through the dispatcher: the runner holding the execution copies it from the provider into <code>execution_logs</code> while it runs, so any server answers with the same bytes and none opens the provider&rsquo;s stream.</p><p><a href="../live-output/">Live output diagram &rarr;</a></p>'
    },
    CALLER: {
      title: 'Service callers',
      badge: 'entry', badgeText: 'client',
      body: '<p>Anything that sends HTTP to a service: a browser, another program, a load balancer in front. A caller names the service by the request&rsquo;s host, <code>&lt;job&gt;.&lt;namespace&gt;.&lt;domain&gt;</code> with the proxy&rsquo;s <code>domain</code> set, or a hostname the service declares, and reaches the proxy listener at whatever address that name resolves to.</p><p>A service with <code>access = "token"</code>, the default, takes only callers carrying a server API token in <code>X-Vagabond-Token</code>; one with <code>access = "public"</code> takes anyone.</p><p><a href="../../docs/services/">Services &rarr;</a></p>'
    },
    PROXYL: {
      title: 'Proxy listener',
      badge: 'filter', badgeText: 'service requests',
      body: '<p><code>Server.ServeProxy</code>, started beside the API and the agent listener when the <code>server</code> block has a <code>proxy</code> block, on its <code>bind</code> (default <code>0.0.0.0:4750</code>). Its <code>tls</code> block serves HTTPS with that certificate and key, reloaded on SIGHUP, and asks callers for no certificate: a <code>ca</code> there is refused as <code>Unused proxy CA</code>. Without one it serves plain HTTP, for a load balancer in front to end TLS. Without a <code>proxy</code> block nothing listens; services still deploy.</p><p>A host no service answers at is a 404. A token service needs a server API token with read on its namespace, or a management token, in <code>X-Vagabond-Token</code>: none or an unknown one is a 401, one without read there a 403. The header is removed before the request goes on, for public services too; <code>Authorization</code> is left for the service.</p><p>Serves only services: no <code>/v1</code> route is here. Headers must arrive within 10s. The listener stopping on its own stops the server.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    PROXY: {
      title: 'Service proxy',
      badge: 'process', badgeText: 'per request',
      body: '<p><code>proxy.Proxy</code>. Its routes are rebuilt from the store every 2s: each service job not stopped, by its hostnames, with the newest ready deployment on each provider, the providers ranked as a plan ranks them; one the plan rejects, as one without room for another quota block, takes none of its requests. A hostname two services declare goes to the first by namespace, then name.</p><p>Each request is tried on each ranked provider in turn. A provider&rsquo;s meter first holds a quota block for it, a reservation of a minute of every instance and a full load of requests, settled with what was used; a refused block leaves the provider out for 15s. A provider that fails to answer passes a request with no body to the next; one with a body, or whose caller has gone, gets 502, and with no provider left the answer is 503. Once headers arrive the response passes through unchanged, streaming and upgrades included.</p><p>Each server estimates only its own traffic and reaches only the agents connected to it.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    DEPLOYER: {
      title: 'Deployer',
      badge: 'process', badgeText: 'deploy pass',
      body: '<p><code>Server.deploy</code> (<code>internal/server/deploy.go</code>), every 5s, and at once when the broker hears of a register or stop on this server or a joined one. The 5s pass stays, since it also asks providers whether their deployments are ready. Each service job&rsquo;s current version gets a deployment on every provider its plan can deploy to: those admitted, then those rejected only for reasons that may clear. A deployment no longer wanted is marked <code>removing</code>, undeployed and deleted; an older version that is ready keeps serving on its provider until the current one is ready there.</p><p>States are <code>deploying</code>, <code>ready</code>, <code>failed</code> and <code>removing</code>. A deploy the provider refuses fails, as does a deployment not ready within 10 minutes, and a failed one is deployed again after 5 minutes.</p><p>Every change is a store update conditional on the state read, so servers running the pass at once never duplicate a deployment and need no lease.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    BROKER: {
      title: 'Event broker',
      badge: 'process', badgeText: 'in memory',
      body: '<p><code>events.Broker</code> (<code>internal/events/broker.go</code>), held by the store. Once a write that changes a job, dispatch, execution or deployment commits, the store hands its event to the broker, which wakes everything on this server waiting for such an event and sends it to every joined server. An event a joined server sends in wakes this server&rsquo;s waiters but is not sent on again; every server joins every other, so none needs to be.</p><p>Waiters: event streams, the deploy pass and periodic launches on job events, and a held lease on its dispatch&rsquo;s <code>stopping</code> event, which renews it at once so the renewal reports the cancel. A waiter re-reads the store when woken, so a lost or merged wake-up only costs time: each waiter also reads on its own timer.</p><p>A joined server that falls 1024 events behind has its stream ended and dials again.</p><p><a href="../../docs/deployment/#joining">Joining &rarr;</a></p>'
    },
    PSERVICE: {
      title: 'plugin.Service',
      badge: 'filter', badgeText: 'boundary',
      body: '<p>The interface a provider that hosts services implements, found by type assertion: <code>Deploy</code>, <code>Deployment</code>, <code>Undeploy</code> and <code>Transport</code>, each given the service job. <code>Deploy</code> can be repeated with the same ID; <code>Deployment</code> answers <code>deployment.ErrNotFound</code> once the platform holds nothing under it; <code>Transport</code> carries a request to the deployment and must not call the platform until one arrives.</p><p>A provider declares <code>FeatureServices</code>, and how the platform bills instance time in <code>Capabilities.Billing</code>: <code>Linger</code>, <code>Minimum</code> and <code>Increment</code>, which the proxy&rsquo;s estimate reads.</p><p>Only the <code>containerd</code> and <code>firecracker</code> providers implement it.</p><p><a href="../../docs/services/">Services &rarr;</a></p>'
    },
    PLUGIN: {
      title: 'plugin.Provider',
      badge: 'filter', badgeText: 'boundary',
      body: '<p>The interface every provider implements: <code>Name</code>, <code>Capabilities</code>, <code>Submit</code>, <code>Status</code>, <code>Result</code>, <code>Cancel</code>. Optional interfaces are found by type assertion: <code>LogCapturer</code>, <code>Releaser</code>, <code>Live</code>, <code>Nodes</code>, <code>Reserver</code>, <code>Recredentialer</code>, and <code>Service</code> for a provider that hosts services.</p><p>A plugin translates a task into its platform&rsquo;s API and classifies failures as <code>infrastructure</code> (rerouted) or <code>internal</code> (not). It never retries or picks another provider; retries, rerouting, quota, records and leases belong to the control plane.</p><p>depguard keeps cloud SDKs inside <code>internal/providers/</code>, and provider imports out of <code>scheduler</code>, <code>job</code> and <code>quota</code>.</p><p><a href="../../docs/writing-a-provider/">Writing a provider &rarr;</a></p>'
    },
    CTRDP: {
      title: 'containerd provider',
      badge: 'process', badgeText: 'provider',
      body: '<p><code>providers/pool</code> as type <code>containerd</code>: each task runs as a container through containerd on one of the agent nodes started with the <code>-pool</code> its <code>config</code> block names, default the provider&rsquo;s label. <code>LiveCapabilities</code> builds one member per such node, sized by the room it has left, on every plan and dispatch, publishing <code>provider.isolation</code> as <code>container</code>. With no nodes the provider is unhealthy.</p><p>Admission judges each node on its own, and every passing node is a candidate of its own, ordered among equal scores by <code>placement</code>: <code>spread</code> (default) most free memory first, <code>pack</code> least. Dispatch reserves room on the node before recording the execution with its node; a node without room is refused without spending an attempt.</p><p>Every later call goes to the node the record names. While that node is not connected, calls fail as infrastructure and the execution is <code>lost</code>; <code>Release</code> succeeds, and the node releases the workload when it returns.</p><p>Hosts services through <code>plugin.Service</code>: a deployment starts nothing, and a request that finds no instance with room starts one on a node placed the same way, reached through a tunnel on the node&rsquo;s session. A node whose agent runs with <code>-host-network</code> hosts none, since its instances would contend for one port.</p><p><a href="../../docs/containerd/">containerd &rarr;</a></p>'
    },
    FCP: {
      title: 'firecracker provider',
      badge: 'process', badgeText: 'provider',
      body: '<p><code>providers/pool</code> as type <code>firecracker</code>: each task runs in a Firecracker microVM of its own, through vagabond-firecracker on one of the agent nodes started with the <code>-pool</code> its <code>config</code> block names, default the provider&rsquo;s label. <code>LiveCapabilities</code> builds one member per node running vagabond-firecracker, sized by the room it has left after each microVM&rsquo;s overhead, on every plan and dispatch, publishing <code>provider.isolation</code> as <code>vm</code>. With no nodes the provider is unhealthy.</p><p>Admission judges each node on its own, and every passing node is a candidate of its own, ordered among equal scores by <code>placement</code>: <code>spread</code> (default) most free memory first, <code>pack</code> least. Dispatch reserves room on the node before recording the execution with its node; a node without room is refused without spending an attempt.</p><p>Every later call goes to the node the record names. While that node is not connected, calls fail as infrastructure and the execution is <code>lost</code>; <code>Release</code> succeeds, and the node releases the workload when it returns.</p><p>Hosts services through <code>plugin.Service</code> on every node, each microVM having an address of its own: a request that finds no instance with room starts one in a microVM, reached through a tunnel on the node&rsquo;s session.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    NODES: {
      title: 'Connected nodes',
      badge: 'storage', badgeText: 'in memory',
      body: '<p><code>nodes.Conns</code>, shared by the server and every <code>containerd</code> and <code>firecracker</code> provider: each connected node by name, with its last report, its session and a client for its executions, and the room reserved on each. A node&rsquo;s room is counted here once, whatever providers draw on it. Read by <code>GET /v1/nodes</code>.</p><p>A report on a new session replaces and closes the old one. When a session ends, the node is removed. The proxy reads the reports for each deployment&rsquo;s running instances and opens its tunnels on the sessions.</p><p>It also holds the nodes of every joined server, as each last listed them. Room on one of those is reserved by calling the server it is connected to, and its calls and tunnels pass through that server.</p><p>Server memory only. After a restart, agents reconnect with backoff and report again.</p>'
    },
    PEERL: {
      title: 'Peer listener and joining',
      badge: 'filter', badgeText: 'server connections',
      body: '<p><code>Server.ServePeers</code> and <code>Server.Join</code>, in <code>internal/nodes/peers.go</code>, with <code>peer_bind</code> and <code>join</code>. The listener accepts other servers&rsquo; sessions, mutual TLS with <code>peer_tls</code> beyond loopback, and answers <code>Peer.Watch</code>, <code>Reserve</code> and <code>Unreserve</code>. <code>Watch</code> is a stream: this server&rsquo;s nodes with the room free on each, sent again whenever they change, and between them each event this server saves. A stream another server opens naming one of this server&rsquo;s nodes is joined to a stream on that node&rsquo;s agent session.</p><p>Joining dials every <code>join</code> address, looked up again every 10s, and watches each server it reaches. Its nodes join this server&rsquo;s own, and its events go to this server&rsquo;s broker. A server that answers with this server&rsquo;s own name is skipped. A broken stream, or a session whose keepalive fails, forgets that server and its nodes until the next lookup.</p><p><a href="../../docs/deployment/#multiple-servers">Multiple servers &rarr;</a></p>'
    },
    PEERSRV: {
      title: 'Joined servers',
      badge: 'entry', badgeText: 'other servers',
      body: '<p>Other <code>vagabond server</code> processes on the same store, each with its own agents. Each dials this one as this one dials it, so every pair has two sessions; each server calls on the session it dialled.</p><p>Every server lists, places on and proxies to every joined server&rsquo;s nodes. When a server stops, its agents connect to another in their <code>-server</code> list, and its dispatches are claimed once their leases lapse.</p><p><a href="../../docs/deployment/#failover">Failover &rarr;</a></p>'
    },
    AGENTL: {
      title: 'Agent listener',
      badge: 'filter', badgeText: 'agent connections',
      body: '<p><code>Server.ServeAgents</code> runs <code>nodes.Conns.Serve</code>, which accepts on <code>agent_bind</code>, default <code>127.0.0.1:4748</code>. A non-loopback address requires <code>agent_tls</code>: mutual TLS 1.3, agent certificates signed by the configured CA, the handshake within 10s. Over TLS a node registers only under its certificate&rsquo;s common name.</p><p>Each connection is a yamux session carrying gRPC both ways: the agent calls <code>Node.Register</code>, answered with the held workloads the server has no use for, and the server calls <code>AgentExecutions</code> down the same session. The server also opens tunnels on it, raw streams that begin with a preface of their own and the instance&rsquo;s ID, which the agent connects to a service instance; the server takes none from the agent. The session closing is the liveness signal; yamux keepalives run every 30s.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    STORE: {
      title: 'Store (Postgres or CockroachDB)',
      badge: 'storage', badgeText: 'store',
      body: '<p><code>state/postgres</code>: one implementation for Postgres and CockroachDB over <code>pgxpool</code>. Opened, migrated and schema-checked at startup. Connections time out after 5s unless the DSN sets one, and writes run in serializable transactions, except a few single statements such as disabling a provider. A write that changes a job, dispatch, execution or deployment also writes its event in the same transaction.</p><p>Tables: <code>jobs</code> (with whether each is a service), <code>job_versions</code>, <code>periodic_launches</code>, <code>dispatches</code> (with leases, deleted with their executions <code>execution_retention</code> after done), <code>executions</code> (results), <code>execution_logs</code> (each execution&rsquo;s output in 256 KiB chunks, deleted after <code>log_retention</code>), <code>deployments</code> (one version of a service on one provider), <code>quota_usage</code>, <code>quota_reservations</code>, <code>disabled</code> (providers and nodes an operator turned off), <code>signing_keys</code> (the keys task identities are signed with), <code>events</code> and <code>event_head</code> (each change, numbered in commit order, deleted after <code>event_retention</code>). Migrations run under goose&rsquo;s <code>goose_lock</code> row, so servers starting together take turns.</p><p>Under <code>-dev</code>, <code>state/memory</code> and an in-memory ledger store replace it, empty at every start. An unreachable store is answered 503.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    CLOUDRUN: {
      title: 'cloud-run: Cloud Run Jobs',
      badge: 'data', badgeText: 'provider',
      body: '<p><code>providers/gcp/cloudrun</code>, for <code>container</code> tasks. One Job per execution, named <code>vagabond-&lt;execution id&gt;</code>: <code>Submit</code> creates it and calls <code>:run</code>, <code>Status</code> reads the Job&rsquo;s executions, and <code>Cancel</code> and <code>Release</code> delete the Job.</p><p>Stateless: every call derives the Job name from the execution ID, so a server that takes over a dispatch can poll a run it did not submit. Calls the Cloud Run and Cloud Logging REST APIs over HTTP.</p><p><a href="../../docs/providers/cloud-run/">Cloud Run provider &rarr;</a></p>'
    },
    CLOUDBUILD: {
      title: 'cloud-build: Cloud Build',
      badge: 'data', badgeText: 'provider',
      body: '<p><code>providers/gcp/cloudbuild</code>, for <code>container</code> tasks, on the same shared Google client as <code>cloud-run</code>. One build per execution, with one step running the task&rsquo;s image, tagged <code>vagabond-&lt;execution id&gt;</code>: <code>Submit</code> creates it, <code>Status</code> and <code>Result</code> find it by its tag, and <code>Cancel</code> cancels it. Every <code>$</code> in the task&rsquo;s args and env is doubled, so Cloud Build does not read it as its own substitution.</p><p>A build keeps its record and output after it ends, so there is nothing to release. Cloud Build&rsquo;s free build-minutes are separate from Cloud Run&rsquo;s free tier, so a project can use both.</p><p><a href="../../docs/providers/cloud-build/">Cloud Build provider &rarr;</a></p>'
    },
    CLOG: {
      title: 'Cloud Logging',
      badge: 'data', badgeText: 'output',
      body: '<p>Where Cloud Run and Cloud Build output comes from, one entry per line, filtered on the Job name or the build&rsquo;s id. While the run goes, the capture holds <code>entries:tail</code> open with a 5s buffer window and, each time a tail opens and once at the end, lists the entries with <code>entries:list</code>, appending each whose line the stored log lacks. A line that arrives late is stored where it arrives.</p><p>A list stops at 20 pages; at the end, that leaves the output marked truncated.</p><p><a href="../../docs/providers/cloud-run/#output">Cloud Run output &rarr;</a></p>'
    },
    CODEENGINE: {
      title: 'code-engine: Code Engine Jobs',
      badge: 'data', badgeText: 'provider',
      body: '<p><code>providers/ibm</code>, for <code>container</code> tasks. One job run per execution, named <code>vagabond-&lt;execution id&gt;</code>, with the image and settings inline: <code>Submit</code> creates it, <code>Status</code> reads it, and <code>Cancel</code> and <code>Release</code> delete it. A task runs at the smallest vCPU and memory size that holds what it declared.</p><p>Stateless: every call derives the run name from the execution ID. Calls the Code Engine, Kubernetes and IAM REST APIs over HTTP, all with one IAM token, refreshed from the API key.</p><p><a href="../../docs/providers/code-engine/">Code Engine provider &rarr;</a></p>'
    },
    CEKUBE: {
      title: 'Code Engine Kubernetes API',
      badge: 'data', badgeText: 'exit code, output',
      body: '<p>Where a job run&rsquo;s exit code and output come from, since the v2 API reports neither. The run&rsquo;s pod is found by its <code>codeengine.cloud.ibm.com/job-run</code> label in the project&rsquo;s namespace, read once from the kubeconfig.</p><p><code>Result</code> reads the container&rsquo;s exit code while the pod exists; deleting the run removes it and the log. <code>CaptureLogs</code> waits for the container to start, then follows its log from the first line, skipping what the stored log holds, and reads it whole once the run is over when the follow did not see the container exit.</p><p><a href="../../docs/providers/code-engine/#output">Code Engine output &rarr;</a></p>'
    },
    LAMBDA: {
      title: 'lambda: AWS Lambda',
      badge: 'data', badgeText: 'provider',
      body: '<p><code>providers/aws</code>, for <code>function</code> tasks. Invokes a function the operator deployed; Vagabond creates none.</p><p>The invocation is synchronous: the function&rsquo;s reply, carrying the task&rsquo;s exit code and output, comes back from <code>Submit</code> with the log tail, so nothing is polled. The charge settles at the billed duration when the log tail&rsquo;s <code>REPORT</code> line states it, otherwise at the declared shape over the measured invocation.</p><p><code>Status</code>, <code>Result</code> and <code>Cancel</code> are unsupported, so a <code>Submit</code> that fails other than as <code>internal</code> cannot be asked about and is charged as reserved.</p><p><a href="../../docs/providers/lambda/">Lambda provider &rarr;</a></p>'
    },
    OCIFN: {
      title: 'oci-functions: OCI Functions',
      badge: 'data', badgeText: 'provider',
      body: '<p><code>providers/oci</code>, for <code>function</code> tasks. Invokes a function the operator deployed; Vagabond creates none. Every request is signed with the operator&rsquo;s API key.</p><p><code>Submit</code> looks the function up for its invoke endpoint and memory, then invokes it synchronously: the reply carries the task&rsquo;s exit code and output, so nothing is polled. A function that crashes or runs past its timeout fails the task with OCI&rsquo;s error as its output, not the provider. The charge settles at the function&rsquo;s configured memory over the measured invocation.</p><p><code>Status</code>, <code>Result</code> and <code>Cancel</code> are unsupported, so a <code>Submit</code> that fails other than as <code>internal</code> cannot be asked about and is charged as reserved.</p><p><a href="../../docs/providers/oci-functions/">OCI Functions provider &rarr;</a></p>'
    },
    AGENT: {
      title: 'vagabond agent',
      badge: 'entry', badgeText: 'node process',
      body: '<p><code>internal/agent</code>, on a node apart from the server. Reads the node&rsquo;s architecture, CPU and memory (<code>agent/fingerprint</code>), delegates its cgroup, asks each of its executors, containerd and, with <code>-firecracker</code>, vagabond-firecracker, what it is, then dials the server and stays connected, reconnecting with backoff from 1s doubling to 30s.</p><p>Registers the node with its executors and every workload it holds on connecting, after each submit, cancel or release, and every 10s. Checks room itself before starting a workload and refuses one that does not fit with <code>ResourceExhausted</code>. Releases the held workloads the server answers it has no use for.</p><p>On containerd, a workload submitted with a cache has it restored into its directories before it starts, from the node&rsquo;s own copy when it has one, and saved in the background after it exits 0 and is released (<code>agent/cache</code>).</p><p>A workload submitted with a service is an instance: its report carries the deployment it serves, each tunnel the server opens is dialled to its address and port, and once no tunnel has used it for the pool&rsquo;s <code>idle</code> the agent stops it.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    CONTAINERD: {
      title: 'containerd',
      badge: 'data', badgeText: 'runtime',
      body: '<p><code>agent/executor</code> runs each execution as one container in the <code>vagabond</code> namespace with the <code>io.containerd.runc.v2</code> runtime, in cgroup <code>&lt;parent&gt;/&lt;execution id&gt;</code> with its declared CPU and memory as limits, on a network of its own that reaches the internet but not the node or its private networks unless the task sets <code>network.private</code>.</p><p>Start time, timeout and size are container labels, so a restarted agent finds its workloads and re-arms their timeouts. A timeout stops the workload with SIGTERM, then SIGKILL 10s later. Output goes to a log file, which the server reads whole once the workload ends.</p><p>Workloads belong to containerd and keep running while the agent is disconnected. containerd also holds the images and devmapper snapshots of the agent&rsquo;s microVMs, in the <code>vagabond-firecracker</code> namespace.</p>'
    },
    FIRECRACKER: {
      title: 'vagabond-firecracker',
      badge: 'data', badgeText: 'microVMs',
      body: '<p>The daemon the agent starts with <code>-firecracker</code>, reached over ttRPC on a socket only root can open. It runs each workload the agent hands it in a Firecracker microVM of its own, booted from the image&rsquo;s devmapper snapshot, with its own kernel, jail, cgroup and tap behind NAT.</p><p>It keeps every record and watches timeouts itself, so its microVMs outlive both the agent and the daemon, which takes them back when it starts.</p><p><a href="../firecracker/">Firecracker diagram &rarr;</a></p>'
    },
    INSTANCE: {
      title: 'Service instance',
      badge: 'data', badgeText: 'workload',
      body: '<p>A workload the proxy started for a deployment when a request found no instance with room: a container with a network namespace of its own, or a microVM. It is no execution record; the agent reports it with the deployment it serves.</p><p>Requests reach it through tunnels on the agent&rsquo;s session, which the agent dials to the container&rsquo;s address or the guest&rsquo;s on its /30, at the service&rsquo;s <code>port</code>. No port is opened for it on the node.</p><p>The agent stops it once no tunnel has used it for the pool&rsquo;s <code>idle</code>, 5m by default, and the server then has it released.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | What dials the server: the CLI, the agent and services' callers |
| <span class="dg-swatch dg-process"></span> | Server components |
| <span class="dg-swatch dg-decision"></span> | Admission and ranking |
| <span class="dg-swatch dg-filter"></span> | Boundaries: API authentication, the proxy listener, the plugin interfaces and the agent listener |
| <span class="dg-swatch dg-storage"></span> | State: the store and the connected nodes |
| <span class="dg-swatch dg-success"></span> | External platforms, runtimes, job plugins and service instances |
| <span class="dg-swatch dg-background"></span> | Upkeep timers |
