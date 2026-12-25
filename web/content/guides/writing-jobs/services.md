---
title: "Writing a Service"
description: "Write a service job that answers HTTP, check it with job validate, deploy it with job register, send it requests through the server's proxy, and stop it."
weight: 60
---

Every job on the earlier pages runs to completion. A service runs until it is
stopped, and answers HTTP requests instead. Vagabond deploys it to every
provider that can host it, and the proxy in `vagabond server` sends each
request to one of them. Nothing runs while no requests arrive: an instance
starts on the first request and stops once it has gone idle.

Agent pools, the `containerd` and `firecracker` providers, host services
today. Requests reach a service only through a server with a
[`proxy` block](../../docs/services.md#the-proxy) in its configuration.

## Step 1: Write the Service

`hello-web.vagabond.hcl` serves one page with busybox's web server:

```hcl
job "hello-web" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image   = "busybox:1.36"
      command = "sh"
      args    = ["-c", "mkdir -p /www && echo 'hello from vagabond' > /www/index.html && exec httpd -f -p 8080 -h /www"]
    }

    resources {
      cpu    = 100
      memory = 64
    }

    service {
      port = 8080
    }
  }
}
```

| Line | Effect |
|---|---|
| `type = "service"` | The job is a service. A service job has exactly one task, with the `container` driver |
| `config` | The image and command, as for a batch task. The command writes the page, then runs `httpd` in the foreground so the instance lasts as long as it does |
| `resources` | What each instance holds on its node while it runs, and what its running time is charged at |
| `service { port = 8080 }` | The port the image listens on. An instance takes requests once the port accepts a connection |

The rest of the `service` block is left at its defaults: one instance on each
provider at most, taking 80 requests at once, and only callers with a
Vagabond token. The
[`service` block](../../docs/job-specification.md#service-block) reference
covers `concurrency`, `max_instances`, `access`, `hostnames` and `check`.

## Step 2: Validate It

```shell
$ vagabond job validate hello-web.vagabond.hcl
Job specification hello-web.vagabond.hcl is valid.
```

Since a service runs until it is stopped, settings that bound or repeat a run
are refused. This copy, `timed.vagabond.hcl`, has a `timeout` and no
`service` block:

```hcl
job "hello-web" {
  type = "service"

  task "web" {
    driver  = "container"
    timeout = "5m"

    config {
      image   = "busybox:1.36"
      command = "sh"
      args    = ["-c", "mkdir -p /www && echo 'hello from vagabond' > /www/index.html && exec httpd -f -p 8080 -h /www"]
    }

    resources {
      cpu    = 100
      memory = 64
    }
  }
}
```

Both problems are reported at once:

```shell
$ vagabond job validate timed.vagabond.hcl
Error: Timeout on a service in "hello-web" task "web"

A service runs until it is stopped, so a timeout bounds nothing. Remove it.
Error: Missing service block in "hello-web" task "web"

A service job's task says how it answers requests: at least the port its image
listens on.
```

`retry`, `periodic` and `parameterized` are refused the same way. `vault`,
`secret` and `template` blocks are allowed, and render for each instance
([Services: Secrets](../../docs/services.md#secrets)).

## Step 3: Plan and Register It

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
```

A service's plan has no `Selected` line. It lists the providers the service
is deployed to under `Deploys to`, and the one each request tries first under
`Requests go first to`. Agent pools are listed once per node, as for a batch
task. Container providers that host no services are rejected with
`service-unsupported`; a function provider is rejected for the driver first.

```shell
$ vagabond job register hello-web.vagabond.hcl
Job "hello-web" registered as version 1 in namespace "default".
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
homelab     1        ready  0          2026-12-14 18:02:47Z
homelab-vm  1        ready  0          2026-12-14 18:02:47Z
```

Registering stores the service and deploys it. There is no run to start or
wait for, so `job run` and `job dispatch` refuse a service. On an agent pool a
deployment is `ready` at once, with no instances, since instances start only
when requests arrive.

## Step 4: Send It a Request

With the proxy's `domain` set to `svc.example.com`, the service answers at
`hello-web.default.svc.example.com`: the job's name, its namespace, then the
domain. The default `token` access needs a server API token with read on the
namespace, in the `X-Vagabond-Token` header:

```shell
$ curl -s -w '%{http_code} %{time_total}s\n' -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-web.default.svc.example.com/
hello from vagabond
200 2.032053s
$ curl -s -w '%{http_code} %{time_total}s\n' -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://hello-web.default.svc.example.com/
hello from vagabond
200 0.121685s
```

The first request waits while an agent node starts an instance and its port
starts accepting connections: 2 seconds here. Later requests go to the
running instance. The proxy removes the token header before the request
reaches the instance. Without a token the proxy answers 401:

```shell
$ curl -s -o /dev/null -w '%{http_code}\n' https://hello-web.default.svc.example.com/
401
```

## Step 5: Read Its Status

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

A service's status shows its deployments in place of dispatches: each
provider's version, its state, and the instances running for it. The requests
went to `homelab`, the first provider in the plan, which started one instance.
An instance that has had no request for the pool's `idle` time, 5 minutes by
default, is stopped, and the count drops to 0 until the next request. Six
minutes later the same command shows:

```text
Deployments
PROVIDER    VERSION  STATE  INSTANCES  UPDATED               DETAIL
homelab     1        ready  0          2026-12-14 18:02:47Z
homelab-vm  1        ready  0          2026-12-14 18:02:47Z
```

## Step 6: Change and Stop It

Registering a changed file makes a new version. On each provider the old
version keeps answering until the new one is ready there, then it is removed.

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

Stopping deregisters the service: its hostname stops answering within 2
seconds, its running instances are cancelled, and its deployments are
removed.

[Services](../../docs/services.md) covers hostnames of a service's own, public
access, the proxy's responses, how each request is charged to quota, and
failure modes.
