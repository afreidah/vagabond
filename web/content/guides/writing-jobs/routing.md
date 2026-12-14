---
title: "Routing"
description: "Choose which providers a job may use with its providers list, see how tiers order them, and keep a job within free quota with max_cost_usd."
weight: 40
---

Without a `routing` block every provider is a candidate, as in `hello`'s plan.
The block limits a job to some providers and says whether it may cost money.
This page adds `static-analysis`'s:

```hcl
routing {
  providers    = ["gcp-cloud-run", "ibm-code-engine", "homelab"]
  max_cost_usd = 0
}
```

It goes in the job, beside the `parameterized` block and the task. Each step
below reads the same plan:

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

## Step 1: Name the Providers

`providers` is an allowlist. Every provider left out is rejected with
`not-allowlisted`, as `homelab-vm` is here. It runs tasks in Firecracker
microVMs on the same nodes as `homelab`, and leaving it out keeps the job in
containers.

The order of the list carries no meaning: the providers in it are ranked as
they would be without it.

## Step 2: Read the Tiers

The server's configuration gives each provider a tier. `Tiers: strict` ranks
every tier 0 provider ahead of every tier 1 one, whatever their scores, so the
clouds are tried first and the homelab only after both. Within a tier, the
higher score ranks first. A job can set `tiers = "weighted"` in its `routing`
block to average the tier into the score instead.

## Step 3: Stay Within Free Quota

`max_cost_usd = 0`, which is also the default, means the job does not pay. A
provider is admitted only while its quota pools have room for the run, and
`Estimated cost: free` says the selected one does. Once a cloud's pools are
spent, it is rejected with `quota-exhausted` until they reset, and the job
runs on the next provider in the ranking.

Every routing setting is in the
[`routing` block](../../docs/job-specification.md#routing-block) reference.
[Constraints and Affinities](constraints-and-affinities.md) chooses providers
by what they publish about themselves instead of by name.
