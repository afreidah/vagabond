<p align="center">
  <br>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/logo-light.png">
    <img alt="Vagabond" src="docs/assets/logo-light.png" width="420">
  </picture>
  <br>
  <br>
</p>

<p align="center">
  <a href="https://github.com/afreidah/vagabond/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/afreidah/vagabond/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://sonarcloud.io/summary/new_code?id=afreidah_vagabond"><img alt="Coverage" src="https://sonarcloud.io/api/project_badges/measure?project=afreidah_vagabond&metric=coverage"></a>
  <a href="https://sonarcloud.io/summary/new_code?id=afreidah_vagabond"><img alt="Quality Gate" src="https://sonarcloud.io/api/project_badges/measure?project=afreidah_vagabond&metric=alert_status"></a>
</p>

<p align="center">
  <strong><a href="https://vagabond.munchbox.cc">Project website</a></strong>
</p>

Vagabond runs containers and functions on whichever backend can take them,
managed cloud platforms or your own hosts, and records what each one used. A
job is written in HCL, and the server chooses where it runs.

It runs two kinds of work:

- **Batch jobs** run to completion. For each task, the server rules out the
  backends that cannot run it, by constraints, resources, cost limit or quota
  left, ranks the rest, and runs the task on the first.
- **Services** answer HTTP. A service is deployed to every backend that can
  host it, and the server's proxy sends each request to the highest ranked
  backend with quota left.

Every run and request is charged to quota pools set per backend, such as a
platform's free allowance. Unless a job allows a cost, a backend whose pools
are spent takes none of its work until they reset. `job plan` shows each
backend with its score, or the reason it was ruled out.

The backends are Google Cloud Run, Google Cloud Build, IBM Code Engine, AWS
Lambda, OCI Functions, and hosts running `vagabond agent`, which run work in
containerd or in Firecracker microVMs.

The CLI, job format and server/agent layout follow HashiCorp Nomad. Vagabond
does not use or require Nomad.

## Features

- Nomad-style HCL job files, validated with line-and-column diagnostics.
- Admission: 16 checks across policy, availability, capability and quota.
  `max_cost_usd` defaults to 0; a job must raise it to run on a backend that
  bills.
- Ranking: admitted providers are scored and one is selected. Tiers are
  `strict` (lower tier always wins) or `weighted` (tier averaged into the
  score).
- Dispatch: submit, watch, collect output, release what the execution left on
  the provider. Reroutes when a provider stops responding. A 401 or 403 makes
  the provider reload its credentials and retry once.
- Quota ledger: budget pools per provider, in executions, requests,
  GB-seconds, CPU-seconds or seconds, reset daily or monthly, with optional per-namespace
  shares. Reservations are atomic across processes. Settlement uses the
  platform's billed usage when it reports one.
- Registered jobs: versioned on change, dispatched by name, parameterized with
  declared keys, each required or optional and possibly secret, where the
  job's `meta` block gives an optional key its default. Tasks receive
  `VAGABOND_META_<KEY>`. Each dispatch keeps the metadata it ran with, a secret
  key's value withheld, and `GET /v1/dispatches` lists a job's dispatches by
  state.
- Secrets: a task's `secret` blocks read Vault, or a job plugin's fetch
  hook, into its config and environment as `${secret.<name>.<key>}`, and its
  `template` blocks with `{{ with secret "..." }}` read Vault into its
  environment, or into files under `/local` and `/secrets` on the agent
  pools. For Vault the server signs the task an identity token, logs in to
  Vault's JWT auth method with it at submit, and publishes its rotating
  signing keys at `/.well-known/jwks.json`.
- Workload identity: a task's `identity` blocks ask the server for signed
  tokens naming the task, for the audiences they list, handed over in its
  environment or as files. With `oidc_issuer` set, the server answers OpenID
  Connect discovery, so a cloud's workload identity federation can trust the
  tokens.
- Caches: a task's `cache` block names directories, such as a module or
  build cache, and the key they are kept under in an S3-compatible bucket.
  On `containerd` agent nodes a run starts from the cache saved under its
  key, or the newest under a restore key, and saves its own after exiting 0;
  elsewhere the task runs without it. The server signs every URL, so nodes
  hold no bucket credentials.
- Periodic jobs: a registered job with a `periodic` block launches whenever
  one of its crons matches, in a time zone of its choosing, once across every
  server sharing the store, optionally skipping a launch while the last one
  runs.
- Services: a job of `type = "service"` runs one container that answers
  HTTP. Registering it deploys it to every provider that can host it, and a
  new version replaces the old one on each provider once it is ready. The
  server's proxy matches each request to a service by hostname, checks the
  caller's API token unless the service is public, and sends it to the best
  ranked provider with quota left, trying the next when one fails before
  answering a request with no body. Instance time and requests are charged to
  the provider's pools. On agent nodes an instance starts when a request
  needs one, up to `max_instances`, and stops once idle. Agent pools are the
  backends that host services today.
- Namespaces, declared in configuration.
- Execution history: every dispatch and attempt for 30 days by default, with
  its whole output up to a 16 MiB ceiling that keeps the end, for 7 days.
- Live output: the server copies each task's output into its store while the
  task runs, from Cloud Run, Cloud Build, Code Engine and agent nodes, and
  `job run`, `job dispatch` and `execution logs -f` print it as it is stored,
  from the first line however late they attach, every byte once.
- Server: HTTP API over the same operations, optionally over TLS with client
  certificates and API tokens. Dispatches are leased; a server resumes ones a dead process
  left running.
- Audit log: one line for every request that changes something and every
  request refused, naming the caller and what it acted on, written at every
  log level.
- Store outages: new work is refused with 503, running work finishes, and what
  the outage lost is repaired when the store returns. `GET /v1/health` reports
  it.
- Store: Postgres or CockroachDB.
- Agent nodes: `vagabond agent` registers a node into a pool and runs tasks on
  its containerd, or in a Firecracker microVM each with `-firecracker`, limited
  to the agent's cgroup. Off loopback, agents connect over mutual TLS and
  register under their certificate's name.
- Isolation: every provider publishes how it keeps workloads apart, as
  `provider.isolation`, so a task can demand a virtual machine of its own.

Backends:

| Backend | Driver | Doc |
|---|---|---|
| Google Cloud Run Jobs | `container` | [cloud-run.md](docs/providers/cloud-run.md) |
| Google Cloud Build | `container` | [cloud-build.md](docs/providers/cloud-build.md) |
| IBM Code Engine Jobs | `container` | [code-engine.md](docs/providers/code-engine.md) |
| AWS Lambda | `function` | [lambda.md](docs/providers/lambda.md) |
| OCI Functions | `function` | [oci-functions.md](docs/providers/oci-functions.md) |
| Agent nodes in containers (`vagabond agent`, `containerd` provider) | `container` | [containerd.md](docs/containerd.md) |
| Agent nodes in microVMs (`vagabond agent -firecracker`, `firecracker` provider) | `container` | [firecracker.md](docs/firecracker.md) |

The `worker` driver is modeled and admitted; no plugin implements it yet.

## Server and CLI

- `vagabond server` holds the providers, stores and scheduling, and serves the
  [HTTP API](docs/api.md).
- Every command but `server`, `agent` and `job validate` is an API client,
  finding the server with `-address` or
  `$VAGABOND_ADDR` (default `http://127.0.0.1:4747`), with `-token` or
  `$VAGABOND_TOKEN` for a server that declares API tokens, and `-tls-*` or
  `$VAGABOND_TLS_*` for one that requires a client certificate. Runners need
  an address and a token or certificate, not cloud or database credentials.
- `vagabond server -dev` keeps every store in memory, for development and
  single-machine use.
- `job validate` is local, and job files are validated locally before they are
  sent.
- `vagabond agent` dials the server's agent address (default
  `127.0.0.1:4748`); the server calls back down that connection, and reaches
  service instances on the node through tunnels on it.
- With a `proxy` block, `vagabond server` also takes services' requests on a
  listener of its own (default `0.0.0.0:4750`), plain or TLS, matched by
  hostname ([services.md](docs/services.md)).

## Quickstart

```bash
make build

./vagabond server -dev -config examples/config.hcl &

./vagabond job plan -meta version=1.2.3 examples/go-test.vagabond.hcl
```

```
go-test.test (container)
ibm-code-engine     admitted  tier 0           score 90  observed 2026-09-21 07:30:59Z
gcp-cloud-run       admitted  tier 0           score 23  observed 2026-09-21 07:30:59Z
aws-lambda          rejected  not-allowlisted  The job routes only to ibm-code-engine, gcp-cloud-run.
cloudflare-workers  rejected  not-allowlisted  The job routes only to ibm-code-engine, gcp-cloud-run.
Tiers: strict
Selected: ibm-code-engine
Estimated cost: free
```

The example config uses fake providers, so this needs no cloud account.
See [quickstart.md](docs/quickstart.md). `make install` puts the binary on your
`PATH`; `make install BINDIR=$HOME/.local/bin` does so without sudo.

## Commands

| Command | Does |
|---|---|
| `job validate <file>` | Parse and validate |
| `job plan <file or name>` | Show where each task would run, and why |
| `job run <file>` | Run a job file without registering it |
| `job register <file>` | Store a job as a new version when it changed; a periodic job then launches on its schedule, and a service is deployed |
| `job dispatch <name>` | Run a registered job's current version |
| `job status [name]` | Registered jobs, or one job's versions and recent executions, and a service's deployments |
| `job stop <name>` | Stop a registered job from being dispatched, and remove a service's deployments |
| `node status` | Connected agent nodes |
| `node disable <name>`, `node enable <name>` | Stop new work going to an agent node, and let it go there again |
| `node drain [-deadline 1h] <name>` | Take a node out of service: no new work, and workloads still running at the deadline are stopped so their jobs run elsewhere |
| `provider status [name]` | Configured providers and their quota left; one provider's pools in full |
| `provider disable <name>`, `provider enable <name>` | Stop new work going to a provider, on every server sharing the store, and let it go there again |
| `agent` | Run the agent on a node that executes workloads ([agent.md](docs/agent.md)) |
| `execution list` | A namespace's recent executions, narrowed by job, state and provider |
| `execution status <id>` | One execution's record and result |
| `execution logs <id>` | One execution's stored output, or with `-f` followed as it is stored |
| `dispatch list` | A namespace's recent runs, narrowed by job and state |
| `dispatch status <id>` | One run and every execution it created |
| `system gc` | Delete output and done dispatches past the server's retention now, rather than at its hourly pass |
| `server [-dev]` | Serve the [HTTP API](docs/api.md), accept agents, and with a `proxy` block take services' requests |

## Job file

```hcl
job "go-test" {
  routing {
    providers    = ["gcp-cloud-run"]
    max_cost_usd = 0

    constraint {
      attribute = "provider.architecture"
      operator  = "set_contains"
      value     = "amd64"
    }
  }

  task "test" {
    driver = "container"

    config {
      image   = "golang:1.27"
      command = "go"
      args    = ["test", "./..."]
    }

    resources {
      cpu    = 1000   # millicores
      memory = 2048   # MiB
    }

    timeout = "15m"
  }
}
```

## Architecture

```
  vagabond job ...          vagabond agent (per node)
        |  HTTP /v1                 |  gRPC over yamux, agent dials
        v                           v
  +------------------------------------------------+
  |                vagabond server                 |
  |                                                |
  |  jobspec   parse, validate, substitute meta.*  |
  |     |                                          |
  |  admission 16 checks, 4 tiers                  |
  |     |      --> rejections: reason, detail      |
  |  ranking   scorers in [0,1], score is the mean |
  |     |                                          |
  |  dispatch  reserve, submit, watch, release,    |
  |            settle; reroute on outage           |
  |                                                |
  |  deployer  each service onto every provider    |
  |            that can host it                    |
  |  proxy     requests by hostname, best ranked   |
  |            provider with quota left first      |
  +------------------------------------------------+
        |                                     |
        v                                     v
   providers, one per execution option   store: jobs, dispatches,
     cloud-run      Cloud Run Jobs       executions, deployments,
     cloud-build    Cloud Build          quota
     code-engine    Code Engine Jobs     (Postgres / CockroachDB)
     lambda         AWS Lambda
     oci-functions  OCI Functions
     containerd     agent node containers
     firecracker    agent node microVMs
```

- The CLI holds no credentials; the server holds provider credentials and the
  store.
- Admission never calls a provider. It reads capability and quota snapshots
  gathered ahead of time, so a plan works offline and reserves nothing.
- Provider plugins translate a task to their platform's API and classify its
  failures. Scheduling, retry and accounting stay in the control plane.
- A provider that hosts services also deploys one under an ID the server
  chooses and hands the proxy a transport to it. Routing, metering and quota
  stay in the server.
- Three architectural boundaries are enforced by `depguard`.

Details: [architecture.md](docs/architecture.md).

## Documentation

| Topic | Doc |
|---|---|
| First run | [quickstart.md](docs/quickstart.md) |
| Architecture and boundaries | [architecture.md](docs/architecture.md) |
| Interactive diagrams of each part | [vagabond.munchbox.cc/diagrams](https://vagabond.munchbox.cc/diagrams/) |
| Job file syntax | [job-specification.md](docs/job-specification.md) |
| Request-driven services: deployments, the proxy, instances, metering | [services.md](docs/services.md) |
| Commands and flags | [cli.md](docs/cli.md) |
| HTTP API | [api.md](docs/api.md) |
| Admission checks, reason codes, ranking | [scheduling.md](docs/scheduling.md) |
| Meters, pools, namespace shares, the ledger | [quotas.md](docs/quotas.md) |
| Records, leases, retries, reroute, release | [dispatch.md](docs/dispatch.md) |
| Every configuration block | [configuration.md](docs/configuration.md) |
| Running the server and agents | [deployment.md](docs/deployment.md) |
| Postgres, CockroachDB, migrations, schema | [database.md](docs/database.md) |
| Periodic loops in the server and agent | [background-services.md](docs/background-services.md) |
| Log format, components, fields and messages | [logging.md](docs/logging.md) |
| Prometheus metrics, traces, pprof, the dashboard | [telemetry.md](docs/telemetry.md) |
| The agent on your own nodes, its pools and placement | [agent.md](docs/agent.md) |
| Workloads in containers on agent nodes | [containerd.md](docs/containerd.md) |
| Workloads in Firecracker microVMs | [firecracker.md](docs/firecracker.md) |
| Google Cloud Run Jobs | [providers/cloud-run.md](docs/providers/cloud-run.md) |
| Google Cloud Build | [providers/cloud-build.md](docs/providers/cloud-build.md) |
| IBM Code Engine Jobs | [providers/code-engine.md](docs/providers/code-engine.md) |
| AWS Lambda | [providers/lambda.md](docs/providers/lambda.md) |
| OCI Functions | [providers/oci-functions.md](docs/providers/oci-functions.md) |
| Writing a provider plugin | [writing-a-provider.md](docs/writing-a-provider.md) |
| Job plugins: changing and refusing jobs before they run, and serving secrets | [job-plugins.md](docs/job-plugins.md) |
| Coding conventions | [style-guide.md](docs/style-guide.md) |
| Build, test, contribute | [CONTRIBUTING.md](CONTRIBUTING.md) |

## Roadmap

Not implemented yet. Tracked in [issues](https://github.com/afreidah/vagabond/issues).

- Workloads beyond one run to completion: consumers dispatched from an
  external queue's depth, and
  long-running jobs that checkpoint before a run limit or an exhausted pool
  and resume on the next provider, with checkpoint and restore on agent nodes
  for jobs that have no checkpoint code of their own.
- Jobs: artifacts, checking out a task's source, variables, and exec into a
  running execution.
- CI: commit statuses and push webhooks.
- Own nodes: Firecracker on arm64.
- Server: degraded mode that keeps dispatching through a store outage, and an
  image policy.
- Operations: blocking queries, robustness tests, and version gating for
  rolling upgrades.
- Interfaces: a web interface and a read-only terminal UI.
- Providers: a `worker` plugin.
- A Nomad task driver that dispatches to Vagabond.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the build and test workflow and
[style-guide.md](docs/style-guide.md) for conventions.
