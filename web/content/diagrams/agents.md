---
title: "Agents and Pools"
linkTitle: "Agents and Pools"
description: "Interactive diagram of an agent node from startup to running workloads, as containers or in microVMs, the containerd and firecracker providers that admit, place and track work on it, and the service instances it serves through tunnels."
weight: 5
---

How an agent node joins a pool and runs workloads: startup and capacity, the connection to the server, live pool membership and per-node admission, ranking and the room reserved on a node, the `AgentExecutions` calls down to the executor holding each workload, containerd or vagabond-firecracker, what happens when a node drops, and the workloads the server tells a node to release or cancel. A service's instances start the same way when a request finds none with room, are reached through tunnels on the session, and are stopped by the agent once idle. **Hover over any component** for implementation details.

{{< diagram >}}

<script>
window.vagabondDiagram = {
  source: [
    'flowchart TD',
    '    subgraph STARTUP ["Node: agent startup"]',
    '        AGENT([vagabond agent]):::entry --> FP[Fingerprint:<br>arch, CPU, memory]:::process',
    '        FP --> CGROUP{"-cgroup-parent<br>set?"}:::decision',
    '        CGROUP -->|no| DELEGATE[Delegate own cgroup:<br>leaf + controllers]:::process',
    '        CGROUP -->|yes| CTRD',
    '        DELEGATE --> CTRD[containerd: log dir,<br>Recover timeouts]:::process',
    '        CTRD --> FCSTART["-firecracker: start<br>vagabond-firecracker"]:::process',
    '        FCSTART --> INFO[Each executor Info:<br>name, overhead, serves]:::process',
    '        INFO --> DIAL[Dial the server:<br>mTLS + yamux]:::process',
    '        DIAL --> REPORT[Node.Register:<br>workload report]:::background',
    '    end',
    '',
    '    subgraph WORKLOADS ["Node: workloads"]',
    '        EXECEP[AgentExecutions<br>endpoint]:::process',
    '        EXECEP -->|Submit| ROUTER{Executor the<br>workload names?}:::filter',
    '        ROUTER -->|none on the node| NOEXEC[FailedPrecondition]:::reject',
    '        ROUTER -->|its executor| FITS{"Fits the node room,<br>overhead included?"}:::filter',
    '        FITS -->|no| REXH[ResourceExhausted]:::reject',
    '        FITS -->|containerd| CEXEC',
    '        FITS -->|firecracker| FEXEC',
    '        EXECEP -->|"Status, Result,<br>Cancel, Release"| HOLDING[Each executor in turn:<br>the one holding it]:::process',
    '        HOLDING --> CEXEC[containerd<br>executor]:::process',
    '        HOLDING --> FEXEC[firecracker<br>executor]:::process',
    '        EXECEP -->|StreamLogs| STREAMLOGS["StreamLogs: from the<br>executor holding it"]:::process',
    '        EXECEP -->|changed| REPORT',
    '        CEXEC --> TIMEOUT[Timeout<br>watcher]:::background',
    '        CEXEC --> WORKLOAD[Workload container:<br>vagabond namespace]:::success',
    '        TIMEOUT -->|SIGTERM, SIGKILL| WORKLOAD',
    '        WORKLOAD -->|stdout, stderr| LOGFILE[("Log file:<br>data-dir/logs")]:::storage',
    '        FEXEC -->|"devmapper snapshot,<br>executor protocol"| DAEMON[vagabond-firecracker]:::process',
    '        DAEMON --> MICROVM[Workload microVM:<br>jail, cgroup, tap]:::success',
    '        STREAMLOGS --> LOGFILE',
    '        STREAMLOGS -->|ReadLogs| DAEMON',
    '        EXECEP -->|"Submit with<br>a service"| INSTANCES[(Service instances:<br>deployment, port, idle)]:::storage',
    '        TUNNELH[Tunnel handler:<br>dial address and port]:::process',
    '        INSTANCES --> TUNNELH',
    '        TUNNELH -->|container address| WORKLOAD',
    '        TUNNELH -->|guest address| MICROVM',
    '        IDLESTOP[Idle stop:<br>no tunnel for idle]:::background',
    '        INSTANCES --> IDLESTOP',
    '        IDLESTOP -->|Cancel| HOLDING',
    '    end',
    '',
    '    subgraph SERVERSIDE [Server]',
    '        LISTEN[Agent listener:<br>agent_bind]:::process --> NODEEP{"Node.Register:<br>name = cert CN?"}:::filter',
    '        NODEEP -->|no| PERMDENIED[PermissionDenied]:::reject',
    '        NODEEP -->|yes| CONNS[(nodes.Conns:<br>nodes and their room)]:::storage',
    '        NODEEP -->|yes, answer| ANSWER["release[]: workloads nothing needs<br>cancel[]: past a drain deadline,<br>instances no deployment wants"]:::process',
    '        PEERS[Joined servers:<br>their nodes on each change]:::background -->|their nodes| CONNS',
    '        CONNS -->|"Reserve, calls and tunnels<br>for their nodes"| PEERS',
    '        CONNS --> NODESTATUS["node status<br>GET /v1/nodes"]:::process',
    '        CONNS --> POOLCAPS[containerd and firecracker<br>providers: a member per node]:::process',
    '        DISPATCH([Dispatch]):::entry --> ADMIT{Admission<br>per node}:::filter',
    '        POOLCAPS --> ADMIT',
    '        ADMIT -->|each passing node| PLACE[Ranked candidates:<br>labels, then placement]:::process',
    '        PLACE -->|in rank order| RESERVE{"Room on<br>the node?"}:::filter',
    '        CONNS -->|Reserve| RESERVE',
    '        RESERVE -->|"ErrNoRoom:<br>next candidate"| PLACE',
    '        RESERVE -->|"held: recorded<br>with its node"| RECORD[("Execution record:<br>node")]:::storage',
    '        ANSWER -->|Get each| RECORD',
    '        DISABLED[(Disabled nodes:<br>store, every 5s)]:::storage -->|node-disabled| ADMIT',
    '        DISABLED -->|drain deadline| ANSWER',
    '        DISPATCH -->|"Status, Result,<br>Cancel, Release"| POOLEXEC[Node executions:<br>the node on the record]:::process',
    '        RECORD -->|node| POOLEXEC',
    '        POOLEXEC --> GRACE{Node<br>connected?}:::decision',
    '        GRACE -->|no| LOST[lost until the node<br>returns, or 24 h]:::reject',
    '        DEPLOYS[(Deployments:<br>store)]:::storage -->|live or removing| ANSWER',
    '        PROXY([Proxy request]):::entry --> INSTROOM{"Running instance<br>with room?"}:::decision',
    '        CONNS -->|instances the<br>reports show| INSTROOM',
    '        INSTROOM -->|"none, below<br>max_instances: place"| ADMIT',
    '        INSTROOM -->|yes| TUNNEL[Tunnel on the<br>node session]:::process',
    '    end',
    '',
    '    DIAL -->|one TCP connection| LISTEN',
    '    REPORT -->|Node.Register| NODEEP',
    '    ANSWER -->|"answer: release[], cancel[]"| REPORT',
    '    REPORT -->|release or cancel each| EXECEP',
    '    RESERVE -->|AgentExecutions.Submit| EXECEP',
    '    REXH -->|"infrastructure:<br>reroute if allowed"| PLACE',
    '    GRACE -->|connected| EXECEP',
    '    TUNNEL -->|"stream: preface,<br>instance ID"| TUNNELH',
    '    INSTANCES -->|deployment_id on held| REPORT',
  ].join('\n'),

  info: {
    AGENT: {
      title: 'vagabond agent',
      badge: 'entry', badgeText: 'entry point',
      body: '<p>Runs on a node the operator owns, apart from the server (<code>internal/cli/agent.go</code>). Flags: <code>-server</code>, a comma-separated list of servers (default <code>127.0.0.1:4748</code>), <code>-pool</code> (default <code>default</code>), <code>-name</code>, repeatable <code>-label key=value</code>, <code>-cpu</code>, <code>-memory</code>, <code>-containerd</code>, <code>-firecracker</code>, <code>-data-dir</code>, <code>-cgroup-parent</code>, <code>-host-network</code>, <code>-container-pool</code>, <code>-dns</code>, <code>-cni-path</code>, <code>-cap-add</code>, <code>-no-userns</code>, <code>-read-only-root</code>, <code>-log-level</code>, <code>-log-json</code>, <code>-telemetry-bind</code>, <code>-pprof</code>, <code>-trace-endpoint</code>, <code>-trace-sample-rate</code>.</p><p>With <code>-firecracker</code> the node runs workloads in microVMs as well as containers, through vagabond-firecracker on that socket.</p><p>With <code>-tls-ca</code>, <code>-tls-cert</code> and <code>-tls-key</code> (all three or none) the node name is the certificate&rsquo;s common name, and a <code>-name</code> that differs is refused. Without TLS the name defaults to the hostname.</p><p>Every step up to dialling exits with status 1 on failure, before the node registers. A server that cannot be reached is not a startup failure.</p><p><a href="../../docs/agent/#flags">Agent flags &rarr;</a></p>'
    },
    FP: {
      title: 'Fingerprint the Node',
      badge: 'process', badgeText: 'capacity',
      body: '<p><code>fingerprint.Take</code> reads the host: architecture is the binary&rsquo;s <code>GOARCH</code>, CPU is the CPUs available &times; 1000 millicores, memory is <code>MemTotal</code> from <code>/proc/meminfo</code> in MiB.</p><p>The agent&rsquo;s cgroup is the <code>0::</code> line of <code>/proc/self/cgroup</code>; no such line is a cgroup v1 host and a startup error. <code>cpu.max</code> (quota &times; 1000 / period) and <code>memory.max</code> are read from that cgroup and every ancestor to the root, tightest wins; <code>max</code> or a missing file is no limit.</p><p>Each dimension is the smallest of the host, the cgroup chain and the <code>-cpu</code> / <code>-memory</code> caps (0 is no cap). Read once at startup; a changed limit takes a restart.</p><p><a href="../../docs/agent/#capacity">Capacity &rarr;</a></p>'
    },
    CGROUP: {
      title: '-cgroup-parent Set?',
      badge: 'decision', badgeText: 'cgroup parent',
      body: '<p>Workloads are created under one parent cgroup, so the kernel holds their sum to its limits as well as each to its own.</p><p><b>Set</b>: workloads go under the operator&rsquo;s parent. The agent neither checks nor prepares it and skips delegation; runc enables controllers along the path as it creates each workload. A parent that holds processes fails the first <code>Submit</code> with <code>creating the task</code>.</p><p><b>Unset</b>: the agent delegates its own cgroup. Capacity is read from the agent&rsquo;s own cgroup chain either way.</p>'
    },
    DELEGATE: {
      title: 'Delegate Own cgroup',
      badge: 'process', badgeText: 'cgroup v2',
      body: '<p><code>agent.Delegate</code>. cgroup v2 lets a group hold processes or hand controllers to children, not both, so the agent:</p><p>1. uses the parent when its cgroup already ends in <code>/agent</code> (restarted inside its own leaf)<br>2. refuses the root <code>/</code> (a container without <code>--cgroupns=host</code>)<br>3. creates <code>&lt;cgroup&gt;/agent</code> and moves its own PID into it<br>4. enables <code>cpu</code> and <code>memory</code> in each ancestor&rsquo;s <code>cgroup.subtree_control</code> down to <code>&lt;cgroup&gt;</code>&rsquo;s parent; runc enables them in <code>&lt;cgroup&gt;</code> itself when it creates a workload</p><p>Any refusal is <code>cannot manage cgroups under &lt;path&gt;</code>, naming the fixes: <code>Delegate=yes</code> under systemd, or a writable <code>/sys/fs/cgroup</code> with <code>--cgroupns=host</code>.</p><p><a href="../../docs/agent/#cgroup-delegation">Cgroup delegation &rarr;</a></p>'
    },
    CTRD: {
      title: 'containerd: Log Directory, Recover',
      badge: 'process', badgeText: 'executor',
      body: '<p><code>executor.New</code> connects to containerd on <code>-containerd</code> (default <code>/run/containerd/containerd.sock</code>) in the <code>vagabond</code> namespace and creates <code>&lt;data-dir&gt;/logs</code>, mode <code>0750</code> (default data dir <code>/var/lib/vagabond</code>).</p><p><code>Recover</code> lists every container in the namespace and re-arms each timeout from its <code>vagabond.timeout</code> and <code>vagabond.started</code> labels; one already past its deadline is stopped at once. Workloads belong to containerd, so they outlive an agent restart.</p><p>With <code>-firecracker</code>, <code>executor.NewFirecracker</code> connects to containerd again for the <code>vagabond-firecracker</code> namespace, where its images&rsquo; snapshots live. The agent then logs <code>node</code> with its name, pool, cpu, memory and cgroup parent.</p>'
    },
    FCSTART: {
      title: 'Start vagabond-firecracker',
      badge: 'process', badgeText: 'agent child',
      body: '<p>With <code>-firecracker</code>, the agent starts <code>vagabond-firecracker</code> from its own image as a child, its socket, records and jails under <code>&lt;data-dir&gt;/firecracker</code>, its log on the agent&rsquo;s stderr, and waits up to 30 s for it to serve. <code>-firecracker-uid</code> and <code>-firecracker-gid</code> (default 990) are Firecracker&rsquo;s user; <code>-firecracker-uplink</code> defaults to the default route&rsquo;s interface.</p><p>The agent exits when the daemon does, and sends it <code>SIGTERM</code> when it stops; the kernel does if the agent dies outright. MicroVMs outlive both. Without the flag this step is skipped.</p><p><a href="../../docs/firecracker/#deployment">Deployment &rarr;</a></p>'
    },
    INFO: {
      title: 'Each Executor&rsquo;s Info',
      badge: 'process', badgeText: 'executors',
      body: '<p><code>agent.New</code> asks every executor what it is: containerd answers once it gives its version; the firecracker executor once containerd&rsquo;s introspection shows the devmapper snapshotter loaded, and vagabond-firecracker answers <code>Info</code>. One that does not answer, or two under one name, stop the agent before it registers.</p><p>Each answers with its name and its overhead, what each of its workloads takes of the node beyond what it declared: none for containerd; for a microVM, <code>--vmm-overhead</code> of memory and 4 MiB per GiB of its memory for page tables. These are the <code>executors</code> the node registers.</p><p>Each also says whether it <code>serves</code>, its workloads having an address of their own that a service&rsquo;s instance can be reached at: containerd unless the agent runs with <code>-host-network</code>, where instances would contend for the node&rsquo;s ports; vagabond-firecracker always. A node whose executor does not serve takes no service instances.</p><p><a href="../../docs/agent/#startup-sequence">Startup sequence &rarr;</a></p>'
    },
    DIAL: {
      title: 'Dial the Server',
      badge: 'process', badgeText: 'connection',
      body: '<p><code>agentrpc.Dial</code> opens one TCP connection to a <code>-server</code> address, completes the TLS handshake up front (a certificate problem is a failed dial), and runs yamux over it, all within 10 s. Each side serves gRPC on the streams the other opens, so the server calls the agent without the agent listening on anything. The agent verifies the server against <code>-tls-ca</code> for <code>-tls-server-name</code>, else the host of the address it dialled.</p><p>With several addresses, each attempt tries them in turn, starting with the last that answered, and connects to the first that does; it logs <code>connected</code> with <code>connected_to</code>. Only when none answers is the attempt a failure.</p><p><code>Agent.Run</code> dials again whenever the session drops or cannot be made: 1 s, doubling to 30 s, reset to 1 s after a session that registered and later dropped. Logs <code>connecting to the server failed</code> with <code>retry_in</code>, or <code>lost the server</code>.</p><p>The same session carries the server&rsquo;s tunnels to service instances, raw streams the agent tells from gRPC by their first bytes. The connection closing is the only liveness signal; yamux keepalives (30 s) detect a dead peer.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    REPORT: {
      title: 'Node.Register: Workload Report',
      badge: 'background', badgeText: 'agent loop',
      body: '<p>Sends <code>name</code>, <code>pool</code>, <code>labels</code>, <code>architecture</code>, <code>capacity</code>, <code>version</code>, <code>executors[]</code>, each with its overhead and, when its check failed, <code>unavailable</code>: the error, and <code>held[]</code>: every workload its executors hold, an unavailable one&rsquo;s as last read, with what it takes, its declared CPU and memory plus its executor&rsquo;s overhead, whether it still runs, and for a service&rsquo;s instance the <code>deployment_id</code> it serves. A microVM counts as running until its Firecracker has exited.</p><p>Sent on connecting, after a <code>Submit</code> starts a workload, after every <code>Cancel</code> or <code>Release</code>, and every 10 s, which catches a workload finishing on its own. One pending signal covers any number of changes. Every report after the first is preceded by the idle stop. A failed first registration ends the session; a failed later one logs <code>reporting workloads failed</code> and the next report carries everything.</p><p>Each report is answered with <code>release[]</code>, the held workloads the server has no use for. The agent releases each through its own <code>Release</code> and logs <code>released a workload the server has no use for</code>; a failed one warns <code>releasing a workload the server has no use for failed</code> and is answered again on the next report.</p><p>The first report after an agent or server restart lists every workload still held, so the node&rsquo;s room counts them at once.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    EXECEP: {
      title: 'AgentExecutions Endpoint',
      badge: 'process', badgeText: 'agent',
      body: '<p>Served by the agent on the session it opened (<code>internal/agent/executions_endpoint.go</code>): <code>Submit</code>, <code>Status</code>, <code>Result</code>, <code>Cancel</code>, <code>Release</code> and <code>StreamLogs</code>, each passed to the executor that runs the workload, in the wire messages it came in.</p><p><code>Submit</code> carries the workload the server already decoded: <code>image</code>, <code>command</code>, <code>args</code>, <code>env</code>, <code>working_dir</code>, <code>resources</code>, <code>timeout</code>, and <code>executor</code>, the provider&rsquo;s type. For a service&rsquo;s instance it also carries <code>service</code>: the deployment it serves, the port it listens on, and how long it may go idle; the agent then records it as an instance. It answers with the state reached and the provider ID.</p><p>An execution no executor holds is <code>NotFound</code>, which the server reads as an unknown execution. An executor the node lacks is <code>FailedPrecondition</code>, and a workload no node could run, such as a bad image reference, <code>InvalidArgument</code>. Any other executor error is <code>Internal</code>, an infrastructure failure on the server.</p><p><a href="../../docs/agent/#rpcs">Agent RPCs &rarr;</a></p>'
    },
    ROUTER: {
      title: 'Executor the Workload Names?',
      badge: 'filter', badgeText: 'routing',
      body: '<p>The workload&rsquo;s <code>executor</code> picks one of the executors the agent started with, and with it the overhead its charge carries. The first check of a <code>Submit</code>, so a workload for an executor the node lacks reserves nothing.</p><p><a href="../../docs/agent/#workloads">Workloads &rarr;</a></p>'
    },
    NOEXEC: {
      title: 'FailedPrecondition',
      badge: 'reject', badgeText: 'no executor',
      body: '<p><code>the node has no such executor: "&lt;name&gt;"</code></p><p>The server drops its reservation and fails the attempt as infrastructure, as for a node gone, so dispatch may go on to another node.</p>'
    },
    HOLDING: {
      title: 'Each Executor in Turn',
      badge: 'process', badgeText: 'routing',
      body: '<p>An execution is on one executor at most, so <code>Status</code>, <code>Result</code>, <code>Cancel</code> and <code>StreamLogs</code> ask each in turn, and the first that holds it answers; <code>NotFound</code> only when none does. Nothing remembers where each execution went, so this holds after a restart too.</p><p><code>Release</code> goes to every executor, each taking one it does not hold as released already.</p>'
    },
    FITS: {
      title: 'Fits the Node Room?',
      badge: 'filter', badgeText: 'room check',
      body: '<p>The agent checks room itself, since its count can be tighter than the server&rsquo;s. It reads what its executors hold outside the lock, so a slow daemon holds up nothing else, then under the lock computes what is free with <code>agentrpc.Free</code>, the function the server counts room with: capacity, less what its running workloads take, less in-flight submissions it does not report running. The new workload, its declared size plus its executor&rsquo;s overhead, must fit what is left. A submission that settled while the held list was read sends it back for a fresh one.</p><p>The in-flight reservation is recorded before the lock is released, so the image pull runs outside it, and dropped when <code>Submit</code> returns. A concurrent submission for the same execution waits for the one in flight.</p><p>An execution already held under the same ID is a resubmission: it always fits and starts nothing new. A finished workload keeps its container until released but no longer counts.</p>'
    },
    REXH: {
      title: 'ResourceExhausted',
      badge: 'reject', badgeText: 'node full',
      body: '<p><code>the node has &lt;cpu&gt; millicores and &lt;mem&gt; MiB free; the workload needs &lt;cpu&gt; and &lt;mem&gt;</code></p><p>The server drops its reservation on the node, and the attempt fails as infrastructure: <code>node &lt;name&gt;: rpc error: code = ResourceExhausted desc = ...</code>. Dispatch tries another candidate only when the task&rsquo;s <code>retry</code> block allows rerouting. Any other <code>Submit</code> error is handled the same way, as <code>node &lt;name&gt;: ...</code>.</p><p>The server&rsquo;s own room count normally refuses first, before anything is recorded, without spending an attempt.</p><p><a href="../../docs/agent/#refusal-and-retry">Refusal and retry &rarr;</a></p>'
    },
    CEXEC: {
      title: 'containerd Executor',
      badge: 'process', badgeText: 'executor',
      body: '<p><code>Containerd.Submit</code> leaves an existing container under the execution ID alone, since the ID is the idempotency key. Otherwise it normalises and pulls the image (<code>alpine</code> &rarr; <code>docker.io/library/alpine:latest</code>, no registry credentials), creates the container and snapshot under the execution ID, and starts the task. A start that fails removes what it made, so a retry starts afresh; an image reference that does not parse is <code>InvalidArgument</code>.</p><p>The OCI spec is the image config, then <code>command</code> / <code>args</code>, <code>env</code> and working directory. <code>memory</code> MiB is the memory limit, <code>cpu</code> a CFS quota of <code>cpu &times; 100</code> &micro;s per 100000 &micro;s, in cgroup <code>&lt;parent&gt;/&lt;execution-id&gt;</code>, with the host&rsquo;s <code>hosts</code>.</p><p>Every container gains no new privileges, keeps eight capabilities plus any <code>-cap-add</code>, runs under containerd&rsquo;s default seccomp profile, and unless <code>-no-userns</code>, in a user namespace of its own: its IDs map to a range of the node&rsquo;s no other container holds, recorded as <code>vagabond.idrange</code>, with the image mounted ID-mapped. <a href="../../docs/containerd/#hardening">Hardening &rarr;</a></p><p>Unless the agent runs with <code>-host-network</code>, each container gets its own network namespace, connected to the node through CNI&rsquo;s <code>ptp</code> plugin with an address from <code>-container-pool</code> before its process starts. The agent&rsquo;s nftables table lets it reach the internet but not the node, another container, or any private range, unless the task sets <code>network.private</code>. It resolves through <code>-dns</code>, or the host&rsquo;s <code>resolv.conf</code> when private. <a href="../../docs/containerd/#networking">Networking &rarr;</a></p><p><code>Cancel</code> labels <code>vagabond.cancelled=true</code> and sends <code>SIGTERM</code>, <code>SIGKILL</code> 10 s later. <code>Release</code> deletes the task, container, snapshot and log file; releasing one the node does not hold succeeds.</p>'
    },
    FEXEC: {
      title: 'firecracker Executor',
      badge: 'process', badgeText: 'executor',
      body: '<p><code>executor.Firecracker</code>. <code>Submit</code> leaves an execution the daemon already holds alone. Otherwise it pulls the image through containerd into a devmapper snapshot, through the same container creation the containerd executor uses, so the image&rsquo;s process and user resolve the same way, and hands vagabond-firecracker the process, the snapshot&rsquo;s block device and filesystem type, and the agent&rsquo;s cgroup. A refused hand-over deletes the snapshot.</p><p>Every other call goes straight to the daemon over the executor protocol, ttRPC, its <code>NotFound</code> read as an execution it does not hold. A connection found closed is dialled again, backing off 1 s to 30 s.</p><p><a href="../firecracker/">Firecracker diagram &rarr;</a></p>'
    },
    DAEMON: {
      title: 'vagabond-firecracker',
      badge: 'process', badgeText: 'daemon',
      body: '<p>The daemon the agent starts as its child with <code>-firecracker</code>, on a socket under <code>&lt;data-dir&gt;/firecracker</code>; the agent stops when it exits. It runs each workload in a microVM of its own, keeps every record, watches timeouts and follows output itself, so its microVMs outlive the agent and the daemon both.</p><p><code>Held</code> reports each microVM at its declared size plus <code>--vmm-overhead</code>, running until its Firecracker exits; <code>ReadLogs</code> serves the output from an offset.</p><p><a href="../../docs/firecracker/">vagabond-firecracker &rarr;</a></p>'
    },
    MICROVM: {
      title: 'Workload MicroVM',
      badge: 'success', badgeText: 'Firecracker',
      body: '<p>A Firecracker microVM with its own kernel, in a jail and a cgroup of its own under the agent&rsquo;s, its root drive the snapshot, on a tap behind NAT. <code>vagabond-init</code> runs the workload as the image&rsquo;s user and serves its output and exit over vsock.</p><p><a href="../firecracker/">Firecracker diagram &rarr;</a></p>'
    },
    TIMEOUT: {
      title: 'Timeout Watcher',
      badge: 'background', badgeText: 'agent goroutine',
      body: '<p>One goroutine per container that declares a <code>timeout</code>; vagabond-firecracker watches its microVMs&rsquo; timeouts itself. Each is started by <code>Submit</code> and, after a restart, by <code>Recover</code>. At <code>vagabond.started</code> plus the timeout it sends <code>SIGTERM</code>, then <code>SIGKILL</code> 10 s later if the process has not exited.</p><p>A timed-out workload is not labelled cancelled: it ends <code>failed</code> with its exit status, or <code>succeeded</code> if it exits 0 on <code>SIGTERM</code>. No timeout means no watcher.</p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    WORKLOAD: {
      title: 'Workload Container',
      badge: 'success', badgeText: 'containerd',
      body: '<p>One container per execution in the <code>vagabond</code> namespace. Its state lives on it as labels, <code>vagabond.started</code>, <code>vagabond.timeout</code>, <code>vagabond.cpu</code>, <code>vagabond.memory</code>, <code>vagabond.cancelled</code>, <code>vagabond.private</code>, <code>vagabond.address</code> and <code>vagabond.idrange</code>, so it survives the agent. A service&rsquo;s instance is reached at <code>vagabond.address</code>.</p><p><code>Status</code>: no task or a created task is <code>accepted</code>; running, paused or other is <code>running</code>; stopped is <code>cancelled</code> when labelled, else <code>succeeded</code> on exit 0 and <code>failed</code> otherwise. <code>Result</code> carries the exit code and the run time from <code>vagabond.started</code>; the output is read through <code>StreamLogs</code>.</p><p>Under systemd, <code>KillMode=process</code> keeps workloads alive when the agent&rsquo;s unit restarts.</p>'
    },
    LOGFILE: {
      title: 'Log File',
      badge: 'storage', badgeText: 'node disk',
      body: '<p>containerd writes the task&rsquo;s stdout and stderr itself to <code>&lt;data-dir&gt;/logs/&lt;execution-id&gt;.log</code>, so output keeps landing while the agent is down.</p><p><code>StreamLogs</code> reads it from an offset while the server captures the output, from where the server&rsquo;s copy got to, and <code>Release</code> deletes it after the capture has ended. A containerised agent must mount the data dir at the same path inside and out, since containerd on the host writes to the path the agent names.</p>'
    },
    STREAMLOGS: {
      title: 'StreamLogs',
      badge: 'process', badgeText: 'output capture',
      body: '<p>Called by the output capture of the server holding the execution&rsquo;s dispatch. Takes <code>execution_id</code> and <code>offset</code>, the bytes the server has stored, and asks each executor in turn; one that does not hold the execution answers so before writing anything. <code>Containerd.Logs</code> opens the log file, seeks to <code>offset</code>, and sends what is there as <code>LogChunk</code>s, reading the workload&rsquo;s state between copies and waiting 250 ms while it runs. The firecracker executor reads <code>ReadLogs</code> from the daemon until it says the output has ended, waiting 250 ms only when a read brought nothing new.</p><p>Once the workload is terminal, or released mid-stream, it sends what is left and ends the stream. A container with no log yet has written nothing.</p><p>The provider&rsquo;s <code>ReadLogs</code> is this stream from offset 0, which ends once the workload has, so the server captures a workload&rsquo;s whole output through it before releasing.</p><p><a href="../live-output/">Live output diagram &rarr;</a></p>'
    },
    INSTANCES: {
      title: 'Service Instances',
      badge: 'storage', badgeText: 'agent memory',
      body: '<p><code>agent.instances</code> (<code>internal/agent/instances.go</code>): each workload submitted with a service, by execution ID, with the deployment it serves, its port, its idle time, how many tunnels are open to it, and when the last one closed or it started. Added on <code>Submit</code>, removed on <code>Release</code>, and kept across reconnections.</p><p>Every report marks each held instance with its <code>deployment_id</code>, which the server answers by and the proxy finds running instances by.</p><p>Only in the agent&rsquo;s memory: after an agent restart the instances it held report no deployment, have no execution record, and the server has them released.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    TUNNELH: {
      title: 'Tunnel Handler',
      badge: 'process', badgeText: 'per tunnel',
      body: '<p>The session sorts each stream the server opens by its first bytes: a tunnel starts with <code>VGT1</code> and the instance&rsquo;s ID, anything else goes to the gRPC server. A stream that shows neither within 10 s is closed.</p><p><code>instances.connect</code> asks the executor holding the instance for its address, the container&rsquo;s from its <code>vagabond.address</code> label or the guest&rsquo;s on its /30 as vagabond-firecracker reports it, and dials it at the service&rsquo;s port within 5 s. It answers the server whether it could, then copies bytes both ways until either side closes. An ID that is no instance here, or a workload sharing the node&rsquo;s network, is refused with the reason.</p><p>The instance counts as in use while any tunnel to it is open. No port is opened on the node for it; the agent dials it from inside the node.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    IDLESTOP: {
      title: 'Idle Stop',
      badge: 'background', badgeText: 'agent loop',
      body: '<p><code>Agent.stopIdle</code>, before every report but the first: each instance with no tunnel open whose <code>idle</code> has passed since its last tunnel closed, or since it started, is stopped through the executor holding it, as a cancel. The pool&rsquo;s <code>config { idle = "5m" }</code> sets it, 5m by default.</p><p>Each instance is tried once; one that fails to stop is logged and left running. The stop shows on the next report, and the server answers by having the instance released. It runs only while the agent is connected.</p><p class="dg-metric">Logs: info <code>stopped an idle service instance</code>; warn <code>stopping an idle service instance failed</code></p><p><a href="../background-services/">Background services diagram &rarr;</a></p>'
    },
    LISTEN: {
      title: 'Agent Listener',
      badge: 'process', badgeText: 'server',
      body: '<p><code>Server.ServeAgents</code> runs <code>nodes.Conns.Serve</code> (<code>internal/nodes/serve.go</code>), which accepts on <code>agent_bind</code> (default <code>127.0.0.1:4748</code>). A bind beyond loopback without an <code>agent_tls</code> block stops the server at start; with one, every agent must present a certificate signed by <code>agent_tls.ca</code>.</p><p>Each connection gets 10 s for the TLS handshake, is wrapped in a yamux session (<code>agentrpc.Accept</code>), takes the peer&rsquo;s identity from its certificate&rsquo;s common name, and is served <code>Node</code> on it. The server opens tunnels on the session and refuses any the agent opens. A session that cannot be set up logs <code>agent connection failed</code>.</p><p>When the session closes, every node registered on it is removed (<code>node disconnected</code>). Shutdown closes the listener and every session.</p><p><a href="../architecture/">Architecture diagram &rarr;</a></p>'
    },
    NODEEP: {
      title: 'Node.Register: Name Check',
      badge: 'filter', badgeText: 'identity',
      body: '<p><code>Register</code> on the <code>Node</code> endpoint in <code>internal/nodes/serve.go</code>, served on the agent&rsquo;s own session. On a TLS session the reported <code>name</code> must be the certificate&rsquo;s common name, so only the holder of a node&rsquo;s certificate can register as that node, and so replace it.</p><p>A plain session on loopback has no identity, and any name is accepted.</p><p>An accepted report is recorded in <code>nodes.Conns</code> and answered with the held workloads to release.</p>'
    },
    PERMDENIED: {
      title: 'PermissionDenied',
      badge: 'reject', badgeText: 'wrong name',
      body: '<p><code>node "&lt;cn&gt;" cannot register as "&lt;name&gt;": its certificate names "&lt;cn&gt;"</code></p><p>Nothing is recorded. A refused first registration ends the agent&rsquo;s session, which dials again with backoff. The agent itself already refuses to start with a <code>-name</code> that differs from its certificate.</p>'
    },
    CONNS: {
      title: 'nodes.Conns',
      badge: 'storage', badgeText: 'in memory',
      body: '<p>Every connected node by name: its last report, an <code>AgentExecutions</code> client on its session, the address it connected from, and when that session registered; and the room reserved on each node, by execution ID. Per server process.</p><p><code>Report</code>: a first report adds the node, which the server logs as <code>node registered</code> with <code>held=&lt;n&gt;</code>; a later one on the same session replaces what it reported; one under the same name on a new session closes the old session and replaces it. A report drops the reservation of every workload it lists.</p><p>Room is counted here once per node, whatever providers draw on it. <code>Free</code> is capacity, less what running workloads take, their declared size and their executor&rsquo;s overhead, less reservations the node does not report running, through <code>agentrpc.Free</code>, the function the agent checks with. <code>Reserve</code> checks and holds in one locked step; <code>Unreserve</code> gives the room back.</p><p><code>Remove</code> on session close forgets the nodes registered on it. A node that already reconnected is not removed when its old session closes.</p><p>Beside its own nodes it keeps the nodes of every joined server, as each last listed them, with the room free on each. Reading a node by name finds this server&rsquo;s own first. <code>Reserve</code> and <code>Unreserve</code> on another server&rsquo;s node call that server, which holds the room under its own lock.</p>'
    },
    PEERS: {
      title: 'Joined Servers',
      badge: 'background', badgeText: 'peers',
      body: '<p>With <code>peer_bind</code> and <code>join</code>, each server dials every other and watches it (<code>internal/nodes/peers.go</code>). The watched server sends its name and its nodes, each with the room free on it after that server&rsquo;s reservations, then sends the list again whenever a node connects or leaves or room is reserved or released.</p><p>Room on such a node is reserved by calling the server it is connected to, so two servers racing for its last room cannot both get it. Every call to the node, and every tunnel to a service instance on it, is a stream on the session to that server, which joins it to a stream on the node&rsquo;s own session.</p><p>When that stream breaks, or the session&rsquo;s keepalive fails within about 30 s, the server and its nodes are forgotten until it is dialled again, at the next lookup within 10 s.</p><p><a href="../../docs/deployment/#multiple-servers">Multiple servers &rarr;</a></p>'
    },
    NODESTATUS: {
      title: 'node status / GET /v1/nodes',
      badge: 'process', badgeText: 'read',
      body: '<p><code>vagabond node status</code> and <code>GET /v1/nodes</code> list the nodes connected to this server or a joined one, by name: pool, whether an operator disabled or drained it, the server it is connected to, address, labels, architecture, executors, capacity, used CPU and memory, version, running workloads, and when the session registered, in UTC.</p><p>Used figures are capacity less <code>nodes.Conns.Free</code>: what running workloads take as of the node&rsquo;s last report, plus the reservations on the node it does not report running yet, held by the server it is connected to.</p><p><a href="../../docs/agent/#node-status">Node status &rarr;</a></p>'
    },
    POOLCAPS: {
      title: 'Node Providers: Live Capabilities',
      badge: 'process', badgeText: 'node provider',
      body: '<p><code>pool.Provider.LiveCapabilities</code>, behind both the <code>containerd</code> and the <code>firecracker</code> type, builds the provider from <code>Conns.InPool</code> on every plan (<code>plugin.Live</code>), not from the periodic refresh: the pool&rsquo;s nodes that run its type&rsquo;s executor, less those whose agent reports it <code>unavailable</code>. A node is schedulable once it registers and gone once its session closes. The pool is the <code>config</code> block&rsquo;s <code>pool</code>, default the provider&rsquo;s label. No node is an error, <code>no node in pool "&lt;pool&gt;" has &lt;type&gt; available</code>, and the provider is unhealthy.</p><p>Each node is one member with its own snapshot: driver <code>container</code>, its architecture, <code>max_cpu</code> and <code>max_memory</code> as the room <code>Conns.Free</code> says it has left after the executor&rsquo;s overhead (0 when full), internet, private network, arbitrary images and files, services when its executor <code>serves</code>, <code>isolation</code> <code>container</code> or <code>vm</code>, a default size of 1000 millicores / 1024 MiB, and its labels as <code>node.label.&lt;key&gt;</code>. The provider bills a service&rsquo;s instance time with a linger of its <code>config</code> block&rsquo;s <code>idle</code> (default 5m), to the millisecond, with no minimum.</p><p>Members are in <code>placement</code> order: <code>spread</code> (default) puts the most free memory first, <code>pack</code> the least, ties by name. Two providers may draw on one pool; a node&rsquo;s room is counted once.</p><p><a href="../../docs/agent/#node-attributes">Node attributes &rarr;</a></p>'
    },
    DISPATCH: {
      title: 'Dispatch',
      badge: 'entry', badgeText: 'server',
      body: '<p>The dispatcher walks the ranked candidates. For a node it reserves quota, then room on the node through <code>plugin.Reserver</code> on <code>plugin.Target(provider, node)</code>, records the execution with its node, and starts a runner on the node&rsquo;s view of the provider (<code>plugin.Targeter.Target</code>).</p><p>The runner sends <code>Submit</code>, then polls <code>Status</code> (2 s doubling to 15 s), reads <code>Result</code> once the state is terminal, captures the output, settles, and calls <code>Release</code>. An infrastructure failure moves the task to the next ranked candidate, as far as the retry budget allows.</p><p><a href="../task-path/">Task path diagram &rarr;</a></p>'
    },
    ADMIT: {
      title: 'Admission per Node',
      badge: 'filter', badgeText: 'admission',
      body: '<p><code>scheduler.admitProvider</code> runs all 16 checks against each member as if it were the whole provider: its own snapshot, labels and operator state, with the provider&rsquo;s quota, <code>meta</code>, health and the job&rsquo;s allowlist.</p><p>Every node that passes is a candidate of its own (<code>scheduler.Candidate.Node</code>). None passes: the provider is rejected with the closest node&rsquo;s rejection, the one with the fewest failed checks, its detail prefixed <code>closest node &lt;name&gt;: </code>.</p><p>A node&rsquo;s maximums are its free room, so a busy or full node is rejected with <code>resources-exceeded</code>, and a node whose executor does not serve with <code>service-unsupported</code> for a service.</p><p>A service&rsquo;s instance is placed by the same admission and ranking over the pool&rsquo;s nodes alone, through the placer the registry gives the provider.</p><p><a href="../admission/">Admission diagram &rarr;</a></p>'
    },
    PLACE: {
      title: 'Ranked Candidates',
      badge: 'process', badgeText: 'ranking',
      body: '<p>Ranking scores each node with its own <code>node.label.*</code> attributes, so a label affinity puts the nodes carrying the label first; the rest of its score is its provider&rsquo;s. Among equal scores a provider&rsquo;s nodes keep its <code>placement</code> order, ties by name.</p><p><code>job plan</code> lists each node as <code>&lt;provider&gt;/&lt;node&gt;</code>. Dispatch takes the candidates in rank order, each at most once. An instance start takes the first node in rank order with room for it.</p><p><a href="../../docs/agent/#placement">Placement &rarr;</a></p>'
    },
    RESERVE: {
      title: 'Room on the Node?',
      badge: 'filter', badgeText: 'node room',
      body: '<p>After the candidate&rsquo;s quota is reserved, <code>Provider.Reserve</code> calls <code>Conns.Reserve</code>, which checks and holds the task&rsquo;s charge on the node in one locked step, on the server the node is connected to: its <code>resources</code>, 1000 millicores and 1024 MiB for unset or zero, plus the overhead the node registered for the provider&rsquo;s executor.</p><p><b>No room, or not connected</b>: <code>plugin.ErrNoRoom</code>, <code>no room on the node: node &lt;name&gt; has &lt;cpu&gt; millicores and &lt;mem&gt; MiB free; the task needs &lt;cpu&gt; and &lt;mem&gt;</code> or <code>no room on the node: node &lt;name&gt; is not connected</code>. A refusal: the quota reservation is dropped, nothing is recorded, no attempt is spent, and dispatch goes on to the next candidate.</p><p><b>Held</b>: the execution is recorded with its node, then <code>Submit</code> is sent to it. The reservation is dropped when the node&rsquo;s report includes the workload, after 2 minutes, when the task does not translate or <code>Submit</code> fails, and on <code>Release</code>.</p><p>A service&rsquo;s instance takes room the same way under a fresh ID, with no execution record, and is submitted with its service. A node that refuses the <code>Submit</code> ends the start: only a refusal of room moves it to the next node.</p><p><a href="../../docs/agent/#reservations">Reservations &rarr;</a></p>'
    },
    RECORD: {
      title: 'Execution Record: Node',
      badge: 'storage', badgeText: 'store',
      body: '<p><code>execution.Record.Node</code>, column <code>node</code> in <code>executions</code>: the node the execution was placed on, written with the <code>pending</code> record before <code>Submit</code>.</p><p>Every later call for the execution goes to that node through <code>plugin.Target(provider, node)</code>: from its runner, from a runner restored after a claim, and from a live output stream. A server restart changes nothing, since the node is on the record.</p><p>The answer to <code>Node.Register</code> reads each held workload&rsquo;s record to decide what to release.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    ANSWER: {
      title: 'Answer: release[] and cancel[]',
      badge: 'process', badgeText: 'cleanup',
      body: '<p>Every <code>Node.Register</code> is answered by <code>Server.answer</code> with a <code>NodeRegisterResponse</code>. The server reads each held execution&rsquo;s record once, with the store&rsquo;s <code>Get</code>.</p><p><code>release</code>: the held workloads whose execution is released, was never recorded, or whose ID is not an execution ID. <code>cancel</code>: once the node&rsquo;s drain deadline has passed, the rest whose execution has not ended. A record it cannot read is in neither, so a server that cannot reach its store changes nothing.</p><p>A held workload with a <code>deployment_id</code> is a service instance, judged by its deployment instead, read once per report from the store&rsquo;s deployments: one that has stopped is released, since no request starts it again; one still running is cancelled once its deployment is gone or <code>removing</code>, or past the drain deadline. When the deployments cannot be read, instances are in neither list. An instance reported without a deployment, as after an agent restart, has no execution record and is released.</p><p>The agent releases each through its own <code>Release</code>, on every executor: a container&rsquo;s task killed, and the container, snapshot and log file deleted; a microVM removed with all vagabond-firecracker kept for it. It cancels each one its executor still reports running, so a workload that ended first keeps its outcome, and does not report again at once, so the exit shows on the next report. It logs info <code>released a workload the server has no use for</code> and <code>cancelled a workload the server stopped</code>, or warn <code>releasing a workload the server has no use for failed</code> and <code>cancelling a workload the server stopped failed</code>.</p><p><a href="../../docs/agent/#releasing-what-nothing-needs">Releasing what nothing needs &rarr;</a> &bull; <a href="../../docs/agent/#draining-a-node">Draining a node &rarr;</a></p>'
    },
    DISABLED: {
      title: 'Disabled Nodes',
      badge: 'storage', badgeText: 'store',
      body: '<p>Rows of the <code>disabled</code> table with <code>kind = node</code>, written by <code>vagabond node disable</code> and <code>node drain</code> and deleted by <code>node enable</code>. Keyed by node name, so they outlive the agent&rsquo;s connection and the server&rsquo;s restart.</p><p>Every server reads the table at startup and every 5 seconds into the registry, which sets <code>Member.Disabled</code> on each matching node. Admission rejects that node as <code>node-disabled</code>, and the answer to its reports cancels what still runs once a drain&rsquo;s deadline has passed.</p><p><a href="../../docs/cli/#node-drain">node drain &rarr;</a></p>'
    },
    DEPLOYS: {
      title: 'Deployments',
      badge: 'storage', badgeText: 'store',
      body: '<p>Rows of the <code>deployments</code> table, one per version of a service on one provider, which the deployer creates and deletes. The answer to a report reads them only when the report holds an instance: an instance whose deployment is still there and not <code>removing</code> may keep running.</p><p><a href="../database-schema/">Database schema diagram &rarr;</a></p>'
    },
    PROXY: {
      title: 'Proxy Request',
      badge: 'entry', badgeText: 'server',
      body: '<p>A request the proxy sends to a deployment on a <code>containerd</code> or <code>firecracker</code> provider, through the transport the pool built for that deployment (<code>internal/providers/pool/service.go</code>). The deployment itself started nothing: the pool keeps no state for it, and instances start only as requests need them.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    INSTROOM: {
      title: 'Running Instance with Room?',
      badge: 'decision', badgeText: 'pool transport',
      body: '<p>The running instances are those the pool&rsquo;s connected nodes report for the deployment, with any this transport started that no report shows yet. The request takes a place on the least busy one, if it answers fewer of this transport&rsquo;s requests than the service&rsquo;s <code>concurrency</code>, and holds it until the response body closes.</p><p>With none that has room and fewer than <code>max_instances</code> running, one instance starts: placed by admission and ranking over the pool&rsquo;s nodes, its room reserved, submitted, then checked every 250 ms through a tunnel until it passes, for 2 minutes at most. Concurrent requests wait for the same start. One that fails or never answers is cancelled; the request then goes to a busy instance if there is one, or fails.</p><p>At <code>max_instances</code>, requests go to the least busy instance beyond its concurrency.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    TUNNEL: {
      title: 'Tunnel on the Node Session',
      badge: 'process', badgeText: 'pool transport',
      body: '<p><code>Session.Tunnel</code> opens a yamux stream on the session the instance&rsquo;s node dialled, writes the tunnel preface and the instance&rsquo;s ID, and returns once the agent answers that it connected the stream, or with the agent&rsquo;s reason. HTTP then runs over it unchanged.</p><p>Each instance has a connection pool whose connections are tunnels; idle ones close after half the pool&rsquo;s <code>idle</code>, so a kept-alive connection never keeps an instance from stopping. For a node connected to a joined server, the stream runs on the session to that server, which joins it to a stream on the node&rsquo;s own session. Without <code>join</code>, each server routes only to instances on its own nodes.</p><p><a href="../services/">Services diagram &rarr;</a></p>'
    },
    POOLEXEC: {
      title: 'Node Executions',
      badge: 'process', badgeText: 'node provider',
      body: '<p><code>Status</code>, <code>Result</code>, <code>Cancel</code>, <code>Release</code> and <code>StreamLogs</code> each go to the node the execution&rsquo;s record names, through the provider <code>plugin.Target</code> returns for that node (<code>internal/providers/pool/executions.go</code>), after a server restart as before it.</p><p><code>Release</code> drops any reservation first. A <code>NotFound</code> from the node is an unknown execution, an <code>InvalidArgument</code> an internal failure that is not rerouted; any other error is infrastructure, <code>node &lt;name&gt;: ...</code>. A state name the node sends that is no state is an internal failure too.</p>'
    },
    GRACE: {
      title: 'Node Connected?',
      badge: 'decision', badgeText: 'connected',
      body: '<p><b>Connected</b>: the call goes to the node.</p><p><b>Not connected</b>: <code>Status</code>, <code>Result</code>, <code>Cancel</code> and <code>StreamLogs</code> fail as infrastructure, <code>node &lt;name&gt; is not connected</code>. <code>Release</code> succeeds without calling the node; the node releases the workload when it returns, from the answer to its report.</p><p><a href="../../docs/agent/#node-leaving-mid-run">Node leaving mid-run &rarr;</a></p>'
    },
    LOST: {
      title: 'lost Until the Node Returns',
      badge: 'reject', badgeText: 'node away',
      body: '<p>The runner records the failed <code>Status</code> as <code>lost</code> and answers the attempt, so the task can reroute. <code>lost</code> is not terminal: the runner keeps polling, and the execution keeps its charge and stays unreleased while the node is away, after a server restart as before it, since the record names the node.</p><p>A node that reconnects reports its workloads, and they finish normally. Once the execution has been <code>lost</code> for 24 hours (<code>LostGracePeriod</code>) with <code>Status</code> still failing, it is recorded <code>failed</code>, charged as reserved, and released.</p><p><a href="../execution-states/">Execution states diagram &rarr;</a></p>'
    }
  }
};
</script>

## Legend

| Node | Meaning |
|------|---------|
| <span class="dg-swatch dg-entry"></span> | Entry point |
| <span class="dg-swatch dg-process"></span> | Processing step |
| <span class="dg-swatch dg-decision"></span> | Decision / branch |
| <span class="dg-swatch dg-filter"></span> | Check: identity, room, admission |
| <span class="dg-swatch dg-storage"></span> | State: connected nodes and their room, execution record, deployments, service instances, log file |
| <span class="dg-swatch dg-success"></span> | Running workload |
| <span class="dg-swatch dg-background"></span> | Agent loops |
| <span class="dg-swatch dg-reject"></span> | Refusal / failure |
