---
title: "Configuration"
seoTitle: "Server Configuration Reference"
description: "Syntax reference for the server configuration: discovery, providers, tiers, credentials, quota pools, namespaces, API tokens, scheduling, the server block and its service proxy, Vault and cache bucket, and the store."
weight: 410
---

The server configuration declares which providers exist, how to reach them, how
much of each may be spent, and where the server listens and persists state. It
is HCL, read once by `vagabond server` at startup.

Every other command talks to a running server and reads no configuration; it
needs only `-address` or `$VAGABOND_ADDR` (default `http://127.0.0.1:4747`),
and `-token` or `$VAGABOND_TOKEN` for a server that declares tokens. See the
[CLI reference](cli.md).

```hcl
# Where the API and the agent listener bind.
server {
  bind       = "127.0.0.1:4747"
  agent_bind = "127.0.0.1:4748"
}

# Required unless the server runs with -dev.
store {
  dsn = "postgres://vagabond@db.internal:5432/vagabond"
}

# One backend. The label is what a job's providers list names.
provider "gcp-cloud-run" {
  type = "cloud-run"

  config {
    project                 = "my-project"
    region                  = "us-central1"
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  credentials {
    file = "/etc/vagabond/gcp-dispatcher.json"
  }

  meta {
    region = "us-central1"
  }

  # 80% of the free tier for Jobs: 240,000 vCPU-seconds and 450,000 GiB-seconds.
  pool "cpu" {
    meter  = "cpu_seconds"
    limit  = 192000
    period = "monthly"
  }

  pool "memory" {
    meter  = "gb_seconds"
    limit  = 360000
    period = "monthly"
  }
}
```

## Top-level blocks

| Block | Label | Repeatable | Required | Section |
|---|---|---|---|---|
| `server` | none | no | no | [`server` block](#server-block) |
| `store` | none | no | yes, unless `-dev` | [`store` block](#store-block) |
| `provider` | provider name | yes | at least one | [`provider` block](#provider-block) |
| `namespace` | namespace name | yes | no | [`namespace` block](#namespace-block) |
| `token` | token name | yes | no | [`token` block](#token-block) |
| `scheduling` | none | no | no | [`scheduling` block](#scheduling-block) |
| `job_plugin` | plugin name | yes | no | [`job_plugin` block](#job_plugin-block) |

Any other block or attribute at the top level is an error (`Unsupported block
type`, `Unsupported argument`), reported with its line and column.

## Discovery

`vagabond server -config <path>` names a file or a directory. Without the flag,
the first of these is used:

| Order | Location | If it does not exist |
|---|---|---|
| 1 | `-config <path>` | Error; does not fall through |
| 2 | `$VAGABOND_CONFIG` | Error; does not fall through |
| 3 | `./vagabond.hcl` | Next entry |
| 4 | `<user config dir>/vagabond/config.hcl`, e.g. `~/.config/vagabond/config.hcl` | Next entry |
| 5 | `/etc/vagabond.d` | Error listing every path tried |

The user config dir is Go's `os.UserConfigDir`: `$XDG_CONFIG_HOME`, else
`~/.config` on Linux. It is skipped when it cannot be determined.

Errors:

```text
configuration not found: -config names /etc/vagabond.hcl, which cannot be read: stat /etc/vagabond.hcl: no such file or directory
```

```text
no configuration found. Looked in vagabond.hcl, /home/me/.config/vagabond/config.hcl, /etc/vagabond.d. Pass -config or set VAGABOND_CONFIG
```

### Directories

A directory loads every `*.hcl` file directly inside it, sorted by name, and
merges them into one configuration. Subdirectories and files with other
extensions are ignored.

```text
/etc/vagabond.d/
  00-server.hcl      # server and store
  aws-lambda.hcl     # provider "aws-lambda"
  gcp-cloud-run.hcl  # provider "gcp-cloud-run"
  homelab.hcl        # provider "homelab" { type = "containerd" }
  namespaces.hcl     # namespace blocks
```

Merge rules:

| Block | Across files |
|---|---|
| `provider` | Concatenated. The same name in two files is `Duplicate provider`. |
| `namespace` | Concatenated. The same name in two files is `Duplicate namespace`. |
| `job_plugin` | Concatenated in file order, which is the order plugins are called in. The same name in two files is `Duplicate job plugin`. |
| `store` | At most one across all files. A second is `Duplicate store`. |
| `server` | At most one across all files. A second is `Duplicate server`. |
| `scheduling` | At most one across all files. A second is `Duplicate scheduling`. |

- Validation runs on the merged result, so a cross-file duplicate is reported
  once.
- A namespace `quota` may name a provider declared in another file.
- A directory with no `.hcl` files is `Empty configuration directory`.

### Reloading

Configuration is read at startup only. `SIGINT` and `SIGTERM` stop the
server; restart it to apply a change. Credentials are also resolved once at
startup (see [`credentials` block](#credentials-block)).

`SIGHUP` reads the [`tls`](#tls-block), [`agent_tls`](#agent_tls-block),
[`peer_tls`](#peer_tls-block), [`proxy`](#proxy-block) `tls` and every
[`job_plugin`](#job_plugin-block) `tls` certificate and key again, so a
renewal needs no restart:

- Open connections keep their sessions; the next handshake presents the new
  pair.
- A pair that cannot be read, or whose certificate names another common name,
  is refused and the pair before stays in use, logged at warn as `upkeep task
  failed` with `task=reloading the TLS certificates`. Changing the name takes
  a restart.
- A reload that takes logs info `reloaded the TLS certificates`. Every reload
  is counted as the `certificates` upkeep task
  ([Telemetry](telemetry.md#upkeep)).
- A `ca` is read at startup only.
- A server with none of the four blocks does not catch `SIGHUP`, and the
  signal stops it.
- Under Nomad, render the certificate and key with `change_mode = "signal"`
  and `change_signal = "SIGHUP"`.

The agent reads its `-tls-cert` and `-tls-key` again on `SIGHUP` the same way
([agent](agent.md#certificates)).

## `provider` block

One backend the server can dispatch to. The label is the routing identifier a
job's `providers` list and a namespace `quota` refer to.

```hcl
provider "aws-lambda" {
  type    = "lambda"   # which plugin implements it
  enabled = true       # default; false keeps it configured but unused
  tier    = 1          # preference, lower first; default 0

  config {             # plugin-specific settings
    region = "us-east-1"
  }

  credentials {        # where the plugin's secret comes from
    exec = ["aws", "configure", "export-credentials", "--format", "process"]
  }

  meta {               # labels a job can constrain on
    region = "us-east-1"
  }

  pool "invocations" { # usage budgets, repeatable
    meter  = "executions"
    limit  = 1000000
    period = "monthly"
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | | Provider name; unique across the configuration |
| `type` | string | yes | | Plugin, from [Types](#types) |
| `enabled` | bool | no | `true` | `false` keeps the provider registered but never selected |
| `tier` | int | no | `0` | Preference, lower first; see [Tiers](#tiers) |
| `config` | block | per type | | [`config` block](#config-block) |
| `credentials` | block | no | | [`credentials` block](#credentials-block) |
| `meta` | block | no | | [`meta` block](#meta-block) |
| `pool` | block, repeatable | no | none | [`pool` block](#pool-block) |

The name and the type are separate so one deployment can register the same
plugin twice, against two accounts or regions, and a job can tell them apart
(see [Multiple accounts](#multiple-accounts)).

**Disabled providers:** `enabled = false` still builds the provider at startup,
resolves its credentials and decodes its `config`, but it is never asked for
capabilities. A plan lists it rejected as `provider-disabled` rather than
omitting it.

To turn a provider off without editing this file or restarting, use
[`vagabond provider disable`](cli.md#provider-disable-and-provider-enable).
That is kept in the store, so it applies to every server sharing it. A
provider is used only when this file enables it and no operator has disabled
it. `vagabond provider enable` refuses a provider this file turns off.

**Health:** the server asks every enabled provider for its capabilities at
startup and every minute. One that does not answer within 30 seconds is marked
unhealthy and rejected as `provider-unhealthy` until a later refresh succeeds.
At startup this prints `Some providers did not answer: ...` and the server
starts anyway. See [background services](background-services.md).

### Tiers

`tier` ranks providers by operator preference: tier 0 is tried before tier 1,
and so on. Providers in the same tier are ordered by score. A provider without
`tier` is in tier 0, so tiering one fallback does not demote the rest.

```hcl
provider "homelab"       { type = "containerd" }  # tier 0
provider "gcp-cloud-run" { type = "cloud-run" }   # tier 0
provider "aws-lambda" {
  type = "lambda"
  tier = 1                                        # only when both above are rejected
}
```

- A tier only orders providers that passed admission. It never admits or
  rejects one.
- How strictly tiers order depends on the tier mode: the
  [`scheduling` block](#scheduling-block) sets it for the deployment and a
  job's `routing.tiers` overrides it. See
  [Scheduling: Tiers](scheduling.md#tiers).
- A job can match on the value as `provider.tier` in a constraint or affinity.
- A negative tier is `Invalid provider tier`.

### Types

| Type | Plugin | `config` block | `credentials` |
|---|---|---|---|
| `cloud-run` | [Google Cloud Run Jobs](providers/cloud-run.md) | required: `project`, `region`, `runtime_service_account` | required: service account JSON key |
| `cloud-build` | [Google Cloud Build](providers/cloud-build.md) | required: `project`, `region`, `runtime_service_account` | required: service account JSON key |
| `code-engine` | [IBM Code Engine Jobs](providers/code-engine.md) | required: `region`, `project_id`; optional: `image_secret` | required: IAM API key |
| `lambda` | [AWS Lambda](providers/lambda.md) | required: `region` | optional: `credential_process` JSON; without it, the AWS SDK default chain |
| `oci-functions` | [OCI Functions](providers/oci-functions.md) | required: `region`, `tenancy`, `user`, `fingerprint` | required: the API key's PEM private key |
| `containerd` | Containers on the [agent](agent.md#pools) nodes that joined its pool, connected to this server or to one it has joined | optional: `pool`, `placement`, `idle` | resolved, unused |
| `firecracker` | Firecracker microVMs on the agent nodes that joined its pool and run [vagabond-firecracker](firecracker.md) | optional: `pool`, `placement`, `idle` | resolved, unused |
| `fake-container` | In-memory container provider | ignored | resolved, unused |
| `fake-function` | In-memory function provider | ignored | resolved, unused |
| `fake-worker` | In-memory worker provider | ignored | resolved, unused |

Any other value is `Unknown provider type`, listing the known types.
`type = ""` is `Missing provider type`; omitting `type` is
`Missing required argument`.

The fakes run admission, ranking and dispatch with no cloud account.
`examples/config.hcl` uses them.

### `containerd` and `firecracker` providers

A provider made of the agent nodes that joined a pool with `vagabond agent
-pool <name>`, each node a candidate of its own. A `containerd` provider runs
its work as containers, a `firecracker` provider in microVMs, on the nodes
whose agents run with `-firecracker`. Both take the same settings:

```hcl
provider "homelab" {
  type = "containerd"

  config {
    pool      = "homelab"   # default: the label
    placement = "spread"    # default; or "pack"
    idle      = "5m"        # default
  }

  meta {
    site = "basement"
  }
}
```

| Setting | Default | Description |
|---|---|---|
| `pool` | the label | The agents it draws on, those started with `-pool <pool>` |
| `placement` | `spread` | Order of its nodes among equally scored candidates: `spread` most free memory first, `pack` least |
| `idle` | `5m` | How long a [service](job-specification.md#service-block)'s instance may go without a request before its agent stops it, as a duration |

- Only `vagabond server` can build one. Elsewhere it is `Agent nodes without
  a server`.
- `placement` other than `spread` or `pack` is `Unknown placement`.
- `idle` that is not a duration, or is zero or negative, is `Invalid idle`:
  `Provider "homelab" sets idle to "0s"; give a positive duration such as
  "5m".`
- The agent checks for idle instances each time it reports its workloads, at
  least every 10 seconds, so an instance can run up to that much past its
  `idle`. The proxy charges an instance's time until its `idle` has passed
  after its last request ([Quotas: Services](quotas.md#services)).
- A node hosts a service's instances when its executor can reach them at an
  address of their own: every `firecracker` node, and a `containerd` node
  whose agent runs without `-host-network`. Each node publishes it as
  `provider.services`; admission rejects the rest with `service-unsupported`.
- `enabled`, `meta` and `pool` quota blocks apply to the provider as a whole.
- Its capabilities are read from the connected nodes on every plan, not on the
  one-minute refresh, so a node that joins is schedulable at once.
- With no connected nodes in its pool running its executor it is unhealthy
  and rejected as `provider-unhealthy`.
- Two providers may draw on one pool; a node's room is counted once, so a
  `containerd` and a `firecracker` provider on one pool share each node's
  room. The second sets `pool`, since it defaults to the label.
- A `firecracker` provider charges each workload Firecracker's overhead too,
  the `--vmm-overhead` and 4 MiB per GiB of memory each node registers, and
  publishes
  `provider.isolation = "vm"`; a `containerd` one publishes `"container"`.
- An agent joining a pool no provider draws on connects, but nothing
  schedules onto it.

## `config` block

Plugin-specific settings. Vagabond passes the block to the plugin undecoded, so
each plugin defines its own attributes and reports its own errors against the
line they were written on. Attribute reference: [Cloud Run](providers/cloud-run.md),
[Cloud Build](providers/cloud-build.md), [Code Engine](providers/code-engine.md),
[Lambda](providers/lambda.md), [OCI Functions](providers/oci-functions.md).

```hcl
config {
  project                 = "my-project"
  region                  = "us-central1"
  runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
}
```

| Condition | Diagnostic |
|---|---|
| Block missing on `cloud-run`, `cloud-build`, `code-engine`, `lambda` or `oci-functions` | `Missing provider configuration`, naming the attributes it needs |
| Required attribute missing | `Missing required argument` |
| Unknown attribute | `Unsupported argument` |
| Attribute set to `""` or whitespace | `Empty provider setting` |

## `credentials` block

Where a provider's, an [API token's](#token-block) or the
[cache bucket's](#cache-block) secret comes from. Exactly one source.

| Name | Type | Description |
|---|---|---|
| `file` | string | Path to a file holding the credential; read as-is |
| `env` | string | Name of an environment variable holding it |
| `exec` | list(string) | Command and arguments; standard output is the credential |

```hcl
# From a file only the server's user can read.
credentials {
  file = "/etc/vagabond/gcp-dispatcher.json"
}

# From the server's environment.
credentials {
  env = "VAGABOND_GCP_KEY"
}

# From any secret store with a CLI.
credentials {
  exec = ["vault", "kv", "get", "-field=key", "secret/vagabond/gcp"]
}
```

**Resolution:** once at startup, for every provider including disabled ones.
The plugin receives bytes and never learns the source. When the platform
rejects the credential (HTTP 401 or 403), the source is resolved again: the
file re-read, the variable re-read, the command re-run. The provider rebuilds
its client from the result, and the call is made once more. A source is
re-resolved at most once a minute per provider, so a credential that is wrong
does not rerun its command on every call. A renewed session token or a rotated
secret therefore takes effect without a restart. This covers
every call an execution runner makes: `Submit`, `Status`, `Result`,
`CaptureLogs`, `Cancel` and `Release`. No other call reaches a provider.

| Source | Behaviour |
|---|---|
| `file` | Read whole, byte for byte. Unreadable is an error. |
| `env` | An unset variable is an error; set to empty yields an empty secret. |
| `exec` | Run without a shell, bounded at 30 seconds. Trailing `\r` and `\n` are trimmed. Standard error is included in the failure message and never in the secret. Non-zero exit is an error. |

Validation:

| Condition | Diagnostic |
|---|---|
| Block names no source | `Missing credential source` |
| Block names more than one | `Ambiguous credential source`. Not a precedence rule. |
| Source fails at startup | `Cannot resolve credentials`, e.g. `credential environment variable VAGABOND_GCP_KEY is not set` |
| Plugin cannot use what was resolved | Plugin-specific, e.g. Lambda's `Unusable credential` |

- Omitting the block is valid; fakes and pools need none.
- There is no inline literal source.
- `exec` runs an arbitrary command from the configuration file with the
  server's privileges. Protect the file accordingly.

## `meta` block

Operator-defined key/value pairs. They reach admission as `provider.meta.<key>`
attributes, which a job's constraints and affinities can match, and are shown by
[`provider status`](cli.md#provider-status) and `GET /v1/providers`. Vagabond
attaches no meaning to them.

```hcl
meta {
  region = "us-central1"
  groups = "free,us"
}
```

- Attributes only; any key is allowed.
- Values must be strings or convert to one, as in a job's `meta`: `cores = 4`
  reads as `"4"`. A list or object is `Invalid value: The value for "cores"
  must be a string: ...`.
- Checked when the provider is built at startup, not at parse time.

Matching them from a job: [job specification](job-specification.md).

### Grouping providers

A group is a `meta` key holding comma-separated names, and a provider can be in
several. A job selects a group with a `set_contains` constraint, which matches
one name in the list:

```hcl
# server configuration
provider "gcp-cloud-run" {
  type = "cloud-run"
  meta {
    groups = "free,us"
  }
}

provider "ibm-eu" {
  type = "code-engine"
  meta {
    groups = "paid,eu"
  }
}
```

```hcl
# job file
routing {
  constraint {
    attribute = "provider.meta.groups"
    operator  = "set_contains"
    value     = "eu"
  }
}
```

A provider outside the group is rejected `constraint-unmet`. The key name is
yours; `groups` is only a convention. A misspelled group name matches nothing,
and every provider is rejected the same way.

## `pool` block

One usage budget for a provider, in a unit the provider meters. Repeatable
inside `provider` and inside a namespace `quota`. How pools are charged,
reserved and settled is covered in [Quotas](quotas.md).

```hcl
pool "compute" {
  meter  = "gb_seconds"   # what the pool counts
  limit  = 400000         # ceiling, in the meter's unit
  period = "monthly"      # when usage resets
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | | Pool name; usage is recorded under it |
| `meter` | string | yes | | One of the meters below |
| `limit` | whole number | yes | | Ceiling in the meter's unit; must be positive |
| `period` | string | yes | | `daily` or `monthly` |

| Meter | Unit | Charge per execution |
|---|---|---|
| `executions` | executions | 1 |
| `requests` | requests | 0; counts each request a [service](job-specification.md#service-block) answered |
| `gb_seconds` | GB-seconds | declared memory * declared timeout |
| `cpu_seconds` | vCPU-seconds | declared CPU * declared timeout |
| `seconds` | seconds | declared timeout |

A service is never charged on `executions`; it is charged its requests and
its instance time ([Quotas: Services](quotas.md#services)).

| Period | Resets |
|---|---|
| `daily` | 00:00 UTC |
| `monthly` | 00:00 UTC on the 1st |

Validation, per owner (a provider, or one namespace's share of a provider):

| Condition | Diagnostic detail |
|---|---|
| Attribute missing | `Missing required argument` |
| Two pools with the same label | `Provider "x" pool "p" is declared twice; ...` |
| Unknown meter | `... meters "gb_hours", which is not something Vagabond counts; known meters are executions, requests, gb_seconds, cpu_seconds, seconds.` |
| Unknown period | `... resets "weekly"; known periods are daily, monthly.` |
| `limit` zero or negative | `... has a limit of 0; a pool exists to refuse an execution, so its limit must be positive.` |
| `limit` fractional | HCL decode error; limits are whole numbers |

All carry the summary `Invalid quota pool`. No attribute has a default and no
provider ships preset pools. A provider with no pools is not quota-limited.

## `namespace` block

An owner of jobs, with an optional share of each provider's pools. How shares
combine with provider pools: [Quotas](quotas.md).

```hcl
namespace "ci" {
  # ci's share of aws-lambda. The label is a provider name.
  quota "aws-lambda" {
    pool "compute" {
      meter  = "gb_seconds"
      limit  = 100000
      period = "monthly"
    }
  }
}

# A namespace with no shares: jobs may run in it, limited by provider pools only.
namespace "nightly" {}
```

| Name | Type | Required | Description |
|---|---|---|---|
| label | string | yes | Namespace name; unique across the configuration |
| `quota` | block, repeatable | no | One share per provider |

### `quota` block

| Name | Type | Required | Description |
|---|---|---|---|
| label | string | yes | Name of a configured provider |
| `pool` | block, repeatable | no | Same syntax and validation as [`pool` block](#pool-block) |

Validation:

| Condition | Diagnostic |
|---|---|
| Two namespaces with the same name | `Duplicate namespace` |
| `quota` names a provider that is not configured | `Unknown provider in namespace quota` |
| Two `quota` blocks for one provider in one namespace | `Duplicate namespace quota` |

- `default` exists without being declared. A job naming no namespace runs
  there. Declaring `namespace "default"` gives it shares.
- A job naming an undeclared namespace is refused: `namespace "x" is not
  declared in the configuration`.
- A namespace may sit in its own file in a configuration directory.

## `token` block

An API token the server accepts. Declaring any token turns authentication on:
every route but `/v1/health`, `/.well-known/jwks.json` and
`/.well-known/openid-configuration` then needs one of them, sent in
`X-Vagabond-Token` or as `Authorization: Bearer <secret>`. Without token
blocks the API accepts any client, unless the [`tls` block](#tls-block) asks for
client certificates.

```hcl
# Every namespace, and turning providers off and on.
token "admin" {
  credentials { file = "/etc/vagabond/tokens/admin" }
  management = true
}

# Dispatches CI jobs in ci, and reads what ran in default.
token "ci" {
  credentials { env = "VAGABOND_CI_TOKEN" }

  namespace "ci" {
    policy = "write"
  }

  namespace "default" {
    policy = "read"
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | | Token name; unique. Logs, the [audit log](logging.md#audit-log) and a disabled provider's `By` show it, never the secret |
| `credentials` | block | yes | | Where the secret comes from: [`credentials` block](#credentials-block) |
| `management` | bool | no | `false` | Every access in every namespace, and the routes that turn providers and nodes off and on, drain a node, and collect garbage |
| `namespace` | block, repeatable | unless `management` | | A namespace the token acts in |

### `namespace` block in a token

| Name | Type | Required | Description |
|---|---|---|---|
| label | string | yes | A declared namespace, or `default` |
| `policy` | string | yes | `read` or `write` |

| Policy | Allows in the namespace |
|---|---|
| `read` | Listing and reading jobs, dispatches, executions and their output; planning |
| `write` | Everything `read` does, and registering, running, dispatching, stopping and cancelling |

Any valid token may list nodes and providers. Which route needs what:
[API: Authentication](api.md#authentication).

**The secret:** read once at startup, before the store is opened, with the
whitespace around it removed, so a file written with `echo` works. Unlike a
provider's credential it is never read again; a new secret takes a restart.

Validation:

| Condition | Diagnostic or startup error |
|---|---|
| Two tokens with the same name | `Duplicate token` |
| No `credentials` block | `Missing token secret` |
| `management = true` with `namespace` blocks | `Management token lists namespaces` |
| Neither `management` nor a `namespace` block | `Token allows nothing` |
| A `namespace` naming one that is not declared | `Unknown namespace in token` |
| One namespace named twice in a token | `Duplicate token namespace` |
| A `policy` other than `read` or `write` | `Unknown token policy` |
| Secret under 16 bytes once trimmed | `token "ci": the secret is 5 bytes, and must be at least 16`, exit 1 |
| Two tokens with one secret | `tokens "a" and "b" have the same secret`, exit 1 |
| Secret cannot be read | `token "ci": credential environment variable VAGABOND_CI_TOKEN is not set`, exit 1 |

- A token may sit in its own file in a configuration directory.
- Generate a secret with `openssl rand -hex 32`.
- Over plain HTTP the secret crosses the network as written. Beyond loopback,
  serve the API over TLS with the [`tls` block](#tls-block).
- Tokens and client certificates combine: with both, a request needs a
  certificate and a token, and the token decides what it may do.

## `scheduling` block

How the server ranks providers for a job that does not say. Omitting the block
uses every default.

```hcl
scheduling {
  tiers = "weighted"
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `tiers` | string | no | `strict` | Tier mode: `strict` or `weighted` |

| Mode | Ordering |
|---|---|
| `strict` | By provider [`tier`](#tiers), then by score. A lower tier always ranks first while any of its providers is admitted. |
| `weighted` | By score. The tier is one more scorer, averaged with headroom and affinity, so a higher tier with more headroom can outrank a lower one. |

- A job's `routing { tiers = ... }` overrides this for that job. See
  [Job specification: `routing`](job-specification.md#routing-block).
- Any other value is `Unknown tier mode`, listing the valid modes.
- Scoring details: [Scheduling: Tiers](scheduling.md#tiers).

## `server` block

Where `vagabond server` listens, which other servers it joins, how much
execution output and history it keeps, where it takes requests for services,
the Vault its tasks read secrets from, and the bucket their caches are kept
in. Omitting the block uses every default.

```hcl
server {
  bind       = "0.0.0.0:4747"   # HTTP API
  agent_bind = "0.0.0.0:4748"   # agent connections
  peer_bind  = "0.0.0.0:4752"   # other servers' connections
  join       = ["vagabond-peers.service.consul:4752"]

  max_dispatches      = 128     # dispatches run at once before runs are refused
  max_log_mib         = 16      # output kept per execution, the end of it
  log_retention       = "168h"  # how long after an execution ends
  execution_retention = "720h"  # how long after a dispatch is done
  event_retention     = "168h"  # how long after an event is written

  tls {                         # the API
    cert = "/etc/vagabond/tls/server.crt"
    key  = "/etc/vagabond/tls/server.key"
    ca   = "/etc/vagabond/tls/clients-ca.pem"
  }

  agent_tls {                   # the agent listener, mutual TLS
    cert = "/etc/vagabond/agents/server.pem"
    key  = "/etc/vagabond/agents/server-key.pem"
    ca   = "/etc/vagabond/agents/ca.pem"
  }

  peer_tls {                    # the peer listener and peer dials, mutual TLS
    cert = "/etc/vagabond/peers/server.pem"
    key  = "/etc/vagabond/peers/server-key.pem"
    ca   = "/etc/vagabond/peers/ca.pem"
  }

  proxy {                       # requests for services
    domain = "svc.example.com"
  }

  vault {                       # where tasks read secrets
    address = "https://vault.internal:8200"
  }

  cache {                       # where tasks' caches are kept
    endpoint      = "https://s3.internal:9000"
    bucket        = "vagabond-caches"
    access_key_id = "vagabond"

    credentials {
      env = "VAGABOND_CACHE_SECRET_KEY"
    }
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `bind` | string | no | `127.0.0.1:4747` | `host:port` for the HTTP API |
| `agent_bind` | string | no | `127.0.0.1:4748` | `host:port` [agents](agent.md) dial |
| `peer_bind` | string | when `join` is set | none: no peer listener | `host:port` other servers dial; `4752` by convention ([Multiple servers](deployment.md#multiple-servers)) |
| `join` | list of strings | no | none: joins no server | Every server's `peer_bind` as `host:port`, this one's included. Host names are looked up again every 10 seconds, so one DNS name can stand for every server |
| `max_dispatches` | number | no | `128` | How many dispatches this server runs at once; `0` is no limit. At the limit a run or dispatch is answered `503` with `Retry-After: 5`, and `job run` and `job dispatch` send it again. Periodic launches and dispatches claimed from another server are never refused, and count toward it ([Limits](deployment.md#limits)) |
| `max_log_mib` | number | no | `16` | MiB of each execution's output kept, at least 1. Past it the oldest output is dropped, 256 KiB at a time, so the end is kept. An agent node keeps its own `-max-log-mib`, which should be at least this |
| `log_retention` | duration | no | `"168h"` | How long output is kept after its execution ends, above zero. Only the output is deleted; the records stay until `execution_retention` ([Garbage collection](background-services.md#garbage-collection)) |
| `execution_retention` | duration | no | `"720h"` | How long a done dispatch, its executions and any output they still have are kept after the dispatch is done, above zero. A dispatch is done once every execution has ended and released its quota; one still running or releasing is never deleted ([Garbage collection](background-services.md#garbage-collection)) |
| `event_retention` | duration | no | `"168h"` | How long an event is kept after it is written, above zero: how far back an [event stream](api.md#stream-events) can resume from. Older events are deleted oldest first, whatever the record they name ([Garbage collection](background-services.md#garbage-collection)) |
| `oidc_issuer` | string | no | none: tokens name no issuer | The URL the API is reached at, scheme and host only, such as `https://vagabond.example.com`. Every [identity token](architecture.md#identity-token) names it as `iss`, and the server answers [discovery](api.md#read-the-discovery-document) for it. Every server sharing a store sets the same one |
| `tls` | block | no | plain HTTP | Certificate for the API, and the CA client certificates must chain to |
| `agent_tls` | block | when `agent_bind` is not loopback | plain TCP | Mutual TLS for agents |
| `peer_tls` | block | when `peer_bind` is not loopback | plain TCP | Mutual TLS between servers |
| `proxy` | block | no | none: no service answers | Where requests for services are taken; [`proxy` block](#proxy-block) |
| `vault` | block | no | none: no task reads Vault | [`vault` block](#vault-block) |
| `cache` | block | no | none: every task runs without its cache | [`cache` block](#cache-block) |

The store's output grows to at most executions ended per day, times
`max_log_mib`, times the days in `log_retention`; most tasks print far less
than the ceiling. Records are a few hundred bytes each, kept for the days in
`execution_retention`: a periodic job due every minute keeps 1,440 dispatches
a day. An `execution_retention` shorter than `log_retention` deletes output
with its record, at the shorter of the two. Events are a few hundred bytes
each, kept for the days in `event_retention`: a run of one task that
succeeds first time writes about seven.

An `oidc_issuer` that is not an `http://` or `https://` URL, or that carries
a path, query or fragment, is `Invalid oidc_issuer`: discovery is answered at
the server's root. A trailing `/` is dropped. AWS fetches the discovery
document and the keys itself, so it needs the issuer reachable from the
internet over HTTPS; Google can take the key set uploaded instead.

`tls`, `agent_tls` and `peer_tls` take the same attributes, and the proxy's
`tls` the same without `ca`. A `ca` is a PEM file of one or more CA
certificates, or a directory of them. Every listener requires TLS 1.3. Use a
different CA for each: the agent listener registers a node under any
certificate its CA signed, the peer listener trusts any certificate its CA
signed as a server, and the API accepts any certificate its CA signed. See
[Deployment](deployment.md#network-exposure).

### `tls` block

| Name | Type | Required | Description |
|---|---|---|---|
| `cert` | string | yes | PEM certificate (chain) path |
| `key` | string | yes | PEM private key path |
| `ca` | string | no | CA file or directory API client certificates must chain to |

- Loaded at startup; a bad pair fails with `loading the certificate <cert>:
  ...`, an unreadable `ca` with `loading the CA from <path>: ...`. `SIGHUP`
  reads `cert` and `key` again ([Reloading](#reloading)).
- Covers the API listener only; `agent_tls` covers agents.
- With `ca`, every route but `/v1/health`, `/v1/health/live`,
  `/.well-known/jwks.json` and `/.well-known/openid-configuration` needs a
  client certificate that chains to it: no certificate is a 401, one from
  another CA fails the handshake. See [API: TLS](api.md#tls).
- Without `ca` or [`token` blocks](#token-block) the API has no
  authentication. Anyone who can reach `bind` can register, run and cancel
  jobs, and the server warns at startup when `bind` is not loopback.
- Clients reach a TLS server with `-address https://host:4747`, verifying it
  against `-tls-ca` or the system trust store, and present `-tls-cert` and
  `-tls-key`. See [CLI](cli.md#connecting-to-the-server).

### `agent_tls` block

Mutual TLS on the agent listener. The server presents `cert`, and every agent
must present a certificate `ca` signed.

| Name | Type | Required | Description |
|---|---|---|---|
| `cert` | string | yes | PEM certificate (chain) the server presents to agents |
| `key` | string | yes | Its PEM private key |
| `ca` | string | yes | CA file or directory agent certificates must chain to. Without it: `Missing agent CA` |

- Required when `agent_bind` is not a loopback address. Without it the server
  refuses to start: `agent_bind <addr> is reachable beyond this machine: add
  agent_tls to the server block so agents must present a certificate, or bind
  to 127.0.0.1`. `localhost`, any `127.0.0.0/8` address and `::1` count
  as loopback. An empty host (`:4748`) listens everywhere and counts as not
  loopback.
- An agent registers only under its certificate's common name. Registering
  another name is refused with `PermissionDenied`, so a node can only be
  replaced by an agent holding its certificate.
- The server certificate must carry the name agents dial as a SAN (an IP
  address or DNS name), or agents set `-tls-server-name`.
- Loaded at startup. A handshake not finished within 10 seconds is dropped.
  Generating the certificates: [agent](agent.md#certificates).

### `peer_tls` block

Mutual TLS between servers. A server presents `cert` both on its peer
listener and when it dials another server, and requires the other side's
certificate to chain to `ca`.

| Name | Type | Required | Description |
|---|---|---|---|
| `cert` | string | yes | PEM certificate (chain) this server presents to other servers |
| `key` | string | yes | Its PEM private key |
| `ca` | string | yes | CA file or directory other servers' certificates must chain to. Without it: `Missing peer CA` |

- Required when `peer_bind` is not a loopback address. Without it the server
  refuses to start: `peer_bind <addr> is reachable beyond this machine: add
  peer_tls to the server block so other servers must present a certificate,
  or bind to 127.0.0.1`.
- The certificate must carry, as a SAN, the host each `join` entry names, and
  must be valid for both server and client authentication, since each server
  both answers and dials.
- Have `ca` sign server certificates only. A certificate it signed can
  reserve room on this server's nodes and reach their workloads.
- `join` without `peer_bind` is `Missing peer_bind`; a `join` entry that is
  not `host:port` is `Invalid join address`.

### `proxy` block

Where the server takes HTTP requests for [services](services.md), sending
each to a provider hosting the service
([Job specification: `service` block](job-specification.md#service-block)).

```hcl
server {
  proxy {
    bind   = "0.0.0.0:4750"      # the default
    domain = "svc.example.com"   # every service at <job>.<namespace>.svc.example.com

    tls {
      cert = "/etc/vagabond/tls/proxy.crt"
      key  = "/etc/vagabond/tls/proxy.key"
    }
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `bind` | string | no | `0.0.0.0:4750` | `host:port` the proxy listens on |
| `domain` | string | no | none | Names every service `<job>.<namespace>.<domain>`, beside the hostnames it declares |
| `tls` | block | no | plain HTTP | The `cert` and `key` the proxy presents, as in the [`tls` block](#tls-block), without `ca` |

| Configuration | Result |
|---|---|
| No `proxy` block | No proxy listener. Services are still deployed, and nothing answers at their hostnames |
| No `domain` | A service answers only at the `hostnames` it declares |
| No `tls` | Plain HTTP, for a load balancer in front to end TLS |

- The proxy's default listens on every interface, unlike the server block's
  `bind` and `agent_bind`. A `token` service checks each caller's token; a
  `public` one answers anyone who reaches the address.
- The proxy asks callers for no client certificate, so a `ca` in its `tls`
  block is `Unused proxy CA`.
- The pair loads at startup, a bad one failing with `loading the certificate
  <cert>: ...`, and `SIGHUP` reads it again ([Reloading](#reloading)).
- A wildcard certificate matches one label, so `*.svc.example.com` does not
  cover `thumbnailer.default.svc.example.com`. Name each namespace, as
  `*.default.svc.example.com`.
- Without [`token` blocks](#token-block) the server holds no token, so a
  `token` service answers every request 401.
- A request reaches the service with its `Host` unchanged, and with
  `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` set.
- Routes are built again from the store every 2 seconds, so a deployment
  takes requests within 2 seconds of being ready.
- Each server's proxy starts and reaches instances only on the agent nodes
  connected to that server, and charges only the requests it handled.

### `vault` block

Where the server logs in to Vault for a task with a
[`vault` block](job-specification.md#vault-block). At each submission of such
a task, and each start of a service's instance, the server signs it an
identity token, logs in at Vault's JWT auth method with it, fetches the
task's secrets and renders its templates, and revokes the Vault token unless
a read took out a lease
([Dispatch: Secrets and templates](dispatch.md#secrets-and-templates)). Setting
up Vault: [Deployment: Reading secrets from Vault](deployment.md#reading-secrets-from-vault).

```hcl
server {
  vault {
    address   = "https://vault.internal:8200"
    ca        = "/etc/vagabond/tls/vault-ca.pem"
    auth_path = "jwt-vagabond"         # the default
    role      = "vagabond-workloads"

    default_identity {
      aud = ["vault.io"]               # the default
      ttl = "15m"                      # the default
    }
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `address` | string | yes | | Vault's URL, `http://` or `https://` |
| `ca` | string | no | the system trust store | CA file or directory Vault's certificate must chain to. When set, it is the only CA trusted for Vault |
| `auth_path` | string | no | `jwt-vagabond` | Mount of the JWT auth method tasks log in at. Leading and trailing `/` are trimmed |
| `role` | string | no | none | Role a task logs in as when its own `vault` block names none. Without either, the login names no role and Vault uses the auth method's `default_role` |
| `default_identity` | block | no | `vault.io`, 15 minutes | The token a task logs in with when it declares no `vault_default` [identity](job-specification.md#identity-block) |

`default_identity`:

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `aud` | list of strings | no | `["vault.io"]` | Who the token is for; the Vault role's `bound_audiences` must include one |
| `ttl` | duration | no | `"15m"` | How long the token lives, above zero and at most `12h`. The login uses it at once, so it needs only seconds |

- Signing keys don't need this block: every server makes its own, keeps them
  in the store, rotates them, and publishes their public halves at
  `GET /.well-known/jwks.json`
  ([Architecture: Workload identity](architecture.md#workload-identity)).
- `default_identity` is read each time a token is signed, so a change
  reaches every task once the server restarts, without registering any job
  again.
- Nothing is sent to Vault at startup. A Vault that does not answer, or whose
  certificate does not verify, fails the first task that logs in.
- An `https://` address needs a Vault that offers TLS 1.3, as every Vagabond
  client connection does.
- Each call to Vault has a 30s timeout, retries included. The client library
  makes a call Vault answered with a 5xx or 412 twice more.
- `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` in the server's environment apply
  to the connection, as to any Go HTTP client.

**`VAULT_*` variables:** the client is built from this block alone. Vault's
own variables, such as `VAULT_ADDR` and `VAULT_CACERT`, set nothing, and the
token, namespace and headers the client library takes from `VAULT_TOKEN`,
`VAULT_NAMESPACE` and `VAULT_HEADERS` are cleared. The library still reads
every `VAULT_*` variable when the client is built, so a malformed one in the
server's environment stops startup: a `VAULT_MAX_RETRIES` that is not a
number, a `VAULT_HEADERS` that is not a JSON object of strings, a
`VAULT_CACERT` naming a file that cannot be read. Unset them in the server's
unit or container.

| Condition | Diagnostic or startup error |
|---|---|
| `address` missing | `Missing required argument` |
| `address` not an `http://` or `https://` URL with a host | `Invalid Vault address` |
| `ca` with an `http://` address | `Vault CA without TLS` |
| `auth_path = ""`, or only slashes | `Empty Vault auth_path` |
| `default_identity` `ttl` not a duration, zero, or longer than `12h` | `Invalid default_identity ttl` |
| `ca` missing, or holding no PEM certificate | `vault ca: loading the CA from <path>: ...`, exit 1 |
| A malformed `VAULT_*` variable | `vault client for <address>: ...`, exit 1 |

### `cache` block

The S3-compatible bucket tasks' [caches](job-specification.md#cache-block)
are kept in. At each submission of a task with a `cache` block to a provider
with `provider.caches`, the server looks its key up and signs the URLs the
node restores and saves through; nodes and tasks never see the keys
([Agent: Cache copies](agent.md#cache-copies)).

```hcl
server {
  cache {
    endpoint      = "https://s3.internal:9000"
    bucket        = "vagabond-caches"
    region        = "us-east-1"        # the default
    access_key_id = "vagabond"
    max_age       = "168h"             # the default

    credentials {
      file = "/etc/vagabond/cache-secret-key"
    }
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `endpoint` | string | yes | - | The store's S3 URL, `http://` or `https://`. Only its scheme and host are used, so a store behind a path prefix cannot be. Buckets are addressed by path, as `<endpoint>/<bucket>/<object>` |
| `bucket` | string | yes | - | The bucket. It must exist and hold nothing but caches |
| `region` | string | no | `us-east-1` | The region URLs are signed for. Stores with no regions of their own take the default |
| `access_key_id` | string | yes | - | The access key the server signs with |
| `credentials` | block | yes | - | The access key's secret key, from one source ([`credentials` block](#credentials-block)) |
| `max_age` | duration | no | `"168h"` | How long a saved cache is kept, above zero. [Garbage collection](background-services.md#garbage-collection) deletes everything in the bucket older than this |

- **Objects:** each cache is one archive, a gzipped tar, named
  `<namespace>/<key>`, each byte other than letters, digits, `-` and `_`
  written as `%XX`. A key such as `go-b x/y` is the object
  `default/go-b%20x%2Fy`.
- **Reach:** the signed URLs name `endpoint`, so every agent node must reach
  it by that name. Tasks do not need to: the agent downloads and uploads, not
  the container.
- **Permissions:** the access key needs to read, list, write and delete
  objects in the bucket.
- **Credentials:** resolved once at startup. A secret key rotated later
  takes a restart; until then every lookup fails and tasks run without their
  caches.
- **Calls:** nothing is sent at startup. A store that does not answer, a
  missing bucket or a refused key fails the lookup, and the task runs without
  its cache, with the warning `cache unavailable, the task runs without it`
  ([Logging](logging.md#messages)). A collection pass that cannot reach it
  fails, and is tried again next hour.
- **URLs:** signed with SigV4 for the task's `timeout` plus an hour, at most
  7 days, the longest SigV4 allows.

| Condition | Diagnostic or startup error |
|---|---|
| `endpoint` not an `http://` or `https://` URL with a host | `Invalid cache endpoint` |
| `bucket = ""` | `Missing cache bucket` |
| `access_key_id = ""` | `Missing cache access key` |
| No `credentials` block | `Missing cache credentials` |
| `credentials` naming no source, or more than one | `Missing credential source`, `Ambiguous credential source` |
| `max_age` not a duration, zero or negative | `Invalid max_age` |
| `endpoint`, `bucket`, `access_key_id` missing | `Missing required argument` |
| The secret key cannot be read at startup | `cache credentials: ...`, exit 1 |

## `job_plugin` block

One job plugin: a gRPC server outside Vagabond that a job passes through when
it is registered, dispatched, run or planned, which may change the job or
refuse it, and which may serve tasks' secrets. The block says where the
plugin listens and how it is called; the plugin says which hooks it takes. What a plugin is sent, what it answers and
when it is called: [Job plugins](job-plugins.md).

```hcl
job_plugin "guardrails" {
  address = "127.0.0.1:9000"
}

job_plugin "images" {
  address         = "policy.internal:8443"
  timeout         = "2s"
  failure_policy  = "ignore"
  skip_namespaces = ["ops"]

  tls {
    cert = "/etc/vagabond/tls/plugins.pem"
    key  = "/etc/vagabond/tls/plugins-key.pem"
    ca   = "/etc/vagabond/tls/policy-ca.pem"
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `address` | string | yes | none | `host:port` the plugin serves gRPC on |
| `timeout` | duration | no | `"5s"` | How long each call may take, above zero. A fetch has 60s |
| `failure_policy` | string | no | `"fail"` | What a call that gets no usable answer does: `fail` refuses the submission with a 503, `ignore` skips the plugin with a warning. A failed fetch always fails the run |
| `skip_namespaces` | list of strings | no | `[]` | Namespaces whose jobs are never sent to the plugin. A secret naming the plugin is fetched in any namespace |
| `tls` | block | unless `address` is loopback | plain text | The `cert` and `key` the server presents to the plugin, and the `ca` the plugin's certificate must chain to, the system trust store when unset |

- Plugins are called in the order declared.
- The label names the plugin in log lines, metrics, warnings and refusals, so
  two plugins may not share one.
- A plugin is sent every job submitted to the namespaces it covers, secret
  metadata included, and may serve secrets, so only an address on this machine (`localhost`,
  `127.0.0.0/8` or `::1`) may be called without `tls`. The plugin's
  certificate must name the host in `address`.
- The server connects at the first call, not at startup, so a plugin that is
  down does not stop the server starting.
- `SIGHUP` reads `cert` and `key` again ([Reloading](#reloading)).
- `skip_namespaces` names that are not declared are not checked, and skip
  nothing.

| Condition | Diagnostic or startup error |
|---|---|
| `address` missing | `Missing required argument` |
| `address` not a host and port | `Invalid job plugin address` |
| `address` not on loopback, and no `tls` block | `Job plugin without TLS` |
| Two plugins with one name | `Duplicate job plugin` |
| `failure_policy` other than `fail` or `ignore` | `Unknown failure_policy` |
| `timeout` that does not parse, or is not above zero | `Invalid timeout` |
| A `tls` block whose files cannot be read | `job plugin "<name>" tls: ...`, exit 1 |

## `store` block

The database holding jobs, dispatches, executions and quota usage. Schema,
migrations and operations: [Database](database.md).

```hcl
store {
  dsn = "postgres://vagabond@db.internal:5432/vagabond?sslmode=verify-full"
}
```

| Name | Type | Required | Description |
|---|---|---|---|
| `dsn` | string | yes | PostgreSQL or CockroachDB connection string, URL or `key=value` form |

| Condition | Result |
|---|---|
| Block absent | `vagabond server` exits: `The server needs a store block, or -dev to keep everything in memory.` |
| `store {}` | `Missing required argument` for `dsn` |
| `dsn = ""` | `Empty store DSN` |
| Block present with `-dev` | Warning; the block is ignored and everything is kept in memory |
| Database unreachable at startup | `could not open the store: ...`, exit 1 |

- The password can stay out of the DSN: `PGPASSWORD` and `~/.pgpass` are read.
- Migrations apply at startup.

## Multiple accounts

The same plugin registered twice, told apart by name and by `meta`:

```hcl
provider "gcp-us" {
  type = "cloud-run"

  config {
    project                 = "my-project"
    region                  = "us-central1"
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  credentials { file = "/etc/vagabond/gcp.json" }
  meta        { region = "us-central1" }
}

provider "gcp-eu" {
  type = "cloud-run"

  config {
    project                 = "my-project"
    region                  = "europe-west1"
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  credentials { file = "/etc/vagabond/gcp.json" }
  meta        { region = "europe-west1" }
}
```

A job selects between them with a constraint:

```hcl
constraint {
  attribute = "provider.meta.region"
  operator  = "="
  value     = "europe-west1"
}
```

Each provider has its own pools; two providers on one account do not share a
budget.

## Diagnostics

Configuration is decoded with the same HCL machinery job files use.

- Problems are reported in two passes. Decoding and validation (syntax,
  unknown blocks, duplicates, server settings and its `vault` and `cache`
  blocks, tiers, pools, credential sources, namespace quotas, tokens, job
  plugins) report every problem at once; any error exits before a provider is
  built. Building then reports every provider's problems at once: `meta`
  values, credential resolution, its `config` block, unknown types.
- A provider with an invalid `meta` is not built further; its credential and
  `config` problems appear on the next run.
- Each `pool` block reports its first problem only: duplicate label, then
  meter, period, limit.
- Parse and decode errors carry file, line and column. Validation errors
  (duplicates, pools, credentials) name the provider, namespace or pool
  instead.
- Any error exits `vagabond server` with status 1 before it listens.

```text
Duplicate provider
  Two providers are named "aws-lambda". The name is what a job's provider list refers to, so it must identify one.
Invalid quota pool
  Provider "aws-lambda" pool "compute" meters "gb_hours", which is not something Vagabond counts; known meters are executions, requests, gb_seconds, cpu_seconds, seconds.
```

Other startup errors:

| Message | Cause |
|---|---|
| `No providers are configured, so there is nothing to run on.` | Configuration decoded with zero `provider` blocks |
| `listening for agents on <addr>: ...` | `agent_bind` in use or not bindable |
| `listening for API requests on <addr>: ...` | `bind` in use or not bindable |
| `listening for other servers on <addr>: ...` | `peer_bind` in use or not bindable |
| `listening for services' requests on <addr>: ...` | The `proxy` block's `bind` in use or not bindable |
| `invalid value "x" for flag -log-level: use debug, info, warn or error` | Bad `-log-level` |
| `Cannot read configuration` | A discovered path that cannot be read |
| `loading the certificate <cert>: ...` | `tls`, `agent_tls` or `proxy` `tls` pair unreadable or mismatched |
| `loading the CA from <path>: ...` | `tls` or `agent_tls` `ca` missing, or holding no PEM certificate |
| `agent_bind <addr> is reachable beyond this machine: ...` | Non-loopback `agent_bind` without `agent_tls` |
| `token "<name>": ...`, `tokens "<a>" and "<b>" have the same secret` | A token secret that cannot be read, is too short, or is shared ([`token` block](#token-block)) |
| `vault ca: loading the CA from <path>: ...`, `vault client for <address>: ...` | The `vault` block's `ca` cannot be loaded, or a `VAULT_*` variable is malformed ([`vault` block](#vault-block)) |
| `cache credentials: ...` | The `cache` block's secret key cannot be read ([`cache` block](#cache-block)) |

A non-loopback `bind` with neither a `tls` `ca` nor a `token` block starts,
with the warning `The API on <addr> is reachable beyond this machine and
accepts any client. Declare a token block so requests must carry a token, or
name a ca in the server block's tls block so clients must present a
certificate.`

Certificates load after the store is opened and migrated.

## Complete example

```hcl
# /etc/vagabond.d/vagabond.hcl

server {
  bind       = "0.0.0.0:4747"
  agent_bind = "10.0.0.5:4748"

  tls {
    cert = "/etc/vagabond/tls/server.crt"
    key  = "/etc/vagabond/tls/server.key"
    ca   = "/etc/vagabond/tls/clients-ca.pem"
  }

  agent_tls {
    cert = "/etc/vagabond/agents/server.pem"
    key  = "/etc/vagabond/agents/server-key.pem"
    ca   = "/etc/vagabond/agents/ca.pem"
  }

  proxy { # plain HTTP, behind a load balancer that ends TLS
    domain = "svc.example.com"
  }

  vault {
    address = "https://vault.internal:8200"
    ca      = "/etc/vagabond/tls/vault-ca.pem"
    role    = "vagabond-workloads"
  }

  cache {
    endpoint      = "https://s3.internal:9000"
    bucket        = "vagabond-caches"
    access_key_id = "vagabond"

    credentials {
      file = "/etc/vagabond/cache-secret-key"
    }
  }
}

# examples/job-plugins/guardrails, beside the server.
job_plugin "guardrails" {
  address = "127.0.0.1:9000"
}

store {
  # Password from PGPASSWORD or ~/.pgpass.
  dsn = "postgres://vagabond@db.internal:5432/vagabond?sslmode=verify-full"
}

# Tiers order strictly unless a job says otherwise; this is the default.
scheduling {
  tiers = "strict"
}

provider "gcp-cloud-run" {
  type = "cloud-run"

  config {
    project                 = "my-project"
    region                  = "us-central1"
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  credentials {
    file = "/etc/vagabond/gcp-dispatcher.json"
  }

  meta {
    region = "us-central1"
    kind   = "cloud"
  }

  # 80% of the free tier for Jobs: 240,000 vCPU-seconds and 450,000 GiB-seconds.
  pool "cpu" {
    meter  = "cpu_seconds"
    limit  = 192000
    period = "monthly"
  }

  pool "memory" {
    meter  = "gb_seconds"
    limit  = 360000
    period = "monthly"
  }
}

provider "aws-lambda" {
  type = "lambda"
  tier = 1 # only when homelab and gcp-cloud-run are both rejected

  config {
    region = "us-east-1"
  }

  # Prints credential_process JSON.
  credentials {
    exec = ["aws", "configure", "export-credentials", "--format", "process"]
  }

  meta {
    region = "us-east-1"
    kind   = "cloud"
  }

  pool "invocations" {
    meter  = "executions"
    limit  = 1000000
    period = "monthly"
  }

  pool "compute" {
    meter  = "gb_seconds"
    limit  = 400000
    period = "monthly"
  }

  # A daily cap inside the monthly one.
  pool "compute-daily" {
    meter  = "gb_seconds"
    limit  = 13000
    period = "daily"
  }
}

provider "homelab" {
  type = "containerd"

  meta {
    kind = "homelab"
  }
}

# Kept configured, never selected.
provider "gcp-eu" {
  type    = "cloud-run"
  enabled = false

  config {
    project                 = "my-project"
    region                  = "europe-west1"
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  credentials {
    file = "/etc/vagabond/gcp-dispatcher.json"
  }
}

namespace "ci" {
  quota "aws-lambda" {
    pool "compute" {
      meter  = "gb_seconds"
      limit  = 200000
      period = "monthly"
    }
  }

  quota "gcp-cloud-run" {
    pool "memory" {
      meter  = "gb_seconds"
      limit  = 180000
      period = "monthly"
    }
  }
}

namespace "nightly" {}

token "admin" {
  credentials { file = "/etc/vagabond/tokens/admin" }
  management = true
}

token "ci" {
  credentials { env = "VAGABOND_CI_TOKEN" }

  namespace "ci" {
    policy = "write"
  }
}
```
