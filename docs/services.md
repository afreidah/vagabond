---
title: "Services"
seoTitle: "Services: Request-Driven Endpoints That Scale to Zero"
description: "Service jobs: deploying an image to every provider that can host it, the proxy that takes each request at the service's hostname, token and public access, instances that start on demand and stop when idle, request metering, and failure modes."
weight: 240
---

A service is a job whose one task is a container image listening on a port.
Vagabond deploys it to every provider that can host it, and the proxy in
`vagabond server` takes each HTTP request at the service's hostname and sends
it to the best-ranked provider with allowance left. Nothing runs while no
requests arrive: an instance starts on the first request and stops once it has
gone idle.

Each request, and the instance time it causes, is charged against the quota
pools of the provider that answered it, so a service is admitted, ranked and
limited by the same pools as batch work.

Agent pools (the [`containerd`](containerd.md) and
[`firecracker`](firecracker.md) providers) are the platforms that host
services today. A provider that cannot host one is rejected with
`service-unsupported` (see [scheduling](scheduling.md)).

## Writing a service

```hcl
job "thumbnailer" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image = "registry.example.com/thumbnailer:v3"
    }

    resources {
      cpu    = 1000
      memory = 512
    }

    service {
      port          = 8080
      concurrency   = 50
      max_instances = 3
      access        = "public"
      hostnames     = ["thumbs.example.com"]

      check {
        path = "/healthz"
      }
    }
  }
}
```

A service job has exactly one task, with the `container` driver and a
`service` block. `routing`, `resources`, `env`, `network` and `execution` work
as they do for a batch job, and `vault` and `template` render for each
instance ([Secrets](#secrets)). A service runs until it is stopped, so
`periodic`, `parameterized`, `timeout` and `retry` are refused. Every
attribute, default and diagnostic is in the
[job specification](job-specification.md#service-block).

| Attribute | Default | Meaning |
|---|---|---|
| `port` | required | The port the image listens on |
| `concurrency` | `80` | Requests one instance takes at once |
| `max_instances` | `1` | Most instances one provider runs at once |
| `access` | `"token"` | `token`: callers present a Vagabond token. `public`: anyone who reaches the proxy |
| `hostnames` | none | Hostnames the service answers at, beside its generated one |
| `check.path` | none | Path an instance answers with a status below 400 before it takes requests. Without it, an instance is ready once its port accepts a connection |

`examples/web-service.vagabond.hcl` is this service with a
[`routing`](job-specification.md#routing-block) block that sends it only to
providers in a `free` group, as it would a batch job.

## Deploying

`vagabond job register` stores the service and deploys it. `job plan` shows
where it would go before anything is stored. For `hello-web`, the busybox page
[Writing a Service](https://vagabond.munchbox.cc/guides/writing-jobs/services/)
builds, on a server with two agent pools and four cloud providers:

```shell
$ vagabond job plan hello-web.vagabond.hcl
hello-web.web (container)
homelab/oraclearm1          admitted  tier 1               score 100  observed 2026-12-14 17:56:57Z
homelab/oraclearm2          admitted  tier 1               score 100  observed 2026-12-14 17:56:57Z
homelab/nomad-client-04     admitted  tier 1               score 100  observed 2026-12-14 17:56:57Z
homelab-vm/nomad-client-04  admitted  tier 1               score 100  observed 2026-12-14 17:56:57Z
gcp-cloud-build             rejected  service-unsupported  The task is a service, and this provider hosts none.
gcp-cloud-run               rejected  service-unsupported  The task is a service, and this provider hosts none.
ibm-code-engine             rejected  service-unsupported  The task is a service, and this provider hosts none.
oci-functions               rejected  driver-unsupported   The task uses the container driver and this provider offers function.
Tiers: strict
Deploys to: homelab, homelab-vm
Requests go first to: homelab
$ vagabond job register hello-web.vagabond.hcl
Job "hello-web" registered as version 1 in namespace "default".
```

A service is deployed to every provider its plan lists under `Deploys to`:
every provider admission accepts, then every provider rejected only for
reasons that may clear (`quota-exhausted`, `provider-disabled`,
`node-disabled`, `provider-unhealthy`), so it takes requests once the reason
clears. `Requests go first to` names the best-ranked one.

`job run` refuses a service, since a service has no run to wait for, and
`job dispatch` refuses a registered one.

### Deployments

A deployment is one version of a service on one provider. Every server runs a
deploy pass every 5 seconds, and at once after a `job register` or `job stop`
on it, that moves each deployment through these states:

| State | Meaning |
|---|---|
| `deploying` | Recorded and handed to the provider, not ready yet |
| `ready` | The provider can take requests for it. The proxy routes only to ready deployments |
| `failed` | The provider refused it, or it was not ready within 10 minutes. `DETAIL` in `job status` says why. Deployed again after 5 minutes |
| `removing` | No longer wanted. The proxy stops routing to it, the provider is asked to remove it, and then its record is deleted |

On an agent pool a deployment is ready at once: deploying only checks the
task, and instances start when requests arrive.

`vagabond job status <name>` lists a service's deployments in place of
dispatches and executions, with the instances running for each. After a few
requests to `hello-web`, `homelab` runs one instance:

```shell
$ vagabond job status hello-web
Name      = hello-web
Namespace = default
Version   = 1
Status    = registered

Versions
VERSION  REGISTERED
1        2026-12-14 18:02:47Z

Deployments
PROVIDER    VERSION  STATE  INSTANCES  UPDATED               DETAIL
homelab     1        ready  1          2026-12-14 18:02:47Z
homelab-vm  1        ready  0          2026-12-14 18:02:47Z
```

| Column | Meaning |
|---|---|
| `PROVIDER`, `VERSION` | Where, and which version of the job |
| `STATE` | One of the states above |
| `INSTANCES` | Instances the agent nodes connected to this server, or to one it has joined, report running for it |
| `UPDATED`, `DETAIL` | When the state last changed, and why a deployment failed |

### New versions

Registering a changed service makes a new version, and the deploy pass deploys
it to every provider its plan lists. On each provider the older version keeps
answering until the new one is ready there; then the older one is removed. A
provider the new version no longer admits, as after a routing change, has its
deployment removed.

### Stopping

`vagabond job stop <name>` deregisters the service. The next deploy pass marks
every deployment `removing`, and its hostnames stop answering once the proxy's
routes are rebuilt, within 2 seconds. On an agent pool the server then cancels
the running instances. Registering the service again deploys it anew.

```shell
$ vagabond job stop hello-web
Job "hello-web" stopped in namespace "default".
$ vagabond job status hello-web
Name      = hello-web
Namespace = default
Version   = 1
Status    = stopped

Versions
VERSION  REGISTERED
1        2026-12-14 18:02:47Z

Deployments
No deployments.
```

## The proxy

The proxy is a listener of its own in `vagabond server`, beside the API and
the agent listener. It starts only with a `proxy` block in the server's
[configuration](configuration.md):

```hcl
server {
  proxy {
    bind   = "0.0.0.0:4750"
    domain = "svc.example.com"

    tls {
      cert = "/etc/vagabond/proxy.crt"
      key  = "/etc/vagabond/proxy.key"
    }
  }
}
```

| Attribute | Default | Meaning |
|---|---|---|
| `bind` | `0.0.0.0:4750` | Where the proxy listens |
| `domain` | none | Every service answers at `<job>.<namespace>.<domain>`. Without it, a service answers only at its `hostnames` |
| `tls` | none | The certificate the proxy presents. Without it the proxy serves plain HTTP, for a load balancer in front to end TLS. Reloaded on SIGHUP |

Without a `proxy` block, services still deploy, but nothing answers at their
hostnames.

### Hostnames and DNS

With `domain = "svc.example.com"`, the service `thumbnailer` in namespace
`default` answers at `thumbnailer.default.svc.example.com`. Point a wildcard
record, `*.svc.example.com`, at the server or at the load balancer in front
of it, and give the proxy a wildcard certificate for the same name, or end TLS
at the load balancer.

A hostname a service declares in `hostnames` needs its own DNS record pointing
at the same place, and a certificate that covers it. Hosts are matched without
regard to case and without a trailing dot. When two services claim the same
hostname, the first in namespace and then name order keeps it, and the other
does not answer at it.

### Access

A `token` service, the default, answers only requests whose
`X-Vagabond-Token` header carries a server API token with read on the
service's namespace, or a management token (see
[tokens](configuration.md#token-block)). The proxy removes the header before
the request reaches the instance, for public services too. `Authorization` is
passed through untouched, for the service's own authentication.

```shell
$ curl -s -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-web.default.svc.example.com/
hello from vagabond
$ curl -s -o /dev/null -w '%{http_code}\n' https://hello-web.default.svc.example.com/
401
```

A `public` service answers anyone who can reach the proxy.

### Responses from the proxy

Once an instance's response headers arrive, the response passes through
unchanged, streamed and upgraded connections included. The proxy sets
`X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto`. It answers on
its own only in these cases:

| Status | Cause |
|---|---|
| `404` | No service answers at the request's host: no registered service claims it, or the service is stopped |
| `401` | A `token` service, and the request carries no token, or one the server does not know |
| `403` | A `token` service, and the token has no read on the service's namespace |
| `502` | The provider failed to answer a request with a body, which the failed attempt consumed, so it is not sent again |
| `503` | No provider can answer now: no deployment is ready, or every provider failed or was passed over because its quota pools refused |

The body of each is one line of plain text. For a host no service claims, and
for a service whose only provider failed to start an instance:

```shell
$ curl -s https://anything.default.svc.example.com/
No service answers at anything.default.svc.example.com.
$ curl -s -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-vm.default.svc.example.com/
No provider can answer for service hello-vm now.
```

## Choosing a provider per request

The proxy rebuilds its routes every 2 seconds from the store: for each
registered service, the newest ready deployment on each provider, the
providers ordered as a plan ranks them, with each provider's
[tier](scheduling.md) and the allowance left in its pools.

A request goes to the first provider in that order. When that provider fails
to answer, because no instance could start or the connection to it failed,
and the request has no body, it goes to the next provider. A request with a
body is answered `502`, since the failed attempt consumed it. A provider whose
quota pools have no room is passed over (see [Metering](#metering)).

## Instances on agent pools

An agent pool runs nothing for a service until a request arrives. Then:

1. A request goes to a running instance with fewer than `concurrency`
   requests in flight.
2. With none, and fewer than `max_instances` running, the pool starts one,
   its templates rendered for it first ([Secrets](#secrets)).
   The node is chosen as dispatch chooses one for a task: admission and
   ranking over the pool's nodes, so room, disabled and drained nodes, and
   pack or spread apply. Requests arriving meanwhile wait for the same
   instance.
3. The instance is ready once its `check` path answers with a status below
   400, or its port accepts a connection, asked every 250ms. A start not ready
   within 2 minutes fails, and the request goes to the next provider. A start
   continues when the request that caused it gives up, so the next request
   finds the instance.
4. At `max_instances`, requests beyond every instance's `concurrency` share
   the least busy instance.

The first request pays for the start. To `hello-web` on a `containerd` node,
then again while its instance ran:

```shell
$ curl -s -w '%{http_code} %{time_total}s\n' -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-web.default.svc.example.com/
hello from vagabond
200 2.032053s
$ curl -s -w '%{http_code} %{time_total}s\n' -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-web.default.svc.example.com/
hello from vagabond
200 0.121685s
```

The same service routed to a `firecracker` pool took 7.2 seconds to its first
answer, as the image was unpacked into a snapshot and a microVM booted.

Requests reach an instance through the agent's existing connection to the
server: the server opens a stream on the agent's session, and the agent
connects it to the instance's address and port. The node needs no inbound
port, and the instance is never exposed beyond the node. On `containerd` the
address is the container's own on the node's CNI network, so a node whose
agent runs with `-host-network` hosts no services. On `firecracker` it is the
microVM's address on its own network.

An instance with no open connection that has gone without a request for the
pool's `idle` time (default `5m`, set with `config { idle = "10m" }` on the
provider, see [configuration](configuration.md)) is stopped by its agent. The
server then releases it, and the next request starts a new one.

Instances are not executions: they have no execution record and do not show in
`execution status`. `job status` counts them per deployment. Each holds its
task's `resources` on its node while it runs, so batch work placed on the same
node sees that much less room.

### Secrets

A service's [`vault`](job-specification.md#vault-block),
[`secret`](job-specification.md#secret-block) and
[`template`](job-specification.md#template-block) blocks work as a batch
task's, rendered once per instance instead of once per run:

```hcl
task "web" {
  driver = "container"

  config {
    image = "registry.example.com/thumbnailer:v3"
  }

  vault {}

  template {
    data = <<-EOT
      {{ with secret "secret/data/vagabond-jobs/default/thumbnailer/s3" }}
      S3_KEY={{ .Data.data.key }}
      {{ end }}
    EOT
    env  = true
  }

  service {
    port = 8080
  }
}
```

1. Before an instance starts, the server signs it an identity token whose
   `vagabond_execution` is the instance's ID
   ([Workload identity](architecture.md#workload-identity)), and logs in to
   Vault with it when a `vault` secret or a template needs it.
2. The [secrets](job-specification.md#secret-block) are fetched from Vault
   or the job plugin each names, the templates render, and the Vault token
   is revoked unless a read took out a lease.
3. A token is signed for each [`identity` block](job-specification.md#identity-block)
   handed over, naming the instance too.
4. The instance starts with the rendered variables and files, as a batch
   task's submission does
   ([Dispatch: Secrets and templates](dispatch.md#secrets-and-templates)).

- Each instance renders again, so a secret changed in Vault or behind a job
  plugin reaches the next instance, not the ones running.
- Identity tokens are signed once, at the instance's start, and not renewed:
  an instance running longer than an identity's `ttl` holds an expired token.
- A render that fails fails that start before anything is reserved on a node,
  and the request goes to the next provider. The server logs
  `a provider failed to answer for a service` with the render's error, which
  names the secret or template and Vault's or the plugin's answer and never
  a value.
- A dynamic secret lasts the Vault token's TTL, which an instance that keeps
  serving can outlive; nothing fetches it again until the next instance.
- A node's refusal of an instance is scrubbed of the rendered values before it
  is logged.
- Admission applies as for a batch task: a provider that places no files,
  for a `destination` template or an identity with `file = true`, is
  rejected with `files-unsupported`.

## Metering

A service's requests and instance time are charged to the pools of the
provider that answered, as the provider would bill them:

- Each request counts on the [`requests`](quotas.md) meter.
- Instance time counts on the CPU, memory and duration meters. It is
  estimated from the requests in flight: enough instances for them at the
  service's `concurrency`, kept until the provider's linger has passed after
  the last request, each busy stretch rounded up to the provider's billing
  increment. On an agent pool the linger is the pool's `idle` time.
- A service never counts on the `executions` meter.

The proxy charges in blocks. Before a provider takes requests, the proxy
reserves one minute of every instance up to `max_instances`, and a full load
of requests, in the [ledger](quotas.md). Once 80% of a block is used, or the
block is 5 minutes old, the proxy reserves the next block and settles the old
one with what was used. When a pool refuses a block, the provider is passed
over for 15 seconds. A server that stops without settling leaves one recent
reservation, which the [reservation reaper](background-services.md) drops.
Providers without quota pools reserve nothing.

Admission and ranking charge a service one block, so providers are ranked by
the room their pools have left for one more. A provider whose pools cannot
hold a block is rejected with `quota-exhausted`: the service is still
deployed there, and the proxy leaves the provider out until its pools have
room again.

## Several servers

Every server runs the deploy pass; each step is a store change conditional on
the state the server read, so servers running it at once never duplicate a
deployment. Every server with a `proxy` block answers for every service.

A server reaches only the agents connected to it, so a request at one server
starts instances only on nodes connected to that server, and each server
meters only the requests it took.

## Telemetry

| Metric | Labels | Meaning |
|---|---|---|
| `vagabond_proxy_requests_total` | `namespace`, `service`, `provider`, `code` | Requests answered, by status code |
| `vagabond_proxy_request_seconds` | `namespace`, `service` | How long the proxy took to answer |
| `vagabond_proxy_attempts_total` | `provider`, `outcome` | Attempts on each provider: `answered`, `failed`, `refused` |
| `vagabond_proxy_cold_starts_total` | `provider` | Requests that arrived when the metering estimate had no instance running for the deployment: nothing in flight and its linger passed |

Each request is one span, `proxy <service>.<namespace>`. See
[telemetry](telemetry.md) and [logging](logging.md).

## Failure modes

| Symptom | Cause | What to do |
|---|---|---|
| `404` at the service's generated hostname | No `domain` in the `proxy` block, or the job is stopped | `vagabond job status <name>`; check the `proxy` block |
| `503` right after registering | No deployment is ready yet, or none could be made | `vagabond job status <name>` lists each deployment's state |
| Plan shows `service-unsupported` for every provider | No provider hosts services: only agent pools do today, and a `containerd` node with `-host-network` does not | Add an agent pool, or run its agents without `-host-network` |
| Deployment `failed` | The provider refused the task, or it was not ready within 10 minutes | Read `DETAIL` in `job status`; it is deployed again after 5 minutes |
| `503` on every request | Every provider failed to start an instance, or every provider's pools refused a block | Server log `a provider failed to answer for a service`; `vagabond provider status` for the pools |
| `503` with a `vault` block | Every start failed to render: Vault refused the login or a read | The same log line names the template, the path and Vault's answer; check the Vault role and policy |
| First request slow | No instance was running, and the request waited for one to start and pass its check | Raise the pool's `idle` to keep instances longer |
| `401` with a token | The token is not one the server knows | Use a token from the server's configuration |
| `403` with a token | The token has no read on the service's namespace | Grant read on the namespace, or make the service `public` |
