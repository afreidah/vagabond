---
title: "Request-Driven Services"
linkTitle: "Services"
description: "Interactive diagram of a request to a service, from the proxy listener through the host lookup, token check, ranked providers and quota blocks to an instance started on an agent node and reached through a tunnel, and of the deploy pass and routes refresh that build the routing table."
weight: 6
---

How a request reaches a service: the proxy listener, the host lookup and token check, the providers in rank order, the quota block each one needs, and on an agent pool the instance it is sent to, started on a placed node when none has room and reached through a tunnel on the node's session. Below it, the deploy pass that keeps each service deployed and the routes refresh that builds the routing table from the store. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  source: [
    'flowchart TD',
    '    subgraph REQUEST ["Server: proxy listener"]',
    '        CALLER([Caller: HTTP at<br>a service hostname]):::entry --> LISTEN[Proxy listener<br>bind, tls]:::process',
    '        LISTEN --> HOST{Host routed?}:::decision',
    '        HOST -->|no| E404[404: no service<br>answers at the host]:::reject',
    '        HOST -->|yes| ACCESS{"access = token?"}:::decision',
    '        ACCESS -->|yes| TOKEN{Token with read<br>on the namespace?}:::check',
    '        TOKEN -->|no| EAUTH[401 or 403]:::reject',
    '        TOKEN -->|yes| STRIP[Drop X-Vagabond-Token]:::process',
    '        ACCESS -->|public| STRIP',
    '        STRIP --> NEXT{Next ranked<br>provider?}:::decision',
    '        NEXT -->|none left| E503[503: no provider<br>can answer now]:::reject',
    '        NEXT -->|yes| BLOCK{Quota block<br>held or reserved?}:::check',
    '        BLOCK -->|refused| NEXT',
    '        BLOCK -->|yes| SEND[Reverse proxy<br>through the transport]:::process',
    '        SEND -->|failed, no body| NEXT',
    '        SEND -->|failed with a body,<br>or caller gone| E502[502: service<br>failed to answer]:::reject',
    '        SEND -->|headers arrived| RESPONSE([Response passed<br>through]):::success',
    '    end',
    '    subgraph POOL ["Server: pool transport"]',
    '        ROOM{Running instance<br>with room?}:::decision',
    '        ROOM -->|"none, below<br>max_instances"| PLACE[Place: admit and rank<br>the pool nodes]:::process',
    '        PLACE --> SUBMIT[Render secrets and templates,<br>reserve room,<br>Submit with service]:::process',
    '        SUBMIT --> READY{Check passes<br>within 2 min?}:::decision',
    '        READY -->|no| CANCEL[Cancel the instance]:::reject',
    '        READY -->|yes| TUNNEL[Tunnel on the<br>node session]:::process',
    '        ROOM -->|yes| TUNNEL',
    '        NODES[(Node reports:<br>running instances)]:::storage --> ROOM',
    '    end',
    '    subgraph AGENTNODE ["Agent node"]',
    '        AGSUBMIT[Executor starts a<br>container or microVM]:::process --> INSTANCE[Service instance<br>listening on its port]:::success',
    '        AGTUNNEL[Tunnel handler:<br>dial address and port]:::process --> INSTANCE',
    '        IDLE[Idle stop:<br>no tunnel for idle]:::background -->|Cancel| INSTANCE',
    '    end',
    '    subgraph BUILD ["Server: deployments and routes"]',
    '        REGISTER([job register,<br>job stop]):::entry -->|wake| DEPLOYER[Deploy pass<br>every 5 s]:::background',
    '        DEPLOYER -->|Deploy, Undeploy| SVC[plugin.Service]:::check',
    '        DEPLOYER -->|create, change,<br>delete| STORE[(Store: service jobs,<br>deployments)]:::storage',
    '        STORE --> ROUTES[Routes refresh<br>every 2 s]:::background',
    '        LEDGER[(Quota ledger)]:::storage',
    '        ROUTES -->|settle, roll blocks| LEDGER',
    '    end',
    '    ROUTES -->|hosts, ranked targets| HOST',
    '    BLOCK -->|reserve, settle| LEDGER',
    '    SEND --> ROOM',
    '    SVC -->|Transport| SEND',
    '    SUBMIT -->|AgentExecutions.Submit| AGSUBMIT',
    '    TUNNEL -->|"stream: preface,<br>instance ID"| AGTUNNEL',
    '    INSTANCE -->|held with deployment_id| NODES',
  ].join('\n'),
  info: {
    CALLER: {
      title: 'Caller',
      badge: 'entry', badgeText: 'HTTP',
      body: '<p>Anything that sends HTTP to a service. The request names the service by its host: <code>&lt;job&gt;.&lt;namespace&gt;.&lt;domain&gt;</code> when the proxy has a <code>domain</code>, or a hostname the service declares in <code>hostnames</code>. DNS for those names points at the server, or at a load balancer in front of it.</p><p><a href="../../docs/services/#hostnames-and-dns">Hostnames and DNS &rarr;</a></p>'
    },
    LISTEN: {
      title: 'Proxy Listener',
      badge: 'process', badgeText: 'Server.ServeProxy',
      body: '<p>A listener of its own beside the API and the agent listener, started only with a <code>proxy</code> block in the <code>server</code> block, on its <code>bind</code> (default <code>0.0.0.0:4750</code>). With a <code>tls</code> block it serves HTTPS with that certificate and key, reloaded on SIGHUP, and asks callers for no certificate; without one it serves plain HTTP. It has no <code>/v1</code> routes and no API authentication of its own. Headers must arrive within 10s.</p><p>A panic while answering a request is answered 500 <code>internal error</code>. Every request with a routed host runs under a span named <code>proxy &lt;service&gt;.&lt;namespace&gt;</code>.</p><p class="dg-metric">Metrics: <code>vagabond_proxy_requests_total</code> by <code>namespace</code>, <code>service</code>, <code>provider</code>, <code>code</code>; <code>vagabond_proxy_request_seconds</code> by <code>namespace</code>, <code>service</code></p><p class="dg-metric">Logs: info <code>serving</code> with <code>listen_addr</code> and <code>tls</code>; info <code>stopped</code></p><p><a href="../../docs/services/#the-proxy">The proxy &rarr;</a></p>'
    },
    HOST: {
      title: 'Host Routed?',
      badge: 'decision', badgeText: 'proxy.Proxy.ServeHTTP',
      body: '<p>The request&rsquo;s host, in lower case and without its port or a trailing dot, is looked up in the routing table the last routes refresh built. A host two services declare goes to the first by namespace, then name.</p>'
    },
    E404: {
      title: '404',
      badge: 'reject', badgeText: 'unrouted',
      body: '<p><code>No service answers at &lt;host&gt;.</code> No service job registered and not stopped claims the host, or its registered version does not load. Counted in <code>vagabond_proxy_requests_total</code> with empty <code>namespace</code>, <code>service</code> and <code>provider</code>, and with no span.</p>'
    },
    ACCESS: {
      title: 'access = token?',
      badge: 'decision', badgeText: 'service block',
      body: '<p>The <code>access</code> attribute of the service block of the version registered now: <code>token</code>, the default, or <code>public</code>, which takes anyone who can reach the proxy.</p><p><a href="../../docs/services/#access">Access &rarr;</a></p>'
    },
    TOKEN: {
      title: 'Token with Read on the Namespace?',
      badge: 'check', badgeText: 'Server.authorizeService',
      body: '<p>The secret in <code>X-Vagabond-Token</code> is matched against the server&rsquo;s API tokens. A management token, or one with read or more on the service&rsquo;s namespace, passes. Without API tokens configured, no caller holds one, so only public services answer.</p>'
    },
    EAUTH: {
      title: '401 or 403',
      badge: 'reject', badgeText: 'caller refused',
      body: '<p>401 when the request carries no token or one the server does not know; 403 when the token has no read on the service&rsquo;s namespace. Both answer <code>Service &lt;name&gt; takes requests carrying a token with read on namespace &lt;namespace&gt; in X-Vagabond-Token.</code></p>'
    },
    STRIP: {
      title: 'Drop X-Vagabond-Token',
      badge: 'process', badgeText: 'every service',
      body: '<p>The token header is removed for every service, public ones too, so an instance never sees a server token. <code>Authorization</code> is passed through for the service&rsquo;s own authentication.</p><p>The instance sees the host the caller asked for, with <code>X-Forwarded-For</code>, <code>X-Forwarded-Host</code> and <code>X-Forwarded-Proto</code> set.</p>'
    },
    NEXT: {
      title: 'Next Ranked Provider?',
      badge: 'decision', badgeText: 'targets',
      body: '<p>The service&rsquo;s targets, in the order the routes refresh ranked them: each provider holding a ready deployment that a plan for the service admits, a pool once however many of its nodes pass. Each is tried at most once per request.</p><p><a href="../admission/">Admission diagram &rarr;</a></p>'
    },
    E503: {
      title: '503',
      badge: 'reject', badgeText: 'no provider',
      body: '<p><code>No provider can answer for service &lt;name&gt; now.</code> No deployment is ready, the plan admits no provider holding one, every provider&rsquo;s pools refused a block, or every provider failed a request with no body.</p>'
    },
    BLOCK: {
      title: 'Quota Block Held or Reserved?',
      badge: 'check', badgeText: 'meter.admit',
      body: '<p>Each deployment has a meter on each server. The request goes on when the meter holds a block, a reservation in the provider&rsquo;s pools, with less than 80% of it spent. Otherwise a new block is reserved first: a minute of instance time for each of <code>max_instances</code> and <code>concurrency</code> &times; <code>max_instances</code> requests (<code>plugin.ServiceBlock</code>), never as paid for, and the block it replaces is settled.</p><p>A refused block leaves the provider out of this deployment&rsquo;s requests on this server for 15s, and the request goes to the next provider. A provider with no pools reserves nothing.</p><p class="dg-metric">Metrics: <code>vagabond_proxy_attempts_total</code> with <code>outcome</code> <code>refused</code></p><p><a href="../quotas/">Quotas diagram &rarr;</a></p>'
    },
    SEND: {
      title: 'Reverse Proxy through the Transport',
      badge: 'process', badgeText: 'httputil.ReverseProxy',
      body: '<p>The request goes through the transport the provider built for the deployment (<code>plugin.Service.Transport</code>), with its URL host set to the deployment ID. The meter counts it from sending until the response body closes, which is what the instance-time estimate reads; a request that finds the deployment cold counts a cold start.</p><p>A failure is one before any response headers: no instance could start, or the connection failed. It is passed to the next provider when the request has no body.</p><p class="dg-metric">Metrics: <code>vagabond_proxy_attempts_total</code> by <code>provider</code>, <code>outcome</code> <code>answered</code> or <code>failed</code>; <code>vagabond_proxy_cold_starts_total</code> by <code>provider</code></p><p class="dg-metric">Logs: warn <code>a provider failed to answer for a service</code> with <code>namespace</code>, <code>service</code>, <code>provider</code> and <code>error</code></p>'
    },
    E502: {
      title: '502',
      badge: 'reject', badgeText: 'not retried',
      body: '<p><code>Service &lt;name&gt; failed to answer.</code> The attempt failed and the request has a body, which cannot be sent again, or the caller has gone. The next provider is not tried.</p><p><a href="../../docs/services/#responses-from-the-proxy">Responses from the proxy &rarr;</a></p>'
    },
    RESPONSE: {
      title: 'Response Passed Through',
      badge: 'success', badgeText: 'answered',
      body: '<p>Once the instance&rsquo;s headers arrive, the response passes through unchanged, streamed responses and upgraded connections included. A failure after that point ends the response; no other provider is tried.</p>'
    },
    ROOM: {
      title: 'Running Instance with Room?',
      badge: 'decision', badgeText: 'pool router',
      body: '<p>The pool&rsquo;s transport (<code>internal/providers/pool/service.go</code>) finds the deployment&rsquo;s running instances in its connected nodes&rsquo; reports, with any it started that no report shows yet. The request takes a place on the least busy one if that one answers fewer of its requests than the service&rsquo;s <code>concurrency</code>, and holds it until the response body closes.</p><p>With none that has room and fewer than <code>max_instances</code> running, the first request starts an instance and later ones wait for the same start. At <code>max_instances</code>, the least busy instance takes the request beyond its concurrency.</p><p>Each server sees only the nodes connected to it.</p><p><a href="../../docs/services/#instances-on-agent-pools">Instances on agent pools &rarr;</a></p>'
    },
    PLACE: {
      title: 'Place the Instance',
      badge: 'process', badgeText: 'registry placer',
      body: '<p>The registry&rsquo;s placer runs admission and ranking over the pool&rsquo;s nodes alone, as dispatch places a task: room, disabled and drained nodes, the job&rsquo;s constraints and affinities, and a node whose executor does not serve, all apply. The nodes that pass are tried in rank order.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    SUBMIT: {
      title: 'Render, Reserve Room, Submit with Service',
      badge: 'process', badgeText: 'router.submit',
      body: '<p>The instance gets a fresh ID, and its task&rsquo;s templates render for it through the function the proxy passed to <code>Transport</code> (<code>plugin.Render</code>): with a <code>vault</code> block, the server logs in to Vault as an identity signed for the instance&rsquo;s ID, fetches the secret blocks, renders the templates, and revokes the token unless a read took out a lease, then signs a token naming the instance for each <code>identity</code> block handed over. A render that fails ends the start before any room is taken.</p><p>The instance then takes room on the first node in rank order that has it; <code>plugin.ErrNoRoom</code> moves it to the next node. It is submitted with what was rendered and with <code>service</code>: the deployment ID, the service&rsquo;s <code>port</code>, and the pool&rsquo;s <code>idle</code>. A node that refuses the <code>Submit</code> ends the start, its error scrubbed of the rendered values.</p><p>The start runs apart from the request that began it, so a caller giving up does not stop it.</p><p>With no node left: <code>pool &lt;pool&gt; has no node for an instance: ...</code></p>'
    },
    READY: {
      title: 'Check Passes within 2 Minutes?',
      badge: 'decision', badgeText: 'router.ready',
      body: '<p>Every 250ms through a tunnel: a <code>GET</code> of the service&rsquo;s <code>check</code> path answered below 400, or with no check path, a connection to its port. An instance that ends first has failed: <code>instance &lt;id&gt; on node &lt;node&gt; ended &lt;state&gt; before it answered: ...</code>. One still not passing after 2 minutes: <code>instance &lt;id&gt; on node &lt;node&gt; did not answer within 2m0s: ...</code>.</p>'
    },
    CANCEL: {
      title: 'Cancel the Instance',
      badge: 'reject', badgeText: 'start failed',
      body: '<p>An instance that never passed its check is cancelled on its node, so it holds no room while it idles. The requests waiting for the start go to a busy instance if there is one; otherwise their attempts fail, and each goes on to the next provider or gets 502.</p>'
    },
    TUNNEL: {
      title: 'Tunnel on the Node Session',
      badge: 'process', badgeText: 'Session.Tunnel',
      body: '<p>A yamux stream on the session the instance&rsquo;s node dialled. It starts with the preface <code>VGT1</code> and the instance&rsquo;s ID, and is usable once the agent answers that it connected; otherwise the agent&rsquo;s reason is the error. HTTP then runs over it unchanged.</p><p>Each instance has a connection pool whose connections are tunnels; idle ones close after half the pool&rsquo;s <code>idle</code>, so a kept-alive connection never keeps an instance from stopping.</p>'
    },
    NODES: {
      title: 'Node Reports',
      badge: 'storage', badgeText: 'nodes.Conns',
      body: '<p>Each connected node&rsquo;s last report: every workload it holds, with whether it still runs and, for an instance, the <code>deployment_id</code> it serves. The reports are the only record of instances, so any server the nodes report to, or one joined to it, can route to them; a joined server&rsquo;s tunnels pass through the server the node is connected to.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    AGSUBMIT: {
      title: 'Executor Starts the Instance',
      badge: 'process', badgeText: 'agent',
      body: '<p>The agent starts the workload as any other, on containerd or vagabond-firecracker, and records it as an instance of the deployment. A container needs a network of its own, so an agent run with <code>-host-network</code> does not serve and is never placed an instance; a microVM always has one.</p><p><a href="../agents/">Agents diagram &rarr;</a></p>'
    },
    AGTUNNEL: {
      title: 'Tunnel Handler',
      badge: 'process', badgeText: 'instances.connect',
      body: '<p>The agent asks the executor holding the instance for its address, the container&rsquo;s or the guest&rsquo;s on its /30, dials it at the service&rsquo;s port within 5s, answers the server whether it could, and then copies bytes both ways. No port is opened for the instance on the node.</p><p>Refusals: <code>no instance &lt;id&gt; on this node</code>, or <code>workload &lt;id&gt; shares the node&rsquo;s network and has no address of its own</code>.</p>'
    },
    INSTANCE: {
      title: 'Service Instance',
      badge: 'success', badgeText: 'container or microVM',
      body: '<p>The service&rsquo;s task, listening on its <code>port</code>. It has no execution record; the agent reports it with its <code>deployment_id</code>. Once its deployment is gone or <code>removing</code>, the answer to the node&rsquo;s next report has it cancelled, and once stopped, released.</p>'
    },
    IDLE: {
      title: 'Idle Stop',
      badge: 'background', badgeText: 'agent, before each report',
      body: '<p><code>Agent.stopIdle</code> stops an instance with no tunnel open once the pool&rsquo;s <code>idle</code> (default 5m) has passed since its last tunnel closed, or since it started. The next report shows it stopped, and the server has it released. It runs only while the agent is connected.</p><p class="dg-metric">Logs: info <code>stopped an idle service instance</code>; warn <code>stopping an idle service instance failed</code></p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    REGISTER: {
      title: 'job register, job stop',
      badge: 'entry', badgeText: 'CLI and API',
      body: '<p>Registering a job whose task has a <code>service</code> block deploys it; stopping it removes its deployments. Either wakes the deploy pass on the server that took it. A service has no runs: <code>job run</code> refuses it with <code>job &lt;name&gt; is a service; deploy it with vagabond job register</code>, and a dispatch with <code>job &lt;name&gt; is a service, deployed while it is registered; it has no runs to dispatch</code>.</p><p><a href="../../docs/services/#deploying">Deploying &rarr;</a></p>'
    },
    DEPLOYER: {
      title: 'Deploy Pass',
      badge: 'background', badgeText: 'every 5 s',
      body: '<p><code>Server.deploy</code> (<code>internal/server/deploy.go</code>) on every server. Each service job&rsquo;s current version is planned as a run is, and gets a deployment on every provider in <code>Plan.Deployable</code>: those admitted, then those rejected only for reasons that may clear, such as spent quota. A deployment moves from <code>deploying</code> to <code>ready</code> or <code>failed</code>; a failed one is deployed again after 5 minutes. One no longer wanted is marked <code>removing</code>, undeployed and deleted, and an older version that is ready serves until the current one is ready on the same provider.</p><p>On an agent pool, <code>Deploy</code> only checks the task translates, and the deployment is ready at once.</p><p class="dg-metric">Logs: info <code>deploying service</code>; info <code>service deployment ready</code>; warn <code>service deployment failed</code>; info <code>removed service deployment</code></p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    SVC: {
      title: 'plugin.Service',
      badge: 'check', badgeText: 'provider interface',
      body: '<p>What a provider that hosts services implements: <code>Deploy</code>, <code>Deployment</code>, <code>Undeploy</code> and <code>Transport</code>. Only the <code>containerd</code> and <code>firecracker</code> providers implement it; a provider without <code>FeatureServices</code> is rejected with <code>service-unsupported</code>.</p><p>The pool keeps nothing for a deployment: <code>Deployment</code> always answers not found, <code>Undeploy</code> removes nothing, and <code>Transport</code> is the router that starts instances as requests need them.</p><p><a href="../../docs/writing-a-provider/">Writing a provider &rarr;</a></p>'
    },
    STORE: {
      title: 'Store',
      badge: 'storage', badgeText: 'Postgres',
      body: '<p>The <code>jobs</code> rows with <code>service</code> set, read through <code>ListServiceJobs</code>, and the <code>deployments</code> table: one row per version of a service on one provider, with its state. Both the deploy pass and the routes refresh read them in full.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    ROUTES: {
      title: 'Routes Refresh',
      badge: 'background', badgeText: 'every 2 s',
      body: '<p><code>Proxy.Refresh</code> (<code>internal/proxy/routes.go</code>) builds the routing table: each service by its hostnames, with the newest ready deployment on each provider, ranked as a plan ranks providers for the version registered now. A provider the plan rejects, as one turned off or without room for another block, takes none of the service&rsquo;s requests. A deployment keeps its transport and meter from one refresh to the next.</p><p>It also sweeps every meter: a deployment gone cold has its block settled, a busy one has a block 5 minutes old replaced, and one routed no more has its block settled.</p><p class="dg-metric">Logs: warn <code>upkeep task failed</code> with <code>task</code> <code>refreshing service routes</code></p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    LEDGER: {
      title: 'Quota Ledger',
      badge: 'storage', badgeText: 'quota_reservations, quota_usage',
      body: '<p>Blocks are reservations like a run&rsquo;s, under IDs of their own, and are settled with the instance time estimated and the requests sent, on the same meters, <code>requests</code> among them. A block left by a server that died is dropped by the reaper an hour on.</p><p><a href="../quotas/">Quotas diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | Entry point: a caller, a register or stop |
| <span class="dg-swatch dg-process"></span> | Processing step |
| <span class="dg-swatch dg-decision"></span> | Decision / branch |
| <span class="dg-swatch dg-filter"></span> | Check: caller, quota block, provider interface |
| <span class="dg-swatch dg-storage"></span> | State: store, quota ledger, node reports |
| <span class="dg-swatch dg-success"></span> | Instance, response |
| <span class="dg-swatch dg-background"></span> | Loops: deploy pass, routes refresh, idle stop |
| <span class="dg-swatch dg-reject"></span> | Answer from the proxy, failed start |
