---
title: "Deployment"
seoTitle: "Deploying the Server and Agents"
description: "Building the binary, running vagabond server under systemd, network exposure, reading secrets from Vault, agents, sizing, multiple servers, upgrades, health checks and logs."
weight: 420
---

Vagabond ships as one binary, `vagabond`, that runs the server, the agent and
the CLI. The repository has a `Dockerfile` for an image of it but publishes no
image, package or systemd unit; build the binary or the image and run it under
a supervisor.

## Building

Requires the Go version in `go.mod` (1.27.5).

```bash
make build                       # ./vagabond, version from .version (dev if the file is missing)
make build VERSION=v0.4.0        # stamps the version
./vagabond -version
```

`make build` runs `go build -ldflags "-s -w -X .../version.Version=$(VERSION)
-X .../version.Commit=<short commit>" -o vagabond ./cmd/vagabond`. A binary
built with plain `go build` reports `dev` and the VCS revision Go embedded.

Install it where the unit files below expect it:

```bash
sudo install -m 0755 vagabond /usr/local/bin/vagabond
```

Or `make install`, which runs `make build` and installs to `$(BINDIR)` (default
`/usr/local/bin`); `make uninstall` removes it. `sudo make install` builds as
root; `make install BINDIR=$HOME/.local/bin` needs no sudo.

### Container image

```bash
make docker                                   # $(REGISTRY)/vagabond:$(VERSION), local architecture
make push DOCKER_REGISTRY=registry.internal   # linux/amd64 and linux/arm64, tagged $(VERSION) and latest
```

| | |
|---|---|
| Build / run base | `golang:1.27.5-alpine` / `alpine:3.21` with `ca-certificates` |
| User | `appuser`, UID 10001 |
| Entrypoint | `vagabond`; pass `server ...` or `agent ...` |
| Ports | `EXPOSE 4747 4748 4750` |
| Health check | None; use `GET /v1/health` for a server, and on its `-telemetry-bind` address for an agent |
| Registry | `REGISTRY`, else `$DOCKER_REGISTRY`, else `registry.example.com` |

- `bind` and `agent_bind` default to loopback; set a non-loopback address to
  reach them from outside the container, and add `agent_tls` for `agent_bind`
  and `peer_tls` for `peer_bind`.
  The [proxy](services.md#the-proxy), when configured, listens on
  `0.0.0.0:4750` by default.
- The server is PID 1; give each server container a distinct hostname
  ([Multiple servers](#multiple-servers)).
- An agent runs as root and privileged ([agent](agent.md)), so it needs the
  user overridden.

- The amd64 image also carries what an agent's `-firecracker` runs:
  vagabond-firecracker and its initramfs, built from the Rust crate in a build
  stage, and Firecracker, its jailer and the guest kernel from the pinned,
  checksummed downloads make fetches. The arm64 image has none of it
  ([vagabond-firecracker](firecracker.md#deployment)).

## Running the server

```bash
vagabond server -config /etc/vagabond.d
```

| Flag | Default | Description |
|---|---|---|
| `-config <path>` | discovery order | File or directory; see [configuration](configuration.md#discovery) |
| `-dev` | off | Keep everything in memory; the `store` block is ignored |
| `-log-level <level>` | `info` | `debug`, `info`, `warn` or `error` |
| `-log-json` | off | Write each log line as JSON |
| `-telemetry-bind <addr>` | off | Serve Prometheus metrics at `/metrics` |
| `-trace-endpoint <url>` | off | Send traces to an OTLP gRPC collector |

Full flag reference: [CLI](cli.md).

What startup does, in order:

1. Discovers and decodes the configuration; any diagnostic exits 1.
2. Builds every provider, resolving credentials.
3. Asks every enabled provider except pools for capabilities. Failures print
   `Some providers did not answer: ...` and the server continues with those
   providers unhealthy.
4. Reads the token secrets and builds the Vault client from the `vault`
   block, sending nothing to Vault.
5. Opens the store, applies migrations, verifies the schema version, reads
   quota usage ([database](database.md#startup)).
6. Loads the `tls` certificate and CA, warns when the API is reachable beyond
   loopback without a `ca`, then listens for agents on `agent_bind`.
7. Binds `bind`, reads which providers are disabled, reads the signing keys,
   making the first when the store has none, claims dispatches whose lease
   lapsed, reaps stale quota reservations, starts the upkeep loops, then
   serves the API.
   The first pass of periodic launches starts at once, beside serving.

On `SIGINT` or `SIGTERM` the server stops accepting requests and gives
in-flight ones 10 seconds to finish. Dispatches it is running are not
cancelled: their executions keep running at the providers, their leases lapse,
and the next server to claim them follows them to the end. See
[dispatch](dispatch.md#resuming), output capture included, from what the store
holds. Followed output responses end at once, and the CLI asks again from what
it printed. The upkeep loops stop, and the agent listener closes every
session; agents reconnect with backoff.

### systemd

```ini
# /etc/systemd/system/vagabond.service
[Unit]
Description=Vagabond server
Wants=network-online.target
After=network-online.target postgresql.service

[Service]
User=vagabond
Group=vagabond
ExecStart=/usr/local/bin/vagabond server -config /etc/vagabond.d
# PGPASSWORD=..., and any variables credentials { env = ... } names.
EnvironmentFile=/etc/vagabond/server.env
Restart=on-failure
RestartSec=5
TimeoutStopSec=20

[Install]
WantedBy=multi-user.target
```

```bash
sudo useradd --system --no-create-home vagabond
sudo install -d -o root -g vagabond -m 0750 /etc/vagabond /etc/vagabond.d
sudo install -o root -g vagabond -m 0640 server.env /etc/vagabond/server.env
sudo systemctl daemon-reload
sudo systemctl enable --now vagabond
```

- `Restart=on-failure` covers a database that is not up yet: the server does
  not retry the store at startup, it exits 1.
- Credential files (`credentials { file = ... }`) must be readable by the
  service user. `credentials { exec = ... }` runs as the service user.
- The server needs no root, no containerd and no cgroup delegation. Those are
  agent requirements.

### `-dev`

`vagabond server -dev` runs with in-memory stores and no database. Jobs,
records, quota usage, disabled providers and signing keys are lost at exit, so
every budget resets on restart, and a restarted server signs with a new key
Vault has not seen until it reads the key set again.

| Use `-dev` for | Do not use it for |
|---|---|
| Trying a configuration with fake providers | Anything with a real `pool` limit that matters |
| Developing against the API | More than one server |
| Running agents on a workstation | Work that must survive a restart |

Details: [database](database.md#in-memory-store--dev).

## Network exposure

| Listener | Default | Protocol | TLS | Authentication |
|---|---|---|---|---|
| API, `bind` | `127.0.0.1:4747` | HTTP, JSON | Optional, `server { tls { ... } }` | API token when the configuration declares `token` blocks; client certificate when `tls` names a `ca`; otherwise none |
| Agents, `agent_bind` | `127.0.0.1:4748` | gRPC over a multiplexed TCP session | Mutual, `server { agent_tls { ... } }`; required beyond loopback | Agent certificate; node name is its common name |
| Peers, `peer_bind` | Off; `4752` suggested | gRPC over a multiplexed TCP session | Mutual, `server { peer_tls { ... } }`; required beyond loopback | Server certificate signed by `peer_tls`'s CA |
| Proxy, `proxy { bind }` | `0.0.0.0:4750`, only with a `proxy` block | HTTP, requests to services | Optional, `proxy { tls { ... } }`, or ended at a load balancer in front | Per service: a `token` service needs `X-Vagabond-Token` with read on its namespace; a `public` one needs nothing |

**Without `token` blocks or a `ca` the API has no authentication.** Anyone who
can reach `bind` can register, run, stop and cancel jobs in any namespace, and
spend every configured provider's quota. The server warns at startup when
`bind` is beyond loopback with neither.

- With [`token` blocks](configuration.md#token-block), every route but
  `/v1/health`, `/v1/health/live` and the `/.well-known` routes needs a
  token, and each token reads or writes only the namespaces it names; a
  management token does everything. Over plain HTTP the token crosses the
  network as written, so beyond loopback serve TLS as well.
- With a `ca`, every route but `/v1/health`, `/v1/health/live` and the
  `/.well-known` routes needs a certificate that chains to it. Without
  tokens, a valid certificate can use every route.
- `/.well-known/jwks.json` serves public keys only, and
  `/.well-known/openid-configuration` where they are, so Vault and clouds can
  read them presenting no token or certificate
  ([Reading secrets from Vault](#reading-secrets-from-vault)). A cloud that
  fetches them itself, as AWS does, needs them reachable from the internet;
  put only those two paths in front of it.

The proxy listens beyond loopback by default, since a service's callers are
not on the server's host. A `public` service answers anyone who reaches it, so
limit who reaches the proxy with a firewall or the load balancer in front of
it ([Services: Access](services.md#access)).

```hcl
token "ci" {
  credentials { env = "VAGABOND_CI_TOKEN" }

  namespace "ci" {
    policy = "write"
  }
}

server {
  bind       = "0.0.0.0:4747"
  agent_bind = "0.0.0.0:4748"

  tls {
    cert = "/etc/vagabond/tls/api.pem"
    key  = "/etc/vagabond/tls/api-key.pem"
    ca   = "/etc/vagabond/tls/clients-ca.pem" # CLI and CI certificates
  }

  agent_tls {
    cert = "/etc/vagabond/tls/agents.pem"
    key  = "/etc/vagabond/tls/agents-key.pem"
    ca   = "/etc/vagabond/tls/agents-ca.pem"  # agent certificates only
  }
}
```

```bash
export VAGABOND_TOKEN="$(cat ~/.vagabond/ci-token)"
vagabond job status -namespace ci -address https://vagabond.internal:4747 \
  -tls-ca /etc/vagabond/ca.pem -tls-cert ci.pem -tls-key ci-key.pem
```

**Issue agent, server and API client certificates from different CAs.** Each
listener accepts any certificate its CA signed:

- The agent listener registers a node under the certificate's common name. A
  client certificate from the agent CA could join a pool as a node named for
  it and be sent workloads, with their environment.
- The peer listener trusts the caller as a server. A certificate from the peer
  CA can reserve room on this server's nodes and reach their workloads, as the
  server itself can.
- The API accepts any certificate from its `ca`. An agent certificate from the
  same CA could submit and dispatch jobs.

Separate CAs, such as separate Vault PKI mounts or intermediates, keep each
kind of certificate to its own listener. The server does not check this.

- Keep the API on localhost, or bind it to an interface only trusted hosts
  reach, unless it requires tokens or the `tls` block names a `ca`.
- Clients use `-address https://host:4747`, verify the server against `-tls-ca`
  or the system trust store, and present `-tls-cert` and `-tls-key`, and
  `$VAGABOND_TOKEN` for a server with tokens; see
  [CLI](cli.md#connecting-to-the-server).
- The agent listener binds beyond loopback only with `agent_tls`: every agent
  presents a certificate from its CA and registers under that certificate's
  common name. See [agent](agent.md#security).

## Reading secrets from Vault

A task with a [`vault` block](job-specification.md#vault-block) reads secrets
through its [`secret` blocks](job-specification.md#secret-block) and
[templates](job-specification.md#template-block). At each submission the
server:

1. Signs the execution an RS256 token: `sub` `<namespace>:<job>:<task>`,
   `vagabond_namespace`, `vagabond_job`, `vagabond_task` and
   `vagabond_execution` claims, audience `vault.io` and 15 minutes to live
   unless the `vault` block's `default_identity` or the task's
   `vault_default` identity says otherwise
   ([Workload identity](architecture.md#workload-identity)).
2. Logs in with it at `auth/<auth_path>/login`. Vault verifies the token
   against the key set it fetches from the server's
   `/.well-known/jwks.json`, checks the role's audience, copies the mapped
   claims into the login's alias metadata, and issues a token with the
   role's policies.
3. Fetches the secrets and renders the templates as that token, revokes it
   unless a read took out a lease, and submits the task with the values in
   its config, its environment and its files
   ([Dispatch: Secrets and templates](dispatch.md#secrets-and-templates)).

The setup below gives every job read access to
`secret/data/vagabond-jobs/<namespace>/<job>/*` and nothing else, on a KV v2
mount at `secret/`. Vault syntax:
[JWT auth API](https://developer.hashicorp.com/vault/api-docs/auth/jwt),
[templated policies](https://developer.hashicorp.com/vault/docs/concepts/policies#templated-policies).

### Vault

Enable the JWT auth method at the server's `auth_path`, `jwt-vagabond` by
default:

```bash
vault auth enable -path=jwt-vagabond jwt
```

Point it at the server's key set. `jwks_ca_pem` is the CA the server's API
certificate chains to; leave it out when the system trust store verifies that
certificate.

```bash
vault write auth/jwt-vagabond/config \
  jwks_url="https://vagabond.internal:4747/.well-known/jwks.json" \
  jwks_ca_pem=@/etc/vault/vagabond-api-ca.pem
```

- `jwks_url` may name any server sharing the store: each publishes every key,
  once it has read it. The route needs no token, and no client certificate
  when the `tls` block names a `ca`.
- Leave `bound_issuer` unset unless the server sets
  [`oidc_issuer`](configuration.md#server-block): only then do the tokens
  carry an `iss` claim, and it is that value.
- `default_role` set here is the role a login naming none uses, when neither
  the task nor the server's `vault` block names one.

Find the auth method's accessor, which a templated policy names in place of
its path. It is the `Accessor` column of the `jwt-vagabond/` row:

```bash
vault auth list -detailed
```

Write the policy, with that accessor in place of `auth_jwt_1a2b3c4d`:

```hcl
# vagabond-workloads.hcl
path "secret/data/vagabond-jobs/{{identity.entity.aliases.auth_jwt_1a2b3c4d.metadata.vagabond_namespace}}/{{identity.entity.aliases.auth_jwt_1a2b3c4d.metadata.vagabond_job}}/*" {
  capabilities = ["read"]
}
```

```bash
vault policy write vagabond-workloads vagabond-workloads.hcl
```

Write the role. `claim_mappings` is a map, which the CLI takes only in a JSON
body, read from standard input with `-`:

```bash
vault write auth/jwt-vagabond/role/vagabond-workloads - <<EOF
{
  "role_type": "jwt",
  "bound_audiences": ["vault.io"],
  "user_claim": "sub",
  "claim_mappings": {
    "vagabond_namespace": "vagabond_namespace",
    "vagabond_job": "vagabond_job"
  },
  "token_policies": ["vagabond-workloads"],
  "token_ttl": "5m",
  "token_max_ttl": "15m"
}
EOF
```

| Setting | Why |
|---|---|
| `role_type = "jwt"` | Vault's default is `oidc`, a browser login |
| `bound_audiences` | Vault requires it for a token with an `aud` claim, and it must match: `vault.io` |
| `user_claim = "sub"` | Names each login's entity alias `<namespace>:<job>:<task>` |
| `claim_mappings` | Copies the namespace and job into the alias metadata the policy reads. A login whose token lacks a mapped claim fails; Vagabond's carry both |
| `token_ttl`, `token_max_ttl` | How long a token whose revoke failed keeps reading, and how long a dynamic secret a task reads lasts, so it must cover the run |
| `token_type` unset | Vault's default, `service`. A batch token cannot be revoked, so every render would log a failed revoke |

Store a secret for the job `build` in the namespace `ci`:

```bash
vault kv put -mount=secret vagabond-jobs/ci/build/registry username=ci token=s3cret
```

### Vagabond

```hcl
server {
  vault {
    address = "https://vault.internal:8200"
    ca      = "/etc/vagabond/tls/vault-ca.pem"
    role    = "vagabond-workloads"
  }
}

provider "homelab" {
  type = "containerd"
}
```

```hcl
job "build" {
  namespace = "ci"

  task "build" {
    driver = "container"

    config {
      image   = "alpine:3.21"
      command = "sh"
      args    = ["-c", "echo \"logging in as $REGISTRY_USER\""]
    }

    vault {}

    secret "registry" {
      provider = "vault"
      path     = "secret/vagabond-jobs/ci/build/registry"

      config {
        engine = "kv_v2"
      }
    }

    env {
      REGISTRY_USER  = "${secret.registry.username}"
      REGISTRY_TOKEN = "${secret.registry.token}"
    }
  }
}
```

The task reads its own path. A path under another job or namespace is
refused with Vault's 403, and the run fails without rerouting
([Render failures](dispatch.md#render-failures)).

### Operating it

- **Choose the providers.** Every provider takes a task with secrets, and
  each platform keeps the task's environment in its records or audit logs.
  Keep secrets off a platform by leaving its provider out, or with a job
  plugin that refuses or constrains tasks with secrets
  ([Where the values end up](dispatch.md#where-the-values-end-up)).
- **A Vault outage fails runs.** A login or read that fails is an `internal`
  failure: the task stops, nothing reroutes, and the reservation is dropped.
  `job run` exits 2.
- **The keys rotate themselves**, every 30 days, in the store. Losing the
  `signing_keys` table, or running `-dev`, makes a new key
  ([Database: Backups](database.md#backups)).
- **The keys are stored unencrypted.** Anyone who can read `signing_keys`, or
  a backup of it, can sign tokens Vault accepts for any job; restrict access
  to the database and its backups.
- **Revocation is logged.** A token whose revoke failed is logged at warn,
  `revoking a task's Vault token failed; it lasts until it expires`, and
  reads until its `token_ttl`.
- **Dynamic secrets last the token's TTL.** A token whose read took out a
  lease is left unrevoked, and Vault ends it and its leases at `token_ttl`,
  so a role for jobs reading database or cloud credentials needs one longer
  than their runs.
- **A secret a task prints is masked, by one server.** The server that
  submitted the run masks its secret values in the output it stores. One that
  takes the run over after a restart has no values to mask with, and a value
  printed in part or encoded never matches
  ([Dispatch: Secret values in output](dispatch.md#secret-values-in-output)).

## Running agents

Agents run on the nodes that execute `containerd` and `firecracker` workloads,
not on the server host (though they can). Each dials a server's `agent_bind`
address, over mutual TLS unless both are on the same host. With several
servers, list them all; the agent connects to one and moves to the next when
it goes away ([Multiple servers](#multiple-servers)):

```bash
vagabond agent -server 10.0.0.5:4748,10.0.0.6:4748 -pool homelab \
  -tls-ca /etc/vagabond/ca.pem -tls-cert /etc/vagabond/box1.pem -tls-key /etc/vagabond/box1-key.pem
```

Certificates: [agent](agent.md#certificates).

The server needs a `provider "homelab" { type = "containerd" }` block for
anything to schedule there, and a `firecracker` one for microVMs on the nodes
whose agents run with `-firecracker` ([vagabond-firecracker](firecracker.md)). Requirements,
systemd unit, capacity and flags: [agent](agent.md).

## Sizing

The server is one process. What it costs grows with running dispatches and
configured providers, not with registered jobs.

| Load | Per | Cost |
|---|---|---|
| Lease renewal | Dispatch not yet done | One `UPDATE` every 20s, until every execution is released |
| Execution polling | Running or `lost` execution on an asynchronous provider | One provider `Status` call, interval doubling from 2s to 15s |
| Capability refresh | Enabled provider not made of agent nodes | One provider call per minute, 30s timeout |
| Agent report | Connected node, every 10s and on change | One execution record read per workload it holds |
| Usage refresh | Server | One read of current-period quota rows every 15s |
| Lease claim | Server | One `UPDATE ... RETURNING` every 30s |
| Reaper | Server | One locking read of reservations older than 1 hour every 5 minutes, plus one execution record read per stale reservation |
| Record writes | Execution | One conditional `INSERT` or `UPDATE` per state change, plus one each for the result and the release |
| Output capture | Running execution | One provider capture, and at most one transaction a second while output arrives, each writing the chunk filling, up to 256 KiB. On Cloud Run and Cloud Build, one open `entries:tail` and one `entries:list` scan, a request per page, each time a tail opens and once at the end, against quotas of 10 open tails and 60 list requests a minute per project |
| Settle and release | Ended execution | A reservation lookup and a settle; one provider `Release`, retried from 250ms doubling to 10s while it fails |
| Garbage collection | Server | One transaction every hour: a `DELETE` of output past `log_retention`, one of dispatches done past `execution_retention` with their executions and output, and one of events past `event_retention` |
| Signing key read | Server | One read of `signing_keys` every 10 minutes; an insert every 30 days, a delete a day after |
| Template rendering | Submission of a task with secrets, templates or identities | One RSA signature per identity handed over. With a `vault` block: one more, then a Vault login, one read per `secret` block and `secret` call, and a revoke unless a read took out a lease, each with a 30s timeout |
| Output follow | Followed request | One execution read and one output read per second, from the store |
| Event stream | Open `event stream` | One transaction reading `event_head` and up to 1000 `events` rows each time an event it picks is saved on any joined server, and every 10 seconds otherwise |
| Event writes | Each change of a job, dispatch, execution or deployment | An update of the one `event_head` row and an `INSERT` per event, in the change's transaction. Every such transaction updates that row, so they commit one at a time; contention shows as waits and `40001` retries |
| Dispatch follow | `job run` / `job dispatch` | One open event stream for the run's job, and one `GET /v1/dispatch/{id}`, the dispatch and all of its executions, per event about the run; one a second if the stream breaks |

- Database connections: pgxpool, at most `pool_max_conns` (default the
  greater of 4 and the CPU count). Every write is a serializable transaction;
  contention shows as `40001` retries, not errors, up to 10 attempts.
- Database growth: `dispatches` and `executions` grow by one row per run and
  per attempt, a few hundred bytes each, and are deleted
  `execution_retention` (30 days) after the dispatch is done. Output is kept
  apart, up to `max_log_mib` (16 MiB) per attempt, and deleted
  `log_retention` (7 days) after the execution ends. `events` grows by about
  seven rows per run of one task, and is deleted `event_retention` (7 days)
  after each is written. See [database](database.md#retention).
- Request bodies are capped at 1 MiB. Request headers, and on every listener
  a TLS handshake, must arrive within 10 seconds.
- A reservation holds room on a node for up to 2 minutes after placing a
  workload, until the agent's report accounts for it.

The full list of periodic loops: [background services](background-services.md).

### Limits

Measured on a server with three agent nodes: about 16 MiB of heap and 75
goroutines with nothing running, and for each running dispatch about 1 MiB
more and 9 goroutines.

| Limit | Default | Past it |
|---|---|---|
| Dispatches running, `max_dispatches` | 128 per server | A run or dispatch is answered `503` with `Retry-After: 5`, and nothing is recorded |
| Connections per client IP, on the API, agent and peer listeners | 100 | The connection is closed as it is accepted, before its TLS handshake, and counted in `vagabond_connections_refused_total` |
| Go memory limit | 90% of the tightest of the host's memory and its cgroups' `memory.max` | The garbage collector runs more often as the heap nears it |

- `job run` and `job dispatch` send a refused run again after the
  `Retry-After` wait, up to 10 times, warning `The server at <address> is not
  answering or is busy, retrying.` Another client should do the same: a `503`
  with `Retry-After` means the server did nothing
  ([API](api.md#retries)).
- Periodic launches and dispatches claimed from another server are never
  refused, since refusing them would lose the run, but they count toward the
  limit. Each server has its own.
- The proxy has no connection limit. Every caller behind one load balancer or
  NAT shares its IP, so put the API behind one only if those callers hold
  fewer than 100 connections between them.
- Go does not read a cgroup's memory limit itself. Without a limit set, the
  collector paces itself by `GOGC` alone and can let garbage grow past what
  the cgroup allows, until the kernel kills the process. `GOMEMLIMIT` in the
  environment overrides the limit Vagabond sets. On cgroup v1, or a host
  whose memory it cannot read, none is set. `go_gc_gomemlimit_bytes` shows it
  ([Telemetry](telemetry.md#metrics)).
- At the default, 128 running dispatches need about 150 MiB. A server whose
  memory is limited below that should lower `max_dispatches` with it.

## Multiple servers

Several servers can share one database. Each runs every background loop; the
store's single-statement operations keep them from acting on the same row
twice. Servers joined to each other also share their agents: a run or a
service request sent to any server can use a node connected to any other.

```hcl
server {
  bind       = "0.0.0.0:4747"
  agent_bind = "0.0.0.0:4748"
  peer_bind  = "0.0.0.0:4752"
  join       = ["vagabond-peers.service.consul:4752"]

  agent_tls {
    cert = "/etc/vagabond/tls/agents.pem"
    key  = "/etc/vagabond/tls/agents-key.pem"
    ca   = "/etc/vagabond/tls/agents-ca.pem"
  }

  peer_tls {
    cert = "/etc/vagabond/tls/server.pem"
    key  = "/etc/vagabond/tls/server-key.pem"
    ca   = "/etc/vagabond/tls/servers-ca.pem" # server certificates only
  }
}
```

Every server takes the same `join` list, its own address included. Agents
list every server's `agent_bind`:

```bash
vagabond agent -server 10.0.0.5:4748,10.0.0.6:4748 -pool homelab ...
```

### Joining

- Each server dials every address in `join`. Host names are looked up again
  every 10 seconds, so one DNS name can stand for every server, and a server
  added behind it is joined within 10 seconds.
- A server that dials itself sees its own name in the answer and stops
  dialling that address.
- Each server keeps a stream open to every peer, on which the peer sends its
  nodes whenever they change, and each event it saves. `GET /v1/nodes` and
  `node status` on any server list every node, with the server it is
  connected to in `Server` and `SERVER`.
- An event saved on any server wakes event streams, `job run` and
  `job dispatch` follows, launch and deploy passes, and a run someone asked
  to stop, on every server at once. Without a peer connection, a server still
  sees another's changes in the store, only later: event streams within 10
  seconds, periodic launches within a minute, deploys within 5 seconds and
  stop requests within 20 seconds.
- A peer is dropped, with its nodes, when the stream breaks or the
  connection's keepalive fails, within about 30 seconds of the peer going
  away. Its address is dialled again at the next lookup.
- Each server presents its `peer_tls` certificate when dialling, and checks
  the peer's certificate against the host in the `join` entry.

### Using another server's node

- Room on a node is reserved by asking the server it is connected to, which
  reserves it under its own lock. Two servers racing for a node's last room
  cannot both get it.
- Every call to the node, and every request to a service instance on it,
  passes through that server. The run is held by the server that started it.
- A plan sees another server's node as that server last sent it, a moment
  behind at most. Reservations are still exact.

### Failover

- An agent tries its `-server` addresses in turn, starting with the last one
  it reached. When its server goes away it connects to the next a second
  later, plus up to 10 seconds for each address that does not answer. Its
  workloads keep running.
- A stopped server's dispatches are claimed by another server once their
  lease lapses: up to 60 seconds after the last renewal, plus up to 30
  seconds until the next claim. An execution on a node that has not
  reconnected yet is `lost` until it does
  ([Agent](agent.md#node-leaving-mid-run)).
- Health checks: point a supervisor at `/v1/health/live` and a load balancer
  at `/v1/health` ([Health checking](#health-checking)).

### What the store keeps apart

Safe:

| Operation | Why |
|---|---|
| Quota reservation | One `INSERT ... SELECT` in a serializable transaction; two servers cannot both see room |
| Settling | Deleting the reservation and adding usage is one statement; settling twice charges once |
| Resuming a dead server's dispatches | Claiming is one `UPDATE ... RETURNING` of lapsed leases; one server gets each |
| Finishing and renewing a dispatch | Conditional on `owner` and `epoch`; a server whose lease was taken stops every runner, starts no task and does not record the end |
| Execution writes | Conditional on the dispatch's lease (`owner`, `epoch`, not done); a runner whose write is refused stops, with no further provider call |
| Reaping | `FOR UPDATE SKIP LOCKED`; two reapers never resolve the same reservation |
| Registering a job | Serializable; concurrent registers are retried |
| Disabling a provider | One insert that keeps an existing row; every server reads the table every 5s |
| Periodic launches | One `UPDATE` per launch, guarded by the last launch and version the server read; one server makes each launch. A job registered through one server is seen by the others within a minute |
| Signing key rotation | A serializable transaction that inserts a key only while none younger than 30 days exists; servers rotating together store one, and each signs only with a key every server has had 10 minutes to read |

Not safe, or not shared:

- **Configuration must be identical.** Each server passes its own pool limits
  into the reservation statement, so servers with different limits enforce
  different ceilings over the same usage. A server claiming a dispatch on a
  provider it does not have configured records its unfinished executions
  `failed`, charges them for the time they were seen running, and marks them
  released without a provider call.
- **Without `join`, agents belong to one server.** A `containerd` or
  `firecracker` provider then sees only the agents connected to its own
  server, and the same pool name on two servers is two disjoint sets of
  nodes. An execution on a dead server's node stays `lost`, charged and
  unreleased, until the node connects to the server that claimed its
  dispatch or 24 hours pass.
- **Servers need distinct hostnames.** A server's name is
  `server:<hostname>:<pid>`, used as its lease owner and among its peers. Two
  servers with the same hostname and PID, such as containers both running as
  PID 1 under one hostname, cannot tell their leases apart, and each takes
  the other for itself and never joins it.
- **Keep clocks in sync.** Each server judges lease expiry by its own clock.
  Run NTP on every server.
- **Cancelling goes through the lease.** `DELETE /v1/execution/{id}` on the
  server holding the dispatch stops it at once. On any other server it records
  the request on the dispatch, and the holder cancels the whole dispatch at
  its next renewal, within 20 seconds.
- **Plans can lag.** Each server's usage snapshot refreshes every 15 seconds,
  so `job plan` on two servers can disagree briefly. Reservations are still
  exact.
- **Health is per server.** `Running` in `/v1/health` counts this server's
  dispatches only, and the node gauges count only this server's nodes.
- **Migrations take turns.** A server migrating holds a row in `goose_lock`
  with a 30-second lease, renewed every 5 seconds. Servers starting together
  on a new release wait for it, retrying every 5 seconds for up to 5 minutes
  ([database](database.md#migrations)).
- `-dev` servers share nothing, signing keys included: Vault's `jwks_url`
  must name the one server that signs.
- Every server sharing a store sets the same `oidc_issuer`: a token names the
  issuer of the server that signed it, and a cloud trusts one issuer.

## Upgrading

1. Take a backup ([database](database.md#backups)).
2. Stop one server, replace the binary, start it. It applies any new
   migrations and verifies the schema version before listening.
3. Replace the others.

- Dispatches running on a stopped server keep running at the providers and
  are claimed once their lease lapses: up to 60 seconds after the last
  renewal, plus up to 30 seconds until the next claim.
- A `job run` or `job dispatch` following a run, as in CI, retries its polls
  for about two minutes while the server is away, then reports the run's real
  result. One still waiting past that exits 1, naming the dispatch
  ([CLI](cli.md#job-run)).
- A server whose binary expects an older schema than the database refuses to
  start: `database schema is at version N, newer than the M this binary
  expects; upgrade vagabond`. A server already running is not rechecked.
- There is no downgrade path other than restoring the backup.
- Agents reconnect on their own when the server restarts. `GET /v1/nodes`
  reports each node's agent `Version`.

## Health checking

`GET /v1/health` answers whether the server can take new work.

```shell
$ curl -s http://127.0.0.1:4747/v1/health
{"Store":"ok","UsageRefreshed":"2026-09-28T14:02:15.301Z","Running":2}
```

With the database down, the same request answers 503:

```shell
$ curl -s http://127.0.0.1:4747/v1/health
{"Store":"unreachable","StoreError":"the store is unreachable: ...","UsageRefreshed":"2026-09-28T14:02:15.301Z","Running":2}
```

| Field | Meaning |
|---|---|
| `Store` | `ok`, or `unreachable` when a ping within 5 seconds fails |
| `StoreError` | Present only when unreachable |
| `UsageRefreshed` | When the quota usage snapshot was last read, UTC. Older than about 15 seconds means refreshes are failing. |
| `Running` | Dispatches this server holds, started or resumed, until every one of their executions is released |

| Status | When |
|---|---|
| 200 | Store answers |
| 503 | Store does not answer; new dispatches are refused ([dispatch](dispatch.md#store-outage)) |

- Provider health is not part of it. A plan shows unhealthy providers.
- With `-dev` the store always answers.
- Use it as a load balancer check; 503 means send new work elsewhere, not
  restart the process.

`GET /v1/health/live` answers whether the process is serving at all. It
answers 200 with an empty object whenever the server can answer, the database
down included, so a supervisor restarts only a server that has stopped
answering.

```shell
$ curl -s http://127.0.0.1:4747/v1/health/live
{}
```

Both routes need no token or certificate.

An agent serves its own `GET /v1/health` on its `-telemetry-bind` address,
answering 503 while it cannot reach one of its executors; point its
supervisor's restart check there ([Health endpoint](agent.md#health-endpoint)).

## Logs

The server and agent log to standard error, one line per event: `key=value`
text by default, or one JSON object per line with `-log-json`, for a
collector that parses JSON. Under systemd, read them with
`journalctl -u vagabond`.

```text
time=2026-09-28T14:02:00.114Z level=INFO msg=serving component=server listen_addr=127.0.0.1:4747 tls=false
time=2026-09-28T14:02:00.131Z level=INFO msg="serving agents" component=nodes listen_addr=127.0.0.1:4748
time=2026-09-28T14:03:12.540Z level=INFO msg="dispatch started" component=server dispatch_id=... namespace=default job=go-test job_version=3
```

Every line names the `component` that wrote it, and a line about a dispatch
or an execution carries its IDs, the dispatcher's lines included. Every
message, its level and its fields are in [Logging](logging.md).

Startup errors, configuration diagnostics, and the `Some providers did not
answer` and `-dev` warnings are printed as plain text on standard error before
the structured log starts, in either format.

## Metrics and traces

`-telemetry-bind` serves Prometheus metrics at `/metrics` on an address of
its own, which takes no API token or client certificate, so bind it where
only Prometheus reaches it. `-trace-endpoint` sends traces to an OTLP gRPC
collector such as Tempo. Both commands take both, and every line logged under
a span carries its `trace_id`, so a trace leads to its log lines.

```bash
vagabond server -config /etc/vagabond.d -log-json \
  -telemetry-bind 0.0.0.0:9464 -trace-endpoint http://tempo.service.consul:4317
```

Every metric, the spans a dispatch makes, sampling, pprof and the Grafana
dashboard in `grafana/vagabond.json` are in [Telemetry](telemetry.md).
