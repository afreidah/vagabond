---
title: "Agent"
seoTitle: "Agent: Running Workloads on Your Own Nodes"
description: "The vagabond agent: flags, capacity, cgroup delegation, deployment, pools and placement, draining a node, the executor contract, cache copies, service instances, node status, the agent protocol and its tunnels, and troubleshooting."
weight: 510
---

`vagabond agent` runs on a node you own, apart from the server. It dials a
server's `agent_bind` address, registers the node into a named pool, and runs
the workloads the server sends it with the node's executors: as containers on
the node's containerd ([containerd](containerd.md)), and, with `-firecracker`,
in Firecracker microVMs ([Firecracker](firecracker.md)). The server schedules onto the
pool's nodes through providers of type `containerd` and `firecracker`, each
node a candidate of its own. `vagabond node status` lists the nodes connected
now and how much of each is in use.

Workloads belong to containerd and vagabond-firecracker, not to the agent
process: they keep running when the agent stops or loses the server, and the
agent finds them again when it starts.

A node also runs the instances of [services](services.md) deployed to its
pool's providers: workloads started when a request finds no instance with
room, reached through tunnels on the agent's connection, and stopped by the
agent once idle. See [Service instances](#service-instances).

## Requirements

| Requirement | Checked at | Failure |
|---|---|---|
| Linux with cgroup v2 (unified hierarchy) | startup | [Startup errors](#startup-errors) |
| Read access to `/proc/meminfo` and `/proc/self/cgroup` | startup | [Startup errors](#startup-errors) |
| Permission to create cgroups under its own (no `-cgroup-parent`) | startup | [Startup errors](#startup-errors) |
| `-cgroup-parent` exists and can parent workloads | first `Submit` | `Internal` `creating the task: ...` |
| containerd reachable on `-containerd` | startup | |
| `-data-dir` writable | startup | |
| Unless `-host-network`: the CNI plugins `ptp`, `host-local` and `loopback` in `-cni-path` | startup | [Startup errors](#startup-errors) |
| Unless `-host-network`: root, with `nft` and `iptables`, on the host's network | each container start | `writing the vagabond_containers table: ...` ([Networking](containerd.md#networking)) |
| Unless `-no-userns`: containerd 2.0 or newer, its overlayfs snapshotter on Linux 5.19 or newer | startup | [Startup errors](#startup-errors) |
| With `-firecracker`: containerd's devmapper snapshotter loaded | startup | [Startup errors](#startup-errors) |
| With `-firecracker`: vagabond-firecracker answering on its socket | startup | [Startup errors](#startup-errors) |
| TCP reach to the server's `agent_bind` | after startup, retried | `connecting to the server failed` warnings |

The agent needs no inbound port. The server calls it back down the
connection the agent opened, and reaches a service's instances through the
same connection.

## Flags

```bash
vagabond agent -server 10.0.0.5:4748 -pool homelab -label gpu=no -memory 12288 \
  -tls-ca /etc/vagabond/ca.pem -tls-cert /etc/vagabond/box1.pem -tls-key /etc/vagabond/box1-key.pem
```

| Flag | Default | Description |
|---|---|---|
| `-server <addr>[,<addr>...]` | `127.0.0.1:4748` | Servers' `agent_bind` addresses, each `host:port`. The agent connects to one at a time ([Several servers](#several-servers)). |
| `-pool <name>` | `default` | Pool the node joins. Must match the `pool` of a `containerd` or `firecracker` provider on the server to receive work. |
| `-name <name>` | the certificate's common name with TLS, else the hostname | Node name. Unique across servers joined to each other: an agent registering under a name already connected to the same server replaces that connection. With TLS it must match the certificate. |
| `-tls-ca <path>` | none | CA file, or directory of them, the server's certificate chains to. `-tls-ca`, `-tls-cert` and `-tls-key` are all set or none. See [Security](#security). |
| `-tls-cert <path>` | none | This agent's certificate. Its common name is the node's name. Read again, with the key, on `SIGHUP` ([Certificates](#certificates)). |
| `-tls-key <path>` | none | This agent's private key. |
| `-tls-server-name <name>` | host part of each `-server` address | Name every server's certificate must carry. Needs the three `-tls-*` flags. |
| `-label <key>=<value>` | none | Node label, repeatable. Published to constraints as `node.label.<key>`. A repeated key, an empty key or a value without `=` is a flag error. |
| `-cpu <millicores>` | `0` (no cap; negative is the same) | Upper bound on capacity CPU. |
| `-memory <MiB>` | `0` (no cap; negative is the same) | Upper bound on capacity memory. |
| `-containerd <path>` | `/run/containerd/containerd.sock` | containerd's socket. |
| `-firecracker` | off | Runs workloads in microVMs as well as containers, through a [vagabond-firecracker](firecracker.md) the agent starts with its socket, records and jails under `<data-dir>/firecracker`, their images' snapshots in the containerd namespace `vagabond-firecracker`. The agent stops when the daemon exits, and the daemon with the agent. |
| `-firecracker-uid <uid>`, `-firecracker-gid <gid>` | `990` | User and group Firecracker runs as. Give them to nothing else on the node. |
| `-firecracker-uplink <interface>` | the default route's | Interface microVM traffic leaves through, behind NAT. |
| `-data-dir <path>` | `/var/lib/vagabond` | Workload output under `<data-dir>/logs`, workloads' files and caches under `<data-dir>/files`, and [cache copies](#cache-copies) under `<data-dir>/caches`. Created mode `0750` if missing. In a container it must be the same path inside and out. |
| `-max-log-mib <MiB>` | `16` | How much of each workload's output the node keeps, on both executors; the front of longer output is freed in 256 KiB chunks. Set it to at least the server's `max_log_mib`, or the server stores only what the node kept. At least `1`. |
| `-cache-max-mib <MiB>` | `5120` | How much of the caches it restores and saves the node keeps under `<data-dir>/caches`, so the next workload restoring one skips the download. The least recently used copies go past it; `0` keeps only the copy last used ([Cache copies](#cache-copies)). A negative value is refused. |
| `-image-retention <duration>` | `168h` | How long an image no workload has used is kept, on both executors, before it is removed with its content and snapshots ([Workloads](#workloads)). Every submission counts as a use. `0` keeps every image; a negative value is refused. |
| `-cgroup-parent <path>` | empty | cgroup v2 path to create workloads under, prepared by the operator. Skips [cgroup delegation](#cgroup-delegation). |
| `-host-network` | off | Run containers on the node's own network, reaching everything the node reaches. Off, each container gets a network of its own ([Networking](containerd.md#networking)). On, the node's containers host no services, since instances would contend for one port on the node ([Service instances](#service-instances)). |
| `-container-pool <cidr>` | `172.30.0.0/16` | Range container addresses come from. Must not overlap a network the node routes to. |
| `-dns <address>` | `1.1.1.1` | Name server microVMs, and containers whose task does not set `network.private`, resolve through. Passed to vagabond-firecracker as `--dns`. |
| `-cni-path <dir>` | `/opt/cni/bin` | Directory holding the CNI plugins. The image has them there. |
| `-cap-add <capability>` | none | A capability containers get beyond the eight they keep, such as `NET_RAW`, repeatable ([Hardening](containerd.md#hardening)). |
| `-no-userns` | off | Run containers without a user namespace of their own, so root in a container is root on the node. |
| `-read-only-root` | off | Make each container's root filesystem read-only, with `/tmp` writable. |
| `-log-level <level>` | `info` | `debug`, `info`, `warn` or `error`, for the agent and its vagabond-firecracker. |
| `-log-json` | off | Write each log line as JSON in place of text, to stderr. vagabond-firecracker's own lines stay text ([Logging](logging.md)). |
| `-telemetry-bind <addr>` | off | Serve the agent's Prometheus metrics at `/metrics` on this address ([Telemetry](telemetry.md#agent)), and its health at `/v1/health` ([Health endpoint](#health-endpoint)). |
| `-pprof` | off | Serve Go's profiles on the `-telemetry-bind` address too. |
| `-trace-endpoint <url>` | off | Send the agent's spans for the server's calls to this OTLP gRPC collector, so they join the dispatch's trace. |
| `-trace-sample-rate <rate>` | `1` | The share of traces kept. The agent starts no trace of its own: each of its spans continues a call from the server and follows the server's decision. |

The full CLI reference is in [CLI](cli.md).

### Startup sequence

1. Parse flags, the log level among them; with `-tls-*`, load the
   certificate, key and CA and take the node's name from the certificate.
2. Read the node: architecture, host CPU and memory, the agent's cgroup and
   the limits above it ([Capacity](#capacity)).
3. Delegate the agent's cgroup, unless `-cgroup-parent` is set
   ([cgroup delegation](#cgroup-delegation)).
4. Connect to containerd, which starts the hourly removal of unused images,
   and create `<data-dir>/logs` and `<data-dir>/caches`, emptying its
   `staging` directory of saves cut off when the agent last stopped
   ([Cache copies](#cache-copies)). Unless `-host-network`, check the CNI
   plugins are in `-cni-path` and write `<data-dir>/cni/resolv.conf`.
5. With `-firecracker`, start vagabond-firecracker, its log on the agent's
   stderr, and wait up to 30s for it to serve; then connect to containerd
   again for the `vagabond-firecracker` namespace.
6. Re-arm the timeout of every workload already in the `vagabond` namespace,
   and rewrite the containers' firewall rules
   ([Agent restarts](containerd.md#agent-restarts)).
7. Log the node, then ask each executor what it is: containerd answers by its
   version and, unless `-no-userns`, by its snapshotter being able to mount
   images ID-mapped; vagabond-firecracker by `Info`, once containerd's devmapper
   snapshotter is found loaded. What they answer, each executor's name,
   overhead and whether its workloads can serve requests, is what the node
   registers.
8. Dial the server and stay connected until `SIGINT` or `SIGTERM`. Either
   signal closes the session and exits 0; workloads keep running. With TLS,
   `SIGHUP` reads the certificate and key again
   ([Certificates](#certificates)); without it, `SIGHUP` stops the agent.

```text
level=INFO msg="node read" component=agent node=box1 pool=homelab cpu=4000 memory=12288 cgroup=/system.slice/vagabond-agent.service
level=INFO msg=connected component=agent server_addr=10.0.0.5:4748 node=box1 pool=homelab connected_to=10.0.0.5:4748
```

Steps 1 to 7 exit with status 1 on failure, before the node registers. A
server that cannot be reached is not a startup failure; the agent keeps
retrying.

## Capacity

Capacity is what the agent reports it may use, in millicores and MiB. Each
dimension is the smallest of:

| Source | CPU | Memory |
|---|---|---|
| Host | CPUs available to the process * 1000 | `MemTotal` from `/proc/meminfo`, kB / 1024 |
| cgroup chain | `cpu.max` quota * 1000 / period, tightest of the agent's cgroup and every ancestor to the root | `memory.max` bytes / 2^20, tightest of the chain |
| Flags | `-cpu` | `-memory` |

- A `cpu.max` or `memory.max` of `max`, or a file that does not exist, is no
  limit. A flag of `0` or less is no cap.
- The chain is read from the agent's own cgroup, also when `-cgroup-parent` is
  set.
- Capacity is read once at startup. Changing a limit or a flag takes an agent
  restart.

**Example:** a host with 8 CPUs and `MemTotal: 32791612 kB`, the agent in a
systemd unit with `CPUQuota=400%` and `MemoryMax=16G`, started with
`-memory 12288`:

| Dimension | Host | cgroup chain | Flag | Capacity |
|---|---|---|---|---|
| CPU | 8000 | `400000 100000` = 4000 | none | **4000** |
| Memory | 32023 | 17179869184 B = 16384 | 12288 | **12288** |

Workloads are created under the agent's cgroup, so the kernel holds their sum
to the cgroup limits as well as to the per-workload limits described in
[Workloads](#workloads). `-cpu` and `-memory` are enforced only by the room
checks on the agent and the server, not by the kernel. With `-cgroup-parent`,
workloads are under that parent instead, so its limits apply, not those of the
agent's chain that capacity is read from.

## cgroup delegation

cgroup v2 lets a cgroup either hold processes or hand controllers to children,
not both. At startup the agent prepares its own cgroup to parent workloads:

1. Read its cgroup from the `0::` line of `/proc/self/cgroup`. No such line is
   a cgroup v1 host.
2. If its cgroup already ends in `/agent` (an agent restarted inside its own
   leaf), use the parent of that.
3. Refuse the root cgroup `/`.
4. Create the child `<cgroup>/agent`.
5. Move its own PID into `<cgroup>/agent`.
6. Enable the `cpu` and `memory` controllers for `<cgroup>`, in the
   `cgroup.subtree_control` of each ancestor from the root down to
   `<cgroup>`'s parent. `<cgroup>`'s own `cgroup.subtree_control` is written by
   runc, which enables the available controllers along a workload's cgroup path
   when it creates it; step 5 leaves `<cgroup>` without processes so it can.
7. Create every workload at `<cgroup>/<execution-id>`.

With `-cgroup-parent`, steps 2 to 6 are skipped and workloads are created at
`<cgroup-parent>/<execution-id>`. Step 1 still runs as part of reading
capacity, so a cgroup v1 host is refused either way. The agent neither checks
nor prepares the parent; runc enables controllers along the path when it
creates each workload. A parent that holds processes cannot pass controllers to
children, and the first `Submit` fails `creating the task: ...`.

### Startup errors

| Condition | Error |
|---|---|
| cgroup v1 host (no `0::` line in `/proc/self/cgroup`) | `Reading the node: the host is not on cgroup v2, which the agent requires` |
| `/proc/self/cgroup` unreadable | `Reading the node: reading the agent's cgroup: ...` |
| `/proc/meminfo` unreadable | `Reading the node: reading host memory: ...` |
| `MemTotal` missing or unparsable | `Reading the node: no MemTotal in /proc/meminfo` or `... parsing MemTotal: ...` |
| `cpu.max` or `memory.max` unreadable or unparsable | `Reading the node: reading sys/fs/cgroup/<path>/<file>: ...` or `... parsing sys/fs/cgroup/<path>/cpu.max: ...` |
| Agent's cgroup is `/` (container without `--cgroupns=host`) | `the agent's cgroup is the root. In a container, run it with --cgroupns=host so it sees its real cgroup, or pass -cgroup-parent` |
| Agent's cgroup path not clean and absolute | `loading cgroup <path>: cgroups: invalid group path` |
| Creating the leaf, moving into it, or enabling controllers is refused | `cannot manage cgroups under <path>: <cause>. Under systemd, set Delegate=yes on the agent's unit; in a container, mount /sys/fs/cgroup writable with --cgroupns=host` |
| Socket missing or unreachable | `containerd at <socket> does not answer: ...` |
| `-containerd` not a usable address | `connecting to containerd at <socket>: ...` |
| `<data-dir>/logs` cannot be created | `creating the log directory: ...` |
| A CNI plugin missing from `-cni-path`, without `-host-network` | `the CNI plugin <name>: stat <cni-path>/<name>: no such file or directory` |
| `<data-dir>/cni` cannot be created or written | `creating the network directory: ...` or `writing <data-dir>/cni/resolv.conf: ...` |
| A `-cap-add` name the kernel does not know | `unknown capability "CAP_<name>"` |
| containerd cannot mount images ID-mapped, without `-no-userns` | `containerd's overlayfs snapshotter cannot mount images ID-mapped, which user namespaces need: run containerd 2.0 or newer on Linux 5.19 or newer, or start the agent with -no-userns` |
| containerd cannot list containers | `Finding workloads from before: listing containers: ...` |
| `-firecracker` given, containerd has no devmapper snapshotter | `containerd at <socket> has no devmapper snapshotter` |
| `-firecracker` given, devmapper failed to load (no thin pool, bad config) | `containerd's devmapper snapshotter did not load: <containerd's reason>` |
| `-firecracker` given, vagabond-firecracker not serving | `vagabond-firecracker at <socket> does not answer: dialling vagabond-firecracker at <socket>: ...` |
| Bad `-log-level` | `invalid value "<value>" for flag -log-level: use debug, info, warn or error` |
| A telemetry flag refused | As for the server ([Telemetry](telemetry.md#flags)) |
| `-tls-ca`, `-tls-cert`, `-tls-key` partly set | `-tls-ca, -tls-cert and -tls-key go together: set all three or none` |
| `-tls-server-name` without the other three | `-tls-server-name needs -tls-ca, -tls-cert and -tls-key` |
| Certificate or key unreadable or mismatched | `loading the certificate <cert>: ...` |
| CA missing or not PEM | `loading the CA from <path>: ...` |
| Certificate without a common name | `the agent's certificate has no common name` |
| `-name` differs from the certificate | `-name "<name>" does not match the certificate's common name "<cn>"` |
| A `-server` address has no port | `Invalid -server address "<addr>": use host:port, such as 10.0.0.5:4748.` |

## Deployment

The agent needs root or equivalent: containerd's socket is root-owned, and
delegation writes to `/sys/fs/cgroup`.

### systemd

```ini
[Unit]
Description=Vagabond agent
After=network-online.target containerd.service
Wants=network-online.target
Requires=containerd.service

[Service]
ExecStart=/usr/local/bin/vagabond agent -server 10.0.0.5:4748 -pool homelab \
  -tls-ca /etc/vagabond/ca.pem -tls-cert /etc/vagabond/box1.pem -tls-key /etc/vagabond/box1-key.pem
Delegate=yes
CPUQuota=400%
MemoryMax=16G
KillMode=process
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

| Setting | Why |
|---|---|
| `Delegate=yes` | Lets the agent create and manage cgroups below the unit's. Without it, steps 4 to 6 of delegation fail. |
| `CPUQuota=`, `MemoryMax=` | Become the unit cgroup's `cpu.max` and `memory.max`, and so the node's capacity. Optional. |
| `KillMode=process` | Workload processes live in the unit's cgroup subtree. With the default `control-group`, stopping or restarting the unit kills every workload with it. |

With `-firecracker`, add `After=` and `Requires=` on vagabond-firecracker's
unit too, so the agent starts once the daemon serves
([Deployment](firecracker.md#deployment)).

### Container

The agent in a container drives the host's containerd, so workloads run on the
host, not inside the agent's container. They need a cgroup outside the
container's, made before the agent starts; it does not survive a reboot, so
make it at boot, before the agent:

```bash
mkdir -p /sys/fs/cgroup/vagabond
echo "+cpu +memory" > /sys/fs/cgroup/vagabond/cgroup.subtree_control
echo "400000 100000" > /sys/fs/cgroup/vagabond/cpu.max           # optional: 4 cores in all
echo $((16 * 1024 ** 3)) > /sys/fs/cgroup/vagabond/memory.max    # optional: 16 GiB in all
```

```bash
docker run -d --name vagabond-agent --restart unless-stopped \
  --privileged --cgroupns=host --network host --pid host \
  -v /run/containerd/containerd.sock:/run/containerd/containerd.sock \
  -v /var/lib/containerd:/var/lib/containerd:ro \
  -v /var/lib/vagabond:/var/lib/vagabond \
  -v /etc/vagabond:/etc/vagabond:ro \
  --cpus 4 --memory 16g \
  <image-with-vagabond> agent -server 10.0.0.5:4748 -pool homelab -cgroup-parent /vagabond \
    -tls-ca /etc/vagabond/ca.pem -tls-cert /etc/vagabond/box1.pem -tls-key /etc/vagabond/box1-key.pem
```

| Setting | Why |
|---|---|
| containerd socket mounted | The agent creates workloads through it. |
| `/var/lib/containerd` mounted read-only at the same path | Before each container is created, the agent mounts its image's root filesystem to read `/etc/group` for the user's groups. That mount's layers are host paths under containerd's root, so without it every submission fails `open /var/lib/containerd/io.containerd.snapshotter.v1.overlayfs/snapshots/<n>/fs: no such file or directory`. |
| `-cgroup-parent /vagabond` | Workloads go under the cgroup made above. Without it they go under the agent's own cgroup, which is the container's systemd scope, so stopping or recreating the container stops them: SIGTERM at once, then SIGKILL for any still running after systemd's stop timeout, 90 seconds by default. The cgroup must hold no processes and lie outside the container's scope; its `cpu.max` and `memory.max` cap the workloads' total ([Capacity](#capacity)). |
| `--cgroupns=host` | `/proc/self/cgroup` must show the host path of the container's cgroup: the agent reads its capacity along that path, and without `-cgroup-parent` places workloads under it. Otherwise the agent sees `/`, misses the container's limits, and without `-cgroup-parent` refuses to start. |
| `--privileged` | Mounts `/sys/fs/cgroup` writable, for delegation without `-cgroup-parent`, and lets the agent create network links and firewall rules. |
| `--network host` | Each container's link to the node, the containers' nftables table and the Docker rules belong on the host's network. Not needed with `-host-network`. |
| `--pid host` | The agent attaches each container through its process's `/proc/<pid>/ns/net`, a host pid. Not needed with `-host-network`. |
| `-data-dir` mounted at the same path | containerd on the host writes workload output to the path the agent names, and the agent reads it back from the same path. |
| `--cpus`, `--memory` | Become the container cgroup's limits, which the agent reads as the node's capacity. Optional. The kernel holds workloads to the `-cgroup-parent` cgroup's limits instead, so give it the same. |
| `/etc/vagabond` mounted read-only | The CA and the node's certificate and key. The node's name comes from the certificate, not the container's hostname, which is its ID and changes when the container is recreated. |
| With `-firecracker`: `--pid host` and `/dev` mounted | Each record keeps Firecracker's host pid, so a restarted daemon finds it, and the microVMs outlive the container; the devmapper devices the agent's snapshots appear as are made after the container started. amd64 images only. |

### Nomad

The agent has no Nomad-specific behaviour. As a Docker task it takes the
container settings above, with a prestart task making the workloads' cgroup
each time the job starts, a reboot included. `cpu_hard_limit` makes Nomad
write the task's `cpu` as the container's `cpu.max`, and `memory` becomes its
`memory.max`; the agent reads both as the node's capacity and logs it at
startup as `node read ... cpu=<millicores> memory=<MiB>`. Give the prestart
task's `cpu.max` and `memory.max` the same. The Docker driver's plugin
configuration must allow both: `allow_privileged = true` and
`volumes { enabled = true }`. Each Nomad client holds its own node certificate
at the `-tls-*` paths, and the node's name is the certificate's common name.

```hcl
job "vagabond-agent" {
  type = "system"

  group "agent" {
    task "cgroup" {
      driver = "docker"

      lifecycle {
        hook    = "prestart"
        sidecar = false
      }

      config {
        image      = "busybox:1.38.0"
        privileged = true
        cgroupns   = "host"
        command    = "sh"
        args = ["-ec", <<-EOT
          cg=/sys/fs/cgroup/vagabond
          mkdir -p "$cg"
          echo "+cpu +memory" > "$cg/cgroup.subtree_control"
          echo "400000 100000" > "$cg/cpu.max"
          echo $((8192 * 1024 * 1024)) > "$cg/memory.max"
        EOT
        ]
      }
    }

    task "agent" {
      driver = "docker"
      user   = "root" # containerd's socket is root's

      config {
        image          = "<image-with-vagabond>"
        network_mode   = "host"
        pid_mode       = "host"
        privileged     = true
        cgroupns       = "host"
        cpu_hard_limit = true

        args = [
          "agent",
          "-server", "10.0.0.5:4748",
          "-pool", "homelab",
          "-cgroup-parent", "/vagabond",
          "-tls-ca", "/etc/vagabond/ca.pem",
          "-tls-cert", "/etc/vagabond/node.pem",
          "-tls-key", "/etc/vagabond/node-key.pem",
        ]

        volumes = [
          "/run/containerd/containerd.sock:/run/containerd/containerd.sock",
          "/var/lib/containerd:/var/lib/containerd:ro",
          "/var/lib/vagabond:/var/lib/vagabond",
          "/etc/vagabond:/etc/vagabond:ro",
        ]
      }

      resources {
        cpu    = 4000
        memory = 8192
      }
    }
  }
}
```

As a `raw_exec` task the agent needs the same delegation as any process, and
`-cpu` and `-memory` when its cgroup chain carries no `cpu.max` or
`memory.max`.

### Server side

The server listens for agents on `agent_bind`, loopback-only by default. For
agents on other hosts, bind an address they can reach, with `agent_tls`:

```hcl
server {
  agent_bind = "10.0.0.5:4748"   # default "127.0.0.1:4748"

  agent_tls {
    cert = "/etc/vagabond/agents/server.pem"
    key  = "/etc/vagabond/agents/server-key.pem"
    ca   = "/etc/vagabond/agents/ca.pem"
  }
}
```

See [`agent_tls` block](configuration.md#agent_tls-block) and
[Security](#security). A listen failure stops the server with
`listening for agents on <addr>: ...`, an unreadable `agent_tls` certificate or
key with `loading the certificate <cert>: ...`, an unreadable CA with
`loading the CA from <path>: ...`, and an `agent_tls` block with no `ca` with
`Missing agent CA`. Shutdown closes the listener and every
agent session; agents log `lost the server` and keep dialing.

## Connection and reporting

The agent holds one connection to the server. On it, the agent registers its
node with `Node.Register`, and re-sends the same full report:

| When | Why |
|---|---|
| On connecting | The server learns the node and every workload it still holds. |
| After `Submit` starts a workload | Room taken. |
| After `Cancel` or `Release` | Room freed, workload gone. |
| Every 10 seconds | Catches a workload that finished on its own. Just before it, the agent stops each [service instance](#service-instances) that has gone idle. |

Signals are coalesced: several changes while a report is pending send one
report. A failed periodic report is logged as `reporting workloads failed` and not
retried; the next carries everything. The server answers every report with
the held workloads it has no use for, which the agent releases, and those to
cancel: once a drain's deadline has passed, and service instances whose
deployment is gone; see
[Releasing what nothing needs](#releasing-what-nothing-needs),
[Draining a node](#draining-a-node) and
[Service instances](#service-instances).

The connection closing is the only liveness signal; there is no heartbeat of
Vagabond's own. yamux runs with its defaults on both sides: each pings the
other every 30 s and closes the session when a ping goes unanswered for 10 s,
so a peer that vanishes is noticed within about 40 s. A stream the peer does
not acknowledge within 75 s also closes the session. TCP keepalives are Go's
defaults. When the session closes, the server removes the node
(`node disconnected`) and the agent dials again.

**Reconnect backoff:**

| Setting | Value |
|---|---|
| First wait | 1 s |
| Growth | doubles per failed attempt |
| Maximum | 30 s |
| Reset | to 1 s after a session that registered and later dropped |

A dial or first registration that fails logs
`connecting to the server failed error=... retry_in=<wait>`. A session that
was up and dropped logs `lost the server`. A dial, TLS handshake included,
gives up after 10 s.

The server records each node as it arrives (`node registered node=... pool=...
address=... cpu=... memory=... held=<n>`). Later reports from the same
connection update the node silently. A report under a connected name from a
new connection closes the old connection and replaces it. A replacement, where
the new connection registers while the old one is still open, logs neither
`node registered` nor `node disconnected`.

Agent reporting is one of the loops listed in
[Background services](background-services.md).

### Several servers

With several `-server` addresses, the agent stays connected to one at a time.
Each attempt tries the addresses in order, starting with the last one that
answered, and connects to the first that does; only when none answers does it
count as a failed attempt and back off. So when its server goes away, the
agent connects to the next a second later, plus up to 10 s for each address
that does not answer. Its workloads keep running throughout.

```text
level=WARN msg="lost the server" component=agent server_addr=10.0.0.5:4748,10.0.0.6:4748 node=box1
level=INFO msg=connected component=agent server_addr=10.0.0.5:4748,10.0.0.6:4748 node=box1 pool=homelab connected_to=10.0.0.6:4748
```

List every server joined together, so that each can reach the node whichever
one it is connected to ([Multiple servers](deployment.md#multiple-servers)).
Without `join`, the node is used only by the server it is connected to.

### Executor health

Every report first checks each executor the agent runs, then asks it what it
holds. The two calls together have 5 seconds.

| Executor | Check |
|---|---|
| `containerd` | containerd answers, and its snapshotter can mount images ID-mapped, unless `-no-userns` |
| `firecracker` | containerd's devmapper snapshotter is loaded, and vagabond-firecracker answers |

An executor that fails either call is reported unavailable, with the error as
the reason:

- The server places no new workload on it. The node stays a member of its
  pool's other providers, so a node running both executors keeps taking work
  on the one that answers.
- Workloads already on it are left alone. Calls about them still go to the
  executor, and fail while it cannot be reached.
- What it held when last read stays in the report, so its room stays counted
  and the server releases none of its workloads.
- `node status` marks it ([Node status](#node-status)), and the agent's health
  answers 503 ([Health endpoint](#health-endpoint)).
- The agent logs it once when the executor stops answering and once when it
  answers again, not on every report:

```text
level=WARN msg="executor unavailable, no new workloads are placed on it" component=agent node=box1 executor=firecracker error="asking containerd at /run/containerd/containerd.sock for its plugins: ... timeout"
level=INFO msg="executor available again" component=agent node=box1 executor=firecracker
```

The check runs with each report, so every 10 seconds at most, and only while
the agent is connected to a server. While it is not, nothing is placed on the
node, and the health endpoint keeps the last check's answer. An executor that
does not answer at startup stops the agent instead
([Startup errors](#startup-errors)).

#### Health endpoint

With `-telemetry-bind`, the agent serves `GET /v1/health` on that address,
beside `/metrics`, with no token or certificate.

```shell
$ curl -s http://10.0.0.21:4750/v1/health
{"Unavailable":{}}
```

With an executor unavailable, the same request answers 503:

```shell
$ curl -s http://10.0.0.21:4750/v1/health
{"Unavailable":{"firecracker":"asking containerd at /run/containerd/containerd.sock for its plugins: ... timeout"}}
```

| Status | When |
|---|---|
| 200 | Every executor passed its last check |
| 503 | One or more did not; `Unavailable` names each with its reason |

Restarting the agent is left to its supervisor. An agent that has lost its
view of containerd's socket, or the mounts of its container, recovers only on
a restart, so point a check at this route. Under Nomad, a `check_restart` on
the agent's service restarts the task once the check has failed `limit`
times in a row, here after about a minute:

```hcl
group "agent" {
  network {
    port "telemetry" {
      static = 4750
    }
  }

  task "agent" {
    service {
      name = "vagabond-agent"
      port = "telemetry"

      check {
        type     = "http"
        path     = "/v1/health"
        interval = "15s"
        timeout  = "2s"

        check_restart {
          limit = 4
          grace = "1m"
        }
      }
    }
  }
}
```

The agent's args then include `"-telemetry-bind", "0.0.0.0:4750"`.

## Pools

![A task needing amd64 and 4 GiB is admitted against each node of the homelab pool on its own. box2 is arm64 and is rejected. box1 and box3 are admitted, and the task is placed on box3, which has the most free memory.](assets/pool.svg)

### Declaring a provider

A provider of type `containerd` or `firecracker` on the server runs work on
the nodes that joined its pool and run its executor: containers on a
`containerd` provider, microVMs on a `firecracker` one. Both take the same
settings.

```hcl
provider "homelab" {
  type = "containerd"

  config {
    pool      = "homelab"
    placement = "spread"
  }
}

provider "homelab-vm" {
  type = "firecracker"

  config {
    pool = "homelab"
  }
}
```

| Setting | Default | Meaning |
|---|---|---|
| `pool` | The provider's label | The agents it draws on: those started with `-pool <pool>` |
| `placement` | `spread` | How its nodes are ordered among equally scored candidates: `spread` puts the most free memory first, `pack` the least |
| `idle` | `"5m"` | How long a [service](services.md)'s instance may go without a request before its agent stops it. The proxy also bills an instance for this long after its last request ([Service instances](#service-instances)) |

- The `config` block is optional. `credentials` are resolved but unused. It
  accepts the provider-level settings every provider does, such as quota
  `pool` blocks and `meta`; see
  [`provider` block](configuration.md#provider-block).
- Any other `placement` fails with the diagnostic `Unknown placement`:
  `Provider "<name>" sets placement to "<value>"; it is "spread" or "pack".`
- An `idle` that is not a duration, is negative or is zero fails with the
  diagnostic `Invalid idle`:
  `Provider "<name>" sets idle to "<value>"; give a positive duration such as "5m".`
- Only `vagabond server` can build one. Loading one elsewhere fails with the
  diagnostic `Agent nodes without a server`:
  `Provider "<name>" runs on agent nodes, which only vagabond server can reach.`
- `pool` defaults to the label, so a second provider on one pool, as
  `homelab-vm` above, sets it.
- With no connected node in its pool that runs its executor and can reach it
  (see [Executor health](#executor-health)), the provider is unhealthy
  (`no node in pool "<pool>" has <type> available`) and admission rejects it
  with `provider-unhealthy`. At server start this appears as
  `Some providers did not answer: ...`, which does not stop the server.
- An agent whose `-pool` no provider draws on still connects and appears in
  `node status`, but receives no work.
- Two providers may draw on one pool. A node's room is counted once, whichever
  provider places work on it, so a node running both executors shares its
  room between its containers and its microVMs.

### Joining

```bash
vagabond agent -server 10.0.0.5:4748 -pool homelab -label gpu=yes -label rack=a \
  -tls-ca /etc/vagabond/ca.pem -tls-cert /etc/vagabond/box1.pem -tls-key /etc/vagabond/box1-key.pem
```

A pool's membership is read live on every plan, not from the periodic
refresh: a node is schedulable as soon as it registers, and gone as soon as
its connection closes.

### Node attributes

Each node is one member of the provider, with its own capability snapshot:

| Attribute | Value |
|---|---|
| `provider.drivers` | `container` |
| `provider.architecture` | The agent binary's `GOARCH`, e.g. `amd64`, `arm64` |
| `provider.max_cpu` | Room left after the executor's overhead, millicores; `0` when full |
| `provider.max_memory` | The most one more workload can declare in the room left, after the executor's overhead, MiB; `0` when full |
| `provider.internet` | `true` |
| `provider.private_network` | `true`; a workload reaches the node's private networks only when its task sets `network.private` |
| `provider.arbitrary_images` | `true` |
| `provider.files` | `true`: the executor places the files a task's templates write, under `/local` and `/secrets` |
| `provider.services` | `true` when the node's executor serves requests: always on a `firecracker` provider, and on a `containerd` one unless the agent runs with `-host-network`. A service's task is rejected `service-unsupported` on a node where it is `false` |
| `provider.caches` | `true` on a `containerd` provider, which restores and saves a task's [cache](job-specification.md#cache-block); `false` on a `firecracker` one, where the task runs without it |
| `provider.isolation` | `container` on a `containerd` provider, `vm` on a `firecracker` one |
| `provider.estimated_cost` | `0` |
| `node.label.<key>` | Each `-label` |

No `provider.max_duration` is published: a node sets no duration limit.
A provider's `meta` and quota are the provider's, shared by every node.

```hcl
constraint {
  attribute = "node.label.gpu"
  operator  = "="
  value     = "yes"
}
```

See [Attributes](job-specification.md#attributes).

### Admission

Each node is judged on its own, as if it were the whole provider, with its
own snapshot, labels and operator state (`node-disabled` once
[disabled or drained](#draining-a-node)) plus the provider's quota, `meta`,
health and the job's allowlist. Every node that passes every check is a candidate of its
own. A task needing `arm64` and 8 GiB is not admitted because one node is
`arm64` and another has 8 GiB free.

When no node passes, the provider is rejected with the reason code of the
node that failed the fewest checks, ties to the first by name, its detail
prefixed `closest node <name>: `.

See [Admission](scheduling.md#admission) and
[Reason codes](scheduling.md#reason-codes).

### Placement

Ranking scores each node with its own labels, so a `node.label.*` affinity
puts the nodes carrying the label first ([Ranking](scheduling.md#ranking)).
Among equally scored candidates a provider's nodes keep its `placement`
order, ties to the first by name. `job plan` lists each node as
`<provider>/<node>`.

Dispatch takes the candidates in rank order. For a node:

1. Reserve the task's quota on the provider.
2. Reserve room on the node, in one locked step against the node's room,
   sized from the task's `resources` with **1000 millicores** for an unset or
   zero `cpu` and **1024 MiB** for an unset or zero `memory`, plus the
   overhead the node registered for the provider's executor: none for
   containerd; for a microVM, `--vmm-overhead` of memory and 4 MiB per GiB of
   its memory for page tables, rounded up. A node with too
   little room left, or no longer connected, is refused: the quota is given
   back, nothing is recorded, no attempt is spent, and dispatch goes on to the
   next candidate, another node or another provider.
3. Record the execution with its node.
4. Send `Submit` to the node.

Every later call for the execution goes to the node its record names, after a
server restart as before it.

### Room

A node's room is:

```text
capacity - sum(what running workloads take) - sum(unexpired reservations not yet reported)
```

- What a workload takes is its declared size plus its executor's overhead,
  not live usage. Each workload is capped at that, so the sum is what the node
  can be asked for at once.
- A workload that has ended is held until released but no longer counts; a
  microVM counts until its Firecracker has exited.
- A workload not yet started counts as running.
- The agent and the server count room the same way, from the same reports.

### Reservations

A reservation holds room between placing a workload and the node reporting
it, so two dispatches on the same server cannot both take the last room.

| Event | Effect |
|---|---|
| Node reports holding the execution | Reservation dropped (the node's report covers it) |
| 2 minutes pass | Reservation dropped |
| Task does not translate, node refuses, or `Submit` fails | Reservation dropped |
| Execution released | Reservation dropped |

Reservations are in memory, per server process.

### Refusal and retry

The agent checks room itself, holding a lock to verify capacity and record an
in-flight reservation before starting the workload outside the lock: its
running and reserved workloads' declared sizes plus the new one must fit
capacity, and the reservation is dropped when Submit returns. A concurrent
submission for the same execution waits for the in-flight one to finish; a
resubmission of an execution the agent already holds always fits and starts
nothing new.

| Answer | Server does |
|---|---|
| `ResourceExhausted` (`the node has <cpu> millicores and <mem> MiB free; the workload needs <cpu> and <mem>`) | Drops the reservation; infrastructure failure `node <name>: rpc error: code = ResourceExhausted desc = ...`. |
| `FailedPrecondition` (`the node has no such executor: "<name>"`) | Drops the reservation; infrastructure failure, as for a node gone. |
| `InvalidArgument` (`invalid workload: image "<ref>": ...`, or `invalid workload: pulling <ref>: ...: not found` for an image its registry does not have) | Drops the reservation; internal failure `node <name>: ...`. No node could run it, so it is not sent anywhere else. |
| Any other error | Drops the reservation; infrastructure failure `node <name>: ...`. |
| Node disconnected between reserving and sending | Drops the reservation; infrastructure failure `node <name> is not connected`. |
| Task names no `image`, or its `env` or `timeout` does not evaluate | Drops the reservation; internal failure `task "<name>" names no image`, `task "<name>" env: ...` or `task "<name>" timeout: ...`, before anything is sent. Not sent anywhere else. |

The server's own room count normally refuses first, at
[Placement](#placement), without spending an attempt. An infrastructure
failure from `Submit` is a spent attempt: dispatch goes on to the next
candidate only when the task's `retry` block allows rerouting; see
[Dispatch](dispatch.md).

**Sizing in admission:** each node publishes the 1000 millicore / 1024 MiB
default as its default size, so admission checks a task that declares no
resources at the size placement will use. A full node publishes zero room and
is rejected with `resources-exceeded`.

### Node leaving mid-run

While a node is not connected, its executions cannot be asked about:

| Call | While the node is not connected |
|---|---|
| Status, Result, Cancel, StreamLogs | Infrastructure failure `node <name> is not connected` |
| Release | Succeeds without calling the node, which is told when it returns |

The runner records the failed Status as `lost` and answers the attempt, so
the task can reroute. `lost` is not terminal: the runner keeps polling, and
the execution keeps its charge and stays unreleased for as long as the node is
away, after a server restart as before it, since the record names the node. A
node that reconnects, to the same server or to one
[joined](deployment.md#multiple-servers) to it, reports its workloads, and
they finish normally. One that
never does is `failed` 24 hours after it became `lost`, charged as reserved
([Lost executions](dispatch.md#lost-executions)), and released.

### Releasing what nothing needs

Every report is answered with the held workloads the server has no use for,
and the agent releases each as its executor's `Release` does
([containerd](containerd.md#release), [Firecracker](firecracker.md#release)):

- one whose execution is released
- one no execution was recorded under, or whose ID is no execution's
- a [service instance](#service-instances) that has stopped

A workload whose record the store cannot read is kept, so a server that
cannot reach its store releases nothing. A release stops a workload still
running, so an instance the agent no longer knows as one, after a restart,
is stopped and removed as no execution's. The agent logs
`released a workload the server has no use for execution=<id>`; a failed one
warns `releasing a workload the server has no use for` and is answered again on
the next report.

### Draining a node

To take a node out for maintenance without its workloads going `lost`, drain
it before stopping its agent:

```shell
$ vagabond node drain -deadline 30m box1
Node "box1" is draining: workloads still running at 2026-09-28 14:32:11Z (in 30m0s) will be stopped.
```

From then on admission rejects the node as `node-disabled`, and the rest of
the pool takes new work. Its workloads keep running until the deadline. After
it, the answer to each report names the workloads whose executions have not
ended, and the agent cancels each one that is still running. It checks the
workload's status first, so one that ended in the meantime keeps its outcome.
A cancelled workload ends `cancelled`, which its runner takes as no answer
from the provider, so the job takes its next attempt elsewhere when its
`retry` block sets `reroute = true`.

`node status` shows the node `draining` while it still runs workloads and
`disabled` once they are gone; stop the agent then. The node stays disabled
across the agent's restarts until `vagabond node enable box1`. To stop new
work without cancelling anything, use `vagabond node disable box1` instead.
See [`node drain`](cli.md#node-drain).

The agent logs `cancelled a workload the server stopped execution_id=<id>`; a
failed cancel warns `cancelling a workload the server stopped failed` and is
answered again on the next report. The same lines log the cancel of a
[service instance](#service-instances) whose deployment is gone or `removing`.

## Workloads

Each workload runs on the executor its provider's type names:

| Provider type | Executor | Runs each workload |
|---|---|---|
| `containerd` | [containerd](containerd.md) | As a container on the node's containerd, sharing its kernel and network |
| `firecracker` | [Firecracker](firecracker.md) | In a Firecracker microVM with its own kernel, behind NAT |

Every executor keeps the same contract, which the server relies on:

| | Every executor |
|---|---|
| Idempotency | The execution ID: a second `Submit` of a held execution starts nothing |
| States | `accepted` until started, `running`, then `succeeded`, `failed` or `cancelled`; one gone after it started, without an exit, ends `failed` with no exit code |
| Output | Standard output and error together, the last `-max-log-mib` of it kept until `Release`, read from any byte offset; a read from before the kept part begins where that part does |
| Timeout | Measured from the saved start: `SIGTERM`, then `SIGKILL` 10 seconds later; ends `failed` |
| Cancel | `SIGTERM`, then `SIGKILL` 10 seconds later; ends `cancelled` whatever the exit |
| Release | Deletes everything kept for it, stopping it first if it still runs; one not held is released already |
| Address | A workload with a network of its own reports the address it listens at on the node, where the agent reaches a [service instance](#service-instances) |
| Images | Pulled on every `Submit`, which resolves the tag against the registry and downloads only layers the node lacks. One no container names and no submission has pulled within `-image-retention` is removed within the hour, its content and snapshots with it ([Image cleanup](background-services.md#image-cleanup)) |
| Restarts | Workloads outlive the agent, which finds them again when it starts |

How each executor keeps it, and where it differs, is on its own page. A
microVM differs from a container in its own kernel, its network behind NAT,
its memory charged with Firecracker's overhead, and a workload that is not
PID 1, so `SIGTERM` ends a plain `sh -c` at once with 143.

### Cache copies

A `containerd` node restores and saves tasks'
[caches](job-specification.md#cache-block) through URLs the server signs, and
keeps a copy of every archive it downloads or uploads, so the next workload on
the node restoring the same cache skips the download
([Caches](containerd.md#caches)).

```text
<data-dir>/caches/
  copies/    one archive per cache, named for the SHA-256 of the bucket's host and the object's path
  staging/   downloads, uploads and caches being saved; emptied when the agent starts
```

- **Limit:** after each copy is added, the least recently used go until the
  rest fit `-cache-max-mib`, 5120 MiB by default. The copy just added is
  never removed, so `0` keeps only the copy last used. Restoring from a copy
  counts as a use.
- **Reuse:** a copy stands for its object for as long as the node has it,
  since a saved key is never written again. A cache the server deleted after
  `max_age` and a later run saved again under the same key is restored from
  the node's older copy until that copy is evicted.
- **Disk:** a save moves the cache directories under
  `<data-dir>/caches/staging` and needs room for their archive beside them
  until the upload ends. `<data-dir>/caches` and `<data-dir>/files` must be
  on one filesystem, as they are by default.
- **No credentials:** the node holds no bucket keys. Each URL reads or writes
  one object, and stops working when the server's signature expires.

## Service instances

A [service](services.md) deployed to a `containerd` or `firecracker`
provider runs as instances on the pool's nodes. The server starts one when a
request finds no instance with room, up to the service's `max_instances`,
placing it as it places an execution: admission and ranking over the
provider's nodes, then room reserved on the first node with enough
([Placement](#placement)). The agent receives it as any workload, through
`Submit`, with the deployment it serves, the port it listens on and the
provider's `idle`.

| | Service instance |
|---|---|
| Executors | Those that serve: `firecracker` always; `containerd` unless the agent runs with `-host-network`, where instances would contend for one port on the node. A node whose executor does not serve is rejected for a service with `service-unsupported` |
| Room | Taken and freed as any workload's, its declared size plus the executor's overhead. `node status` counts a running instance among `WORKLOADS` |
| Record | In the agent's memory only: which held workloads are instances, the deployment each serves, its port, its open tunnels and when the last one closed. No execution record is written, so `execution list` does not show it |
| Report | Each instance in `Node.Register`'s `held[]` carries `deployment_id`. The server counts the running ones into a deployment's `Instances` ([Read a job](api.md#read-a-job)) |
| Idle stop | Every 10 seconds, before reporting, the agent stops each instance with no tunnel open that has gone `idle` since its last tunnel closed, or since it started, as `Cancel` stops a workload |

**Tunnels.** Requests reach an instance through tunnels: raw streams the
server opens on the agent's connection, beside the gRPC streams. The agent
connects each one to the instance's address and port, 5 seconds at most to
connect, then copies bytes both ways until either side closes. The address is
the container's own on its network ([Networking](containerd.md#networking)),
or the microVM guest's on its `/30`, which vagabond-firecracker reports in
`Status` ([Networking](firecracker.md#networking)). No port is published on
the node, and the node needs no inbound port for it. A tunnel for a workload
the agent does not hold as an instance, or one it cannot connect, is refused
with the reason, such as `no instance <id> on this node`, which the server
counts as the provider failing to answer. The server keeps idle connections
to an instance for half the pool's `idle` at most, so a connection left open
never keeps an instance from stopping.

**What the server answers for instances:**

| Instance | Answer |
|---|---|
| Stopped, idle or otherwise | Release it |
| Running, its deployment `removing` or gone | Cancel it |
| Running past its node's drain deadline | Cancel it |
| Running, its deployment live | Keep it |
| The store cannot list deployments | Keep it, whatever its state |

An instance stopped by its agent, cancelled or released starts again only
when a request needs one. The record does not survive the agent: after a
restart its instances report no deployment, so the server answers them as
workloads of no execution and the agent releases them, running or not, and
the next request starts a new one. Until the node's next report shows an
instance gone, a request sent to it is refused at the tunnel, which the proxy
takes as the provider failing to answer.

**Logs:** info `stopped an idle service instance` with `execution_id`; warn
`stopping an idle service instance failed` with `execution_id` and `error`. A
cancel the server answers with logs `cancelled a workload the server stopped`
([Draining a node](#draining-a-node)). An instance that failed to stop is
tried again on the next report.

## Node status

`vagabond node status` lists the nodes connected to the server now, sorted by
name.

```shell
$ vagabond node status
NAME  POOL     STATUS   ADDRESS          ARCH   EXECUTORS               CPU USED    MEMORY USED    WORKLOADS  CONNECTED
box1  homelab  enabled  10.0.0.21:51234  amd64  containerd,firecracker  1500/4000m  2048/12288MiB  2          2026-09-28 14:02:11Z
box3  homelab  enabled  10.0.0.23:40112  arm64  containerd              0/8000m     0/15872MiB     0          2026-09-28 14:05:47Z
```

| Column | Meaning |
|---|---|
| `STATUS` | `enabled`, `disabled`, or `draining`; see [Draining a node](#draining-a-node) |
| `ADDRESS` | Where the agent connected from |
| `EXECUTORS` | What the node runs workloads with; one the agent cannot reach reads `<name>(unavailable)` ([Executor health](#executor-health)) |
| `CPU USED`, `MEMORY USED` | What running workloads take and the server's reservations / capacity |
| `WORKLOADS` | Running workloads |
| `CONNECTED` | When this connection registered, UTC |

Under the table, one line per unavailable executor gives its reason:

```text
box1: firecracker is unavailable: asking containerd at /run/containerd/containerd.sock for its plugins: ... timeout
```

With no nodes it prints `No agent nodes are connected.`. Used figures are as
of the node's last report, plus the server's reservations not yet in it. The
server is read from `-address`, then `$VAGABOND_ADDR`, then
`http://127.0.0.1:4747`.

The same data is `GET /v1/nodes`; see [List nodes](api.md#list-nodes).

## Protocol

One TCP connection from agent to server, multiplexed with yamux. Each side
serves gRPC on the streams the other opens, so the server calls the agent
without the agent listening on anything. The server also opens
[tunnels](#tunnels) on it, raw streams to a service's instances outside
gRPC.

![The agent dials one mutual TLS connection to the server, multiplexed with yamux, and presents a certificate whose common name is its node name. The agent calls the server's Node service to register under that name and its executors; the server calls the agent's AgentExecutions service to run workloads. The agent starts each workload on the node's containerd, or through vagabond-firecracker in a microVM, inside the agent's cgroup.](assets/agent-connection.svg)

Interactive version, with notes on each component:
[Agents and pools](https://vagabond.munchbox.cc/diagrams/agents/).

Package `vagabond.agent.v1`, defined in `internal/agentrpc/agent.proto`;
regenerate with `make generate`.

| Service | Served by | Called by |
|---|---|---|
| `Node` | server | agent |
| `AgentExecutions` | agent | server |

### RPCs

| RPC | Request | Response |
|---|---|---|
| `Node.Register` | `name`, `pool`, `labels`, `architecture`, `capacity` (cpu, memory), `version`, `held[]` (execution ID, what it takes, running, and on a service instance `deployment_id`), `executors[]` (`name`, `overhead`, `serves`, `unavailable`, `caches`). Field 6, `runtimes`, is reserved | `release[]`: held execution IDs to release, empty when the server cannot tell; `cancel[]`: held execution IDs to cancel unless they have ended, those a drain's deadline overran and service instances whose deployment is gone |
| `AgentExecutions.Submit` | `execution_id`, `workload`: `image`, `command`, `args`, `env`, `working_dir`, `resources`, `timeout`, `executor`, `private_network`, `files`, `cache` (`paths`, `key`, `restored`, `restore_url`, `save_url`) for a task with a cache the server resolved, and on a service instance `service` (`deployment_id`, `port`, `idle`). Field 8, `runtime`, is reserved | `state`, `provider_id` |
| `AgentExecutions.Status` | `execution_id` | `state`, `provider_id`, `started_at`, `ended_at`, `address`: on a `firecracker` workload the guest's address, as vagabond-firecracker reports it; empty on a `containerd` one, whose address the agent reads from the container's labels |
| `AgentExecutions.Result` | `execution_id` | `exit_code` (unset if never exited), `duration`. Fields 3 and 4, which carried a tail of the output, are reserved |
| `AgentExecutions.Cancel` | `execution_id` | empty |
| `AgentExecutions.Release` | `execution_id` | empty |
| `AgentExecutions.StreamLogs` | `execution_id`, `offset` (bytes the server already has) | stream of `data` chunks from `offset`, polled every 250 ms until the workload ends or is released |

States travel as their names (`accepted`, `running`, `succeeded`, ...), and
the server refuses a name it does not know rather than record it. `executor`
is the provider's type, and names the executor that runs the workload.
`provider_id` from the agent is the execution ID, recorded as the execution's
provider ID; the node is recorded apart. Upgrade the server and its agents
together: a server from this release offers work only to nodes that register
executors, and an older agent refuses a workload naming one.

### Status codes

| Code | Returned by the agent when | Server maps it to |
|---|---|---|
| `ResourceExhausted` | `Submit` does not fit the node's room | Infrastructure failure ([Refusal and retry](#refusal-and-retry)) |
| `FailedPrecondition` | `Submit` names an executor the node does not run | Infrastructure failure |
| `InvalidArgument` | `Submit` of a workload no node could run: an image reference that does not parse, or an image its registry does not have | Internal failure, not rerouted |
| `NotFound` | No executor on the node holds the execution (`Status`, `Result`, `Cancel`, `StreamLogs`) | Unknown execution |
| `Internal` | Any other executor error: an image pull that fails otherwise, container create, a daemon not answering, `Result` before the workload finished | Infrastructure failure |
| Transport errors | Connection dropped mid-call | Infrastructure failure |
| `Canceled`, `DeadlineExceeded` | The server's call ended first, including a `Submit` waiting on another in flight for the same execution | Infrastructure failure |

A panic in a handler on either side, the agent's or the server's `Node`
service, answers `Internal` (`internal error in <method>`) and is logged at
error with its stack; the session and the process carry on.

### Tunnels

A tunnel is a stream the server opens on the session to reach one
[service instance](#service-instances). The agent tells it from a gRPC stream
by its first 4 bytes:

| Step | Bytes |
|---|---|
| The server opens a stream and writes | `VGT1`, then the instance's execution ID, its length before it in 2 bytes, big-endian |
| The agent connects to the instance and answers | A 2-byte length and text: empty once connected, otherwise why it could not connect |
| Then | Bytes copied both ways until either side closes, then both are closed |

- Every stream that does not start with `VGT1` goes to the gRPC server.
- A stream that sends fewer than 4 bytes within 10 seconds is closed.
- The server takes no tunnels from its agents; one opened there is refused
  with `this side takes no tunnels`.
- The request that needs a tunnel bounds how long opening it may take. Once
  open, a tunnel lasts as long as the connection the server carries over it.
- An agent from before tunnels registers no executor that serves, so no
  instance is placed on its node.

## Security

| `agent_bind` | Agent connection | Who can register |
|---|---|---|
| Loopback: `localhost`, `127.0.0.0/8`, `::1` (default `127.0.0.1:4748`) | Plain TCP, or mutual TLS with `agent_tls` | Local agents, under any name |
| Anything else, including an empty host such as `:4748` | Mutual TLS. Without `agent_tls` the server refuses to start: `agent_bind <addr> is reachable beyond this machine: add an agent_tls block to the server block so agents must present a certificate, or bind to 127.0.0.1` | Agents with a certificate the CA signed, under its common name |

With mutual TLS:

- Both sides require TLS 1.3.
- The server gives each handshake 10 s. One that fails or does not finish is
  dropped and logged as `agent connection failed remote_addr=... error="TLS with <addr>: ..."`.
- The server presents its certificate and requires one from every agent,
  signed by `agent_tls.ca`. A connection without a certificate, or with one
  from another CA, fails the handshake and never registers.
- The node name is the certificate's common name. `-name` defaults to it, and
  the agent refuses to start with a `-name` that differs. The server refuses a
  registration under any other name with `PermissionDenied`, so only the
  holder of a node's certificate can replace it.
- The agent verifies the server's certificate against `-tls-ca`, for the name
  in `-tls-server-name` or the host of the `-server` address it dialled.
- A handshake the agent cannot complete is a failed dial, retried with backoff
  and logged as `connecting to the server failed ... error="TLS with <addr>: ..."`.

The server calls agents only over connections agents opened. Agents listen on
nothing.

### Certificates

One CA signs the server's agent-listener certificate and every agent's. Keep it
for agents only: API client certificates come from another CA, since a client
certificate this CA signed could register as a node named for it. See
[Deployment](deployment.md#network-exposure). With `openssl`:

```bash
# CA, kept off the nodes.
openssl req -x509 -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
  -keyout ca-key.pem -out ca.pem -days 3650 -subj "/CN=vagabond agents CA"

# Server: the name agents dial must be a SAN.
openssl req -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
  -keyout server-key.pem -out server.csr -subj "/CN=vagabond server"
openssl x509 -req -in server.csr -CA ca.pem -CAkey ca-key.pem -CAcreateserial \
  -out server.pem -days 825 \
  -extfile <(printf "subjectAltName=IP:10.0.0.5,DNS:vagabond.internal\nextendedKeyUsage=serverAuth")

# One per node: the common name is the node's name.
openssl req -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
  -keyout box1-key.pem -out box1.csr -subj "/CN=box1"
openssl x509 -req -in box1.csr -CA ca.pem -CAkey ca-key.pem -CAcreateserial \
  -out box1.pem -days 825 -extfile <(printf "extendedKeyUsage=clientAuth")
```

Server:

```hcl
server {
  agent_bind = "0.0.0.0:4748"

  agent_tls {
    cert = "/etc/vagabond/agents/server.pem"
    key  = "/etc/vagabond/agents/server-key.pem"
    ca   = "/etc/vagabond/agents/ca.pem"
  }
}
```

Agent:

```bash
vagabond agent -server 10.0.0.5:4748 -pool homelab \
  -tls-ca /etc/vagabond/ca.pem \
  -tls-cert /etc/vagabond/box1.pem \
  -tls-key /etc/vagabond/box1-key.pem
```

- Keep `ca-key.pem` off the server and the nodes; it mints node identities.
- The agent's `-tls-*` flags are not read from `$VAGABOND_TLS_*`; those are for
  the client commands, whose certificates come from the API's CA.
- `SIGHUP` reads the certificate and key again, on the agent and on the server
  ([Reloading](configuration.md#reloading)). The agent's open session carries
  on, and its next connection presents the new pair. A pair that cannot be
  read, or that names another common name, is refused and the pair before
  kept, logged at warn as `reloading the certificate failed` with `error`; one
  that takes logs info `reloaded the certificate`. The CA is read once at
  startup.
- Under Nomad, render the certificate and key with `change_mode = "signal"`
  and `change_signal = "SIGHUP"`, so a renewal restarts neither side.
- There is no revocation list. To remove a node's access, issue new
  certificates from a new CA.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `connecting to the server failed ... error="dialing <addr>: ... connection refused"` repeating | Server not listening there, or `agent_bind` still loopback | Set `agent_bind` to a reachable address; check `-server`. |
| Agent exits at startup: `the CNI plugin ptp: ... no such file or directory` | `-cni-path` holds no plugins: a binary outside the image, or a changed `-cni-path` | Install `ptp`, `host-local` and `loopback` from [containernetworking/plugins](https://github.com/containernetworking/plugins/releases) there, or run with `-host-network`, whose containers host no services. |
| A job's workload cannot reach a service on the LAN or the node | Containers and microVMs reach only the internet unless the task asks ([Networking](containerd.md#networking)) | Set `network { private = true }` in the task. |
| A workload fails with `Operation not permitted` where it worked as root before, as `ping` does | Containers keep eight capabilities and gain no privileges ([Hardening](containerd.md#hardening)) | Add the capability it needs with `-cap-add`, such as `-cap-add NET_RAW` for `ping`. |
| Submissions fail with `attaching <id> to its network: ...` | The agent in a container without `--pid host`, or the pool used up | Run it with `--pid host`; widen `-container-pool`. |
| Node absent from `node status` | Agent not connected; see its log | |
| Node listed, jobs never placed on it; plan shows `provider-unhealthy` or no node | `-pool` does not match the provider's `pool`, or the node does not run the provider's executor (see `EXECUTORS` in `node status`) | Match the names; start the agent with `-firecracker` for a `firecracker` provider. |
| Agent logs `executor unavailable ...`; `node status` shows `<name>(unavailable)` and no new work goes to that executor | The agent cannot reach containerd or vagabond-firecracker: a stopped daemon, or an agent container that has lost its mounts, so its socket path is gone | Check the daemon answers on the host; if it does, restart the agent, or let a check on its [health](#health-endpoint) restart it. |
| Agent exits at startup: `vagabond-firecracker at <socket> does not answer` | The daemon not running, or not yet serving | Start vagabond-firecracker first; under systemd, order the agent after it. |
| Agent exits at startup: `has no devmapper snapshotter` or `devmapper snapshotter did not load` | containerd lacks a working devmapper thin pool | Configure one ([containerd's devmapper guide](https://github.com/containerd/containerd/blob/main/docs/snapshotters/devmapper.md)). |
| `closest node <name>: ...` in plan | No node passes admission | Read the reason; check `node.label.*` constraints and free room. |
| A service's plan rejects a `containerd` provider with `service-unsupported` | Its nodes' agents run with `-host-network`, whose containers host no services | Run those agents without `-host-network`, or deploy the service to a `firecracker` provider. |
| Dispatch reports `no node in pool "<pool>" has room for ...` | Every admitted node full, or reservations pending | Wait for work to finish or add capacity. Reservations expire after 2 minutes. |
| Two agents alternate in `node status`, both logging `lost the server` | Same `-name` on two hosts. The server logs nothing while they alternate. | Give each a unique `-name`. |
| Agent logs `connecting to the server failed ... registering: rpc error: code = Unavailable ...`; server logs `agent connection failed ... tls: first record does not look like a TLS handshake` | Agent started without `-tls-*` against a server with `agent_tls` | Pass `-tls-ca`, `-tls-cert` and `-tls-key`. |
| Node disk fills under containerd's root | Images in use, or pulled within `-image-retention`, are kept; with `-image-retention 0`, none is ever removed | Lower `-image-retention`, or remove one at once with `ctr -n vagabond images rm <ref>` (`-n vagabond-firecracker` for a microVM's). |
| `removing unused images failed` every hour | containerd refused a removal; the error names the image | The rest are still removed; the image is tried again the next hour. |
| `trimming a workload's output failed error=... operation not supported` every 10 seconds | `-data-dir` is on a filesystem that cannot free part of a file, so logs grow until `Release` | Put `-data-dir` on ext4, XFS, btrfs or tmpfs. |
| `cannot manage cgroups under ...` at startup | cgroup not delegated | `Delegate=yes`, or privileged container with `--cgroupns=host`. |
| `the agent's cgroup is the root` at startup | Container without `--cgroupns=host` | Add it, or pass `-cgroup-parent`. |
| Workloads die when the agent restarts under systemd | `KillMode=control-group` kills the unit's subtree | `KillMode=process`. |
| Workloads die when the agent's container stops or is recreated | No `-cgroup-parent`, so they run under the container's scope, which stopping the container stops | Pass `-cgroup-parent` with a cgroup outside the container's ([Container](#container)). |
| Every submission fails `creating the container: open /var/lib/containerd/.../snapshots/<n>/fs: no such file or directory` | The agent in a container without containerd's root | Mount `/var/lib/containerd` read-only at the same path. |
| Result has no output from a containerised agent | `-data-dir` path differs inside and outside the container | Mount it at the same path. |
| Executions still `lost` after a node went away | The node has not reconnected; they wait for it up to 24 hours | Check the agent starts on boot and can reach the server. |
| `Internal ... pulling <image>` | Image unreachable or private | The agent pulls from the registry on every new submission, without credentials; use an image the node can pull anonymously. |

Server-side log lines: `serving agents address=...` at start,
`node registered ...` per arrival, `node disconnected node=...` per departure,
`agent connection from=... error=...` when a session cannot be set up, and
`accepting agent connections failed, retrying error=...` per failed accept,
which is retried 5ms doubling to 1s.

## Testing

```bash
make executor-test       # both executors' tests, then the agent in a container, verbose
make executor-coverage   # the same, the executors into executor-coverage.out, as CI runs it
```

Starts a containerd of its own, with the devmapper snapshotter on a thin pool
over loop devices, and a vagabond-firecracker beside it
(`scripts/executor-env.sh`), apart from anything the host runs. Then it builds
the executors' tests with `-race` and the `containerd` and `firecracker` build
tags into `bin/executor.test` as your user, and runs them with `sudo` and a
10 minute timeout, pulling `alpine:3.20`, in the `/vagabond-test` cgroup. The
environment is cleared after, pass or fail, and `executor-coverage` hands the
root-written profile back to your user. `make executor-env-down` clears what
an interrupted run left. It needs root, `/dev/kvm`, `containerd` and
`dmsetup`; the tests skip without the environment, which the make targets
always start.

After them, the agent runs in a container as [Container](#container) deploys
it: the static binary in `alpine:3.21` under Docker, against the same
containerd, joining a pool the test serves, with `-host-network` so it needs
no CNI plugins. A workload placed on it must survive the container being
stopped and started again, and finish with exit code 0 and all of its
output. A missing containerd mount fails the submission; a missing
`-cgroup-parent` kills the workload with the container. This needs Docker as
well.

CI's `firecracker` job runs `make executor-coverage` after the microVM tests
([Testing](firecracker.md#testing)). The profile joins the unit and
integration ones in SonarCloud.
