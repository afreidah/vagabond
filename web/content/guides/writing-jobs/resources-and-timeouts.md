---
title: "Resources and Timeouts"
description: "Declare a task's CPU, memory and timeout, see a plan reject providers that cannot hold them, and see what they charge against quota pools."
weight: 30
---

Without `resources` and `timeout`, each provider runs a task at its own
default size and time limit. Declaring them does three things:

- Admission rejects a provider that cannot hold the task.
- The provider's quota pools are charged by them, which sets its score.
- The task is stopped once it has run for `timeout`.

This page sizes the `make` task of `static-analysis`.

## Step 1: Declare Them

`resources` and `timeout` go in the task, beside `config`:

```hcl
task "make" {
  driver = "container"

  config {
    image   = "golang:1.27"
    command = "sh"
    args = [
      "-ec",
      "git init -q /src; cd /src; git remote add origin \"https://github.com/$VAGABOND_META_REPO.git\"; git fetch -q --depth 1 origin \"$VAGABOND_META_COMMIT\"; git checkout -q FETCH_HEAD; make $VAGABOND_META_TARGETS",
    ]
  }

  resources {
    cpu    = 2000
    memory = 3814
  }

  timeout = "20m"
}
```

| Setting | Unit | Here |
|---|---|---|
| `cpu` | Millicores; 1000 is one vCPU | Two vCPUs |
| `memory` | MiB | 3814 MiB, Code Engine's 4G memory at 2 vCPUs |
| `timeout` | A duration: `90s`, `20m`, `1h30m` | Twenty minutes at most |

## Step 2: See What a Plan Checks

A task larger than every provider allows is rejected everywhere. This one
asks for 16 vCPUs, 64 GiB and two days:

```hcl
job "big" {
  task "build" {
    driver  = "container"
    timeout = "48h"

    config {
      image   = "golang:1.27"
      command = "go"
      args    = ["build", "./..."]
    }

    resources {
      cpu    = 16000
      memory = 65536
    }
  }
}
```

```shell
$ vagabond job plan big.vagabond.hcl
big.build (container)
gcp-cloud-run    rejected  resources-exceeded  The task asks for 16000 millicores and this provider allows 8000.
homelab          rejected  resources-exceeded  closest node nomad-client-04: The task asks for 16000 millicores and this provider allows 2010.
homelab-vm       rejected  resources-exceeded  closest node nomad-client-04: The task asks for 16000 millicores and this provider allows 2010.
ibm-code-engine  rejected  resources-exceeded  The task asks for 16000 millicores and this provider allows 12000.
No provider can run this task.
```

| Provider | CPU it allows |
|---|---|
| `gcp-cloud-run` | 8000 millicores, Cloud Run's largest task |
| `ibm-code-engine` | 12000 millicores, Code Engine's largest |
| `homelab`, `homelab-vm` | 2010 millicores, the room nomad-client-04 has left |

Each line names the first check the provider failed, so the memory and the
timeout are not mentioned once the CPU is too large. A plan that admits
nothing exits 1.

## Step 3: See What It Charges

A provider's score is the share of its quota left once this task is charged:
the tightest of the pools the task would charge. `hello` declared nothing and
charged nothing, so every provider scored 100 in its plan.

`static-analysis`, at 2 vCPUs and 3814 MiB for up to 20 minutes, charges the
clouds' CPU and memory pools:

```shell
$ vagabond job plan -meta repo=afreidah/vagabond -meta commit=5fbb16230b8b \
    -meta targets="vet lint fmt-check govulncheck" static-analysis
static-analysis.make (container)
gcp-cloud-run            admitted  tier 0           score 91   observed 2026-11-20 00:53:19Z
ibm-code-engine          admitted  tier 0           score 91   observed 2026-11-20 00:53:19Z
homelab/nomad-client-04  admitted  tier 1           score 100  observed 2026-11-20 00:53:20Z
homelab-vm               rejected  not-allowlisted  closest node nomad-client-04: The job routes only to gcp-cloud-run, ibm-code-engine, homelab.
Tiers: strict
Selected: gcp-cloud-run
Estimated cost: free
```

Both clouds have 91% of their pools left for this run. The homelab declares
no quota pools, so it scores 100 whatever the task asks. `homelab-vm` is
rejected by the job's `routing` block, the subject of the next page.

Each run reserves its CPU and memory for its whole `timeout` when it starts,
and is charged for its real run time when it ends
([Quotas](../../docs/quotas.md)).

[Routing](routing.md) chooses which providers the job may use.
