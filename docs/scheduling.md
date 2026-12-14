---
title: "Scheduling"
seoTitle: "Scheduling: Admission Checks and Ranking"
description: "How admission decides which providers can run a task, how ranking orders them by tier and score, which providers a service is deployed to, and every reason code."
weight: 310
---

Scheduling places one task at a time in two steps. Admission runs 17 checks
against every configured provider and splits them into candidates and
rejections. Ranking scores the candidates, orders them by provider tier and
score, and selects the first. `job plan`,
`POST /v1/jobs/plan` and dispatch all run the same two steps; plan stops before
reserving anything. A service is deployed to every candidate, and to the
providers that may admit it later, rather than to the first alone
([Services](#services)).

## Admission

![Every provider is checked in four tiers: policy, availability, mismatch and capacity. A provider that fails a check is rejected with that check's reason code. The providers that pass every check are the candidates, which ranking scores to select one.](assets/admission.svg)

Interactive version, with notes on each check and scorer:
[Admission and ranking](https://vagabond.munchbox.cc/diagrams/admission/).

**Inputs**, one per configured provider:

| Input | Source |
|---|---|
| Capability snapshot | Last registry refresh (every minute on the server); a [pool](agent.md#pools) is read live on every plan |
| `enabled` | Provider's `enabled` attribute |
| Healthy | Whether the last capability refresh succeeded |
| Meta | Provider's `meta` block, as `provider.meta.*` |
| Tier | Provider's `tier` attribute; ranking reads it, and constraints and affinities see it as `provider.tier` |
| Quota pools and usage | Provider's pools and the namespace's share, with the ledger's last usage snapshot; see [Quotas](quotas.md) |

Admission calls no provider, reads no clock and reserves nothing. It is a pure
function of the task and these values. Dispatch re-reads usage from the store
before admitting; `job plan` uses the snapshot the server refreshes every 15
seconds.

**Task requirements** are read from the job file: `driver`, the `image` in the
driver config, `resources.cpu` (millicores), `resources.memory` (MiB),
`timeout`, `network`, `execution.architecture`, whether the task has a `vault`
block, whether a template writes a file, whether the task is a service, and
the job's `routing` block.

### Checkers

Every checker runs against every provider, in this order.

| # | Checker | Tier | Reason code | Rejects when |
|---|---|---|---|---|
| 1 | allowlist | policy | `not-allowlisted` | `routing.providers` is non-empty and does not name the provider |
| 2 | cost | policy | `cost-policy` | The provider's estimated cost exceeds `max_cost_usd` (default 0) |
| 3 | enabled | availability | `provider-disabled` | `enabled = false`, or an operator ran [`provider disable`](cli.md#provider-disable-and-provider-enable) |
| 4 | node enabled | availability | `node-disabled` | The candidate is a pool node an operator ran [`node disable`](cli.md#node-disable-and-node-enable) or [`node drain`](cli.md#node-drain) on |
| 5 | healthy | availability | `provider-unhealthy` | The last capability refresh failed |
| 6 | driver | mismatch | `driver-unsupported` | The provider does not offer the task's driver |
| 7 | arch | mismatch | `arch-unsupported` | The task sets `architecture` and the provider does not offer it |
| 8 | image | mismatch | `image-unsupported` | The task names an image and the provider cannot run arbitrary images |
| 9 | network | mismatch | `network-unsupported` | `internet = true` without egress, or `private = true` without private networking |
| 10 | vault | mismatch | `vault-unsupported` | The task has a `vault` block and the provider does not set `vault = true` |
| 11 | files | mismatch | `files-unsupported` | A template sets `destination` and the provider places no files |
| 12 | service | mismatch | `service-unsupported` | The task is a service and the provider hosts none |
| 13 | resources | mismatch | `resources-exceeded` | CPU or memory exceeds the provider's maximum |
| 14 | duration | mismatch | `duration-exceeded` | `timeout` exceeds the provider's maximum duration |
| 15 | attribute | mismatch | `attribute-unknown` | A constraint or affinity names an attribute Vagabond does not publish |
| 16 | constraint | mismatch | `constraint-unmet` | A constraint evaluates false |
| 17 | quota | capacity | `quota-exhausted` | The task does not fit a quota pool and the job will not pay |

The first failing check sets the rejection's reason and detail. Later failures
are recorded as codes only (`Also` in the API) and printed by
`job plan -verbose`.

Per-check behavior:

- **allowlist**: an absent or empty `providers` list admits every provider.
- **cost**: compares the provider's `estimated_cost` against `max_cost_usd`.
  Every provider publishes an estimated cost of 0, so this check passes for
  every job.
- **node enabled**: passes for every provider that is not made of nodes. A
  node stays disabled across its agent's reconnects until `node enable`.
- **healthy**: a provider starts healthy and becomes unhealthy when a refresh
  fails; it keeps its last snapshot. A disabled provider is never refreshed, so
  its snapshot is empty. A `containerd` or `firecracker` provider with no
  connected nodes running its executor is unhealthy.
- **arch**: a task with no `architecture` passes everywhere.
- **image**, **network**, **vault**, **files** and **service** are one check
  over different features. Each compares what the task needs with what the
  provider offers: `provider.arbitrary_images`; `provider.internet` and
  `provider.private_network`; `provider.vault`; `provider.files`;
  `provider.services`. The detail names the first feature missing, internet
  before private networking.
- **image**: a task with no image passes everywhere.
- **network**: only an explicit `true` is a requirement. An absent value or
  `false` passes everywhere.
- **vault**: a task with no `vault` block passes everywhere, templates or not.
  A provider takes one only when its block sets
  [`vault = true`](configuration.md#vault-secrets); no provider type sets it
  itself.
- **files**: a task whose templates set no `destination` passes everywhere.
  Only the `containerd` and `firecracker` pools place
  [files](job-specification.md#template-block).
- **service**: a batch task passes everywhere. Only `containerd` and
  `firecracker` nodes host a [service](job-specification.md#service-block):
  every `firecracker` node, and a `containerd` node whose agent runs without
  `-host-network`.
- **resources**: a provider with no advertised maximum admits any size; a
  maximum of 0 admits nothing. A task that declares no CPU or memory is checked
  at the provider's default size where it publishes one (pools do), otherwise
  at 0. CPU is checked before memory; the detail names the first that fails.
- **duration**: skipped when the provider publishes no maximum, the task sets no
  `timeout`, or the timeout does not parse (job validation reports that).
- **constraint**: evaluates constraints in declaration order and reports the
  first that fails. Operators and their handling of absent attributes are in
  [job specification](job-specification.md).
- **quota**: see [Quota and willingness to pay](#quota-and-willingness-to-pay).

### Detail strings

The detail is the human-readable half of a rejection. Formats, with `%s`
placeholders filled from the task and the provider:

| Reason | Detail |
|---|---|
| `not-allowlisted` | `The job routes only to <providers, comma-separated>.` |
| `cost-policy` | `This provider charges <cost> per execution and the job allows <max_cost_usd>.` |
| `provider-disabled` | `An operator disabled this provider in configuration.` for `enabled = false`; `<name> disabled this provider at <RFC 3339 time>.` for `provider disable`, with `An operator` in place of the name when the request presented neither a token nor a client certificate |
| `node-disabled` | `<name> disabled this node at <RFC 3339 time>.`, with `An operator` in place of the name as for `provider-disabled`. The time is the first disable's; a drain does not change it |
| `provider-unhealthy` | `This provider did not answer its last capability refresh.` |
| `driver-unsupported` | `The task uses the <driver> driver and this provider offers <drivers or none>.` |
| `arch-unsupported` | `The task requires <arch> and this provider offers <architectures or none>.` |
| `image-unsupported` | `The task runs <image> and this provider runs only its own images.` |
| `network-unsupported` | `The task requires internet egress and this provider offers none.` or `The task requires private networking and this provider offers none.` |
| `vault-unsupported` | `The task reads secrets from Vault, and this provider is not set to take them.` |
| `files-unsupported` | `The task's templates write files, and this provider places none.` |
| `service-unsupported` | `The task is a service, and this provider hosts none.` |
| `resources-exceeded` | `The task asks for <n> millicores and this provider allows <max>.` or `The task asks for <n> MiB and this provider allows <max>.` A size taken from the provider's default reads `The task declares none and is sized at <n> ...` |
| `duration-exceeded` | `The task's <timeout> timeout exceeds the <max> this provider allows.` |
| `attribute-unknown` | `Nothing publishes "<attribute>". Provider attributes are <every published attribute>, and an operator's own meta lives under provider.meta.` |
| `constraint-unmet` | `The job requires <attribute> <operator> "<value>" and this provider publishes "<value>".` (or `publishes nothing for it.` when the attribute is absent) |
| `quota-exhausted` | `The pool "<pool>" has <left> of <limit> <unit> left and this task needs <charge>, and the job will not pay for capacity beyond it.` For a namespace share the detail begins `The pool "<pool>" of namespace "<ns>"`. |

Durations print in Go form (`15m0s`). Quota amounts print in the pool's unit,
written out in full (`1000000`, `0.5`).

### Check order

The plan table prints one line per provider, so the first failing check is the
reason a reader sees.

- **Policy first.** A provider the job excluded is reported as excluded, not as
  unsuitable for a job that was never routed there.
- **Availability second.** A disabled provider has an empty snapshot and an
  unhealthy one has a stale one. Checked later, a disabled provider would be
  reported as `driver-unsupported` because its empty snapshot offers no drivers.
- **Mismatch third**, cheapest first: set membership, feature bits, integer
  comparisons, then constraint evaluation, which builds the attribute map. A
  mismatch is permanent for the pairing and is fixed only by changing the job.
- **Capacity last.** A provider that cannot run the task at all reports why,
  not its remaining allowance.

`attribute` runs before `constraint`, so a constraint naming an attribute
Vagabond does not publish is rejected as `attribute-unknown`, not
`constraint-unmet`.

### Transient reasons

`quota-exhausted`, `provider-disabled`, `node-disabled` and `provider-unhealthy` are transient:
the same job may be admitted later without changing. Every other reason requires
a change to the job or the configuration.

When no provider admits a task and at least one provider was rejected only for
transient reasons, its first reason and every one in `Also`, the plan is marked
retryable (`Retryable` in the API) and `job plan` prints
`At least one provider was rejected only for reasons that may clear, so this may be admitted later.`
A provider that is disabled and also fails a constraint is not counted: enabling
it would not admit the job.

### Pools

A [`containerd` or `firecracker`](agent.md#pools) provider is judged node by node. Each
connected node in its pool runs all 17 checks as if it were the whole
provider, with its own capability snapshot, `node.label.*` attributes and
operator state, and the provider's allowlist, `enabled`, health, meta and
quota.

- Every node that passes is a candidate of its own, ranked with its own
  labels, in the provider's `placement` order (`spread`: most free memory
  first). A plan lists each as `<provider>/<node>`.
- No node passes: the provider is rejected with the rejection of the closest
  node, the one with the fewest failed checks (the first such node on a tie).
  The detail is prefixed `closest node <name>: `.

A node's resource maximums are its free capacity, not its size, so a busy node
is rejected with `resources-exceeded` for a task that would fit it idle.

Judging the nodes as a whole would combine properties no single node has: an
arm64 node and a 16 GiB node would admit a task that needs both.

### Unknown attributes

A constraint or affinity naming an attribute Vagabond does not publish is
rejected as `attribute-unknown` on every provider. This covers any name outside
the published `provider.*` set, `provider.meta.*` and `node.label.*`, with or
without the `provider.` prefix. The detail lists the published attributes. Job
validation refuses the same names first (`Unknown constraint attribute`,
`Unknown affinity attribute`), so a job file reaching `job plan` or dispatch
never fails this check; it is a backstop.

Exempt, and never checked:

- `provider.meta.*`: the provider's `meta` block.
- `node.label.*`: a node's labels, from the agent's `-label` flags. Present
  only while a node is judged and ranked; on any other provider the attribute
  is absent.

Without this check a misspelled attribute would match no provider and read as a
capacity problem.

### Quota and willingness to pay

The quota check asks whether this task's charge fits every pool it touches, in
the provider's pools and then in the namespace's share. It does not ask whether
the provider is generally spent: a pool with room for a small task and not a
large one admits one and rejects the other. See [Quotas](quotas.md) for how a
charge is computed.

The check applies only to jobs that will not pay, meaning `max_cost_usd` is
unset or 0.

- `max_cost_usd > 0`: the quota check passes regardless of usage, and the
  dispatch reservation charges the job past the limit rather than refusing
  it. Its usage still counts. See [Quotas](quotas.md).
- A provider with no pools, or a task that charges none of its pools, always
  passes.
- A service's task is charged one [block](quotas.md#blocks): a minute of
  instance time for each of its `max_instances`, and
  `concurrency * max_instances` requests. A provider without room for one is
  rejected `quota-exhausted`, and the service is still deployed there
  ([Services](#services)).

### Output ordering

Candidates and rejections are sorted by provider name before ranking, a
provider's nodes kept in its placement order, so a plan of the same inputs is
byte-identical apart from observation times and can be diffed in CI.

## Ranking

Ranking scores every candidate, a provider or one node of a `containerd` or
`firecracker` provider, and orders them best first. The full ordering is kept: dispatch
tries candidates in ranked order, moving to the next when a quota or node
reservation is refused, or when a provider fails with `infrastructure` and the
task's retry budget allows rerouting (see [Dispatch](dispatch.md)). A node's
candidate scores with its own `node.label.*` attributes; the rest of its
scores are its provider's.

### Scorers

Each scorer returns a value in `[0, 1]`. A candidate's score is the arithmetic
mean of the scorers that apply.

| Scorer | Applies | Formula |
|---|---|---|
| `headroom` | Always | `clamp(free_quota_percent / 100)` |
| `affinity` | Job declares at least one `affinity` | `matched weight / total weight` |
| `tier` | Tier mode is `weighted` | `(highest tier - tier) / (highest tier - lowest tier)`, over the candidates |

```
score = mean(headroom, affinity, tier)   # affinity only when declared, tier only when weighted
```

**`headroom`** uses `provider.free_quota_percent` for this task: the lowest
remaining percentage among the pools the task charges, across the provider's
pools and the namespace's share, floored to an integer. A provider with no
pools, or none the task charges, scores 1.00. The value is clamped to `[0, 1]`.
It prefers the provider with the most allowance left. See
[Quotas](quotas.md#headroom).

**`affinity`** divides the summed weight of satisfied affinities by the summed
weight of all affinities. `weight` defaults to 50 and must be positive. An
unsatisfied affinity adds nothing and never rejects. A job with two affinities
weighted 75 and 25, where only the first matches, scores 0.75.

A job with no affinities has no `affinity` scorer at all, rather than a zero
averaged in. The mean, not the sum, keeps scores on one scale regardless of how
many scorers apply.

### Strategies

`routing.strategy` selects the base scorer. Affinities apply on top of it.

| Strategy | Base scorer |
|---|---|
| `free-first` (default) | `headroom` |

### Tiers

![Five providers in tiers 0 to 2 go through admission. aws-lambda is rejected because the task does not fit its remaining quota, and cloudflare because it does not offer the task's driver. homelab, gcp-cloud-run and ibm-code-engine are admitted. Under strict tiers they rank by tier, so homelab in tier 0 is selected with gcp-cloud-run and ibm-code-engine as fallbacks. Under weighted tiers the tier is averaged with headroom, so gcp-cloud-run scores 65 and is selected ahead of homelab at 58 and ibm-code-engine at 45.](assets/tiers.svg)

A provider's [`tier`](configuration.md#tiers) is the operator's preference
for it, lower first, default 0. The tier mode decides how much that preference
counts. These provider tiers are unrelated to the check tiers in
[Reason codes](#reason-codes).

| Mode | Order | `tier` scorer |
|---|---|---|
| `strict` (default) | Tier ascending, then score descending | Not applied |
| `weighted` | Score descending | Applied |

The mode is the first of these that is set:

1. The job's `routing { tiers = ... }`.
2. The server's `scheduling { tiers = ... }`.
3. `strict`.

**`strict`:** every admitted provider in tier 0 ranks ahead of every one in
tier 1, whatever their scores. Scores order providers within a tier. A higher
tier is reached only when every lower-tier provider was rejected, or, at
dispatch, refused a reservation or failed with `infrastructure` under
`reroute = true`.

**`weighted`:** the `tier` scorer places each candidate between the lowest and
highest tier among this task's candidates. The lowest scores 1.00 and the
highest 0.00, with tiers in between spaced by their numbers. It is measured
over candidates only, so a rejected provider's tier does not change anyone's
score. When every candidate is in one tier, each scores 1.00.

| Candidates' tiers | `tier` scores |
|---|---|
| 0, 1, 2 | 1.00, 0.50, 0.00 |
| 0, 4 | 1.00, 0.00 |
| 1, 3, 3 | 1.00, 0.00, 0.00 |
| 2, 2 | 1.00, 1.00 |

In the diagram, admission has already removed `aws-lambda` (the task does not
fit its remaining quota) and `cloudflare` (wrong driver), so neither is ranked
in either mode. Of the three candidates, with no affinities:

| Candidate | Tier | Headroom | `tier` score | Weighted score | Strict rank | Weighted rank |
|---|---|---|---|---|---|---|
| `homelab` | 0 | 16% | 1.00 | `mean(0.16, 1.00)` = 58 | 1, selected | 2 |
| `gcp-cloud-run` | 1 | 80% | 0.50 | `mean(0.80, 0.50)` = 65 | 2 | 1, selected |
| `ibm-code-engine` | 2 | 90% | 0.00 | `mean(0.90, 0.00)` = 45 | 3 | 3 |

Strict keeps the task on tier 0 while tier 0 has a provider that can take it.
Weighted trades the tier against remaining quota, so a higher tier with more
headroom can win. With only two tiers present, headroom alone can tie the gap
between them but not overturn it; an affinity can.

A deployment that sets no `tier` has every provider in tier 0, and both modes
rank the same.

### Selection

- Under `strict` tiers candidates are sorted by tier, ascending, then by score,
  descending; under `weighted`, by score alone. The sort is stable and
  admission already ordered candidates by provider name, and a provider's
  nodes by its `placement`, so ties rank in that order.
- The selected provider is the first in the ranking. With no candidates,
  nothing is selected.
- The printed score is `round(score * 100)`.
- The estimated cost is the selected provider's `estimated_cost`, which is 0
  for every provider and prints as `free`.

### Services

A [service](job-specification.md#service-block) job's task is admitted and
ranked like any other, but no one provider is selected to run it. It is
deployed to each of these providers once, in this order:

1. Every candidate, in ranked order. A pool whose nodes rank one by one is
   listed once, at its best node.
2. Every provider rejected only for [transient reasons](#transient-reasons),
   its first reason and every one in `Also`, in provider name order. These
   take requests once their reasons clear.

A provider in neither group has its deployment removed. Every server works
this out every 5 seconds, and at once after a register or stop on that
server.

The proxy ranks the providers holding a ready deployment the same way, every
2 seconds, and tries them in that order for each request. A provider rejected
at that moment takes no requests: a disabled one, for example, or one whose
pools have no room for a block until the usage snapshot shows room again.
`headroom` is read for one block, so the provider with the most allowance
left is tried first. A provider whose block the ledger refuses at the moment
of a request is skipped for 15 seconds
([Quotas: Services](quotas.md#services)).

## `job plan` output

```shell
$ vagabond job plan [-verbose] [-meta key=value] <path or name>
```

For each task, `job plan` prints a header `<job>.<task> (<driver>)`, then a
table: candidates in ranked order, then rejections in provider name order.

| Row | Columns |
|---|---|
| Candidate | provider, or `<provider>/<node>` for a node, `admitted`, `tier <n>`, `score <n>`, `observed <UTC time>` (or `never observed`) |
| Rejection | provider, `rejected`, reason code, detail |

`-verbose` adds, under each candidate, one line per scorer (`<name> <value>`
to two decimals), and under each rejection, the other reason codes it also
failed.

After the table:

- A selection: `Tiers: <mode>`, the tier mode the candidates were ordered
  under, then `Selected: <provider>` and `Estimated cost: free` (or the cost as
  a bare integer).
- A service with a candidate: `Tiers: <mode>`, then `Deploys to: <providers,
  comma-separated>` and `Requests go first to: <provider>`, in place of
  `Selected` and `Estimated cost` ([Services](#services)).
- No candidates: `No provider can run this task.`, plus the retryable line when
  a rejection is transient. A service is still deployed to the providers
  rejected only for transient reasons.

Exit status is 0 when every task has a selection and 1 otherwise. Full flag
reference: [CLI](cli.md).

## Worked example

`examples/config.hcl` declares four fake providers. The example job
`examples/go-test.vagabond.hcl` routes to `ibm-code-engine` and `gcp-cloud-run`,
and its task asks for:

```hcl
routing {
  providers = ["ibm-code-engine", "gcp-cloud-run"]

  constraint {
    attribute = "provider.architecture"
    operator  = "set_contains"
    value     = "amd64"
  }

  affinity {
    attribute = "provider.free_quota_percent"
    operator  = ">"
    value     = "50"
    weight    = 75
  }
}

task "test" {
  driver  = "container"
  timeout = "15m"
  config { image = "golang:1.27" }
  resources {
    cpu    = 1000   # 1 vCPU
    memory = 2048   # 2 GiB
  }
  network { internet = true }
  execution { architecture = "amd64" }
}
```

Assume this month's usage in the ledger is:

| Provider | Pool | Limit | Used | Free |
|---|---|---|---|---|
| `ibm-code-engine` | `invocations` | 100000 executions | 12000 | 88% |
| `ibm-code-engine` | `cpu` | 100000 vCPU-seconds | 30000 | 70% |
| `ibm-code-engine` | `compute` | 200000 GB-seconds | 140000 | 30% |
| `gcp-cloud-run` | `cpu` | 180000 vCPU-seconds | 36000 | 80% |
| `gcp-cloud-run` | `compute` | 360000 GB-seconds | 72000 | 80% |

The task charges 1 execution, 900 vCPU-seconds and 1800 GB-seconds, which fits
every pool, so both container providers are admitted.

**Admission:**

- `aws-lambda` fails `allowlist`, then `driver` (it offers `function`) and
  `image` (it runs only its own images).
- `cloudflare-workers` fails `allowlist`, then `enabled`. It was never
  refreshed, so its empty snapshot also fails `driver`, `arch`, `image`,
  `network` and `constraint`. The allowlist rejection is the one printed.

**Ranking:**

| Provider | `free_quota_percent` | headroom | affinity (`> 50`) | mean | score |
|---|---|---|---|---|---|
| `gcp-cloud-run` | min(80, 80) = 80 | 0.80 | 1.00 | 0.90 | 90 |
| `ibm-code-engine` | min(88, 70, 30) = 30 | 0.30 | 0.00 | 0.15 | 15 |

```shell
$ vagabond job plan -verbose -meta version=1.2.3 examples/go-test.vagabond.hcl
go-test.test (container)
gcp-cloud-run       admitted  tier 0  score 90  observed 2026-09-28 07:31:21Z
                                headroom 0.80
                                affinity 1.00
ibm-code-engine     admitted  tier 0  score 15  observed 2026-09-28 07:31:21Z
                                headroom 0.30
                                affinity 0.00
aws-lambda          rejected  not-allowlisted  The job routes only to ibm-code-engine, gcp-cloud-run.
                                driver-unsupported
                                image-unsupported
cloudflare-workers  rejected  not-allowlisted  The job routes only to ibm-code-engine, gcp-cloud-run.
                                provider-disabled
                                driver-unsupported
                                arch-unsupported
                                image-unsupported
                                network-unsupported
                                constraint-unmet
Tiers: strict
Selected: gcp-cloud-run
Estimated cost: free
```

With an empty ledger both container providers are at 100%, both score 100, and
`gcp-cloud-run` is selected on name order.

With `tier = 1` on `gcp-cloud-run`, strict tiers select `ibm-code-engine`
despite its score of 15. Under `weighted` tiers `gcp-cloud-run` scores
`mean(0.80, 1.00, 0.00) = 0.60` and `ibm-code-engine` scores
`mean(0.30, 0.00, 1.00) = 0.43`, so `gcp-cloud-run` is still selected.

## Reason codes

| Code | Tier | Transient | Meaning |
|---|---|---|---|
| `not-allowlisted` | policy | no | The job's `providers` list excludes this provider |
| `cost-policy` | policy | no | The provider's estimated cost exceeds `max_cost_usd` |
| `provider-disabled` | availability | yes | `enabled = false` in configuration, or disabled through the API |
| `node-disabled` | availability | yes | A pool node disabled or drained through the API |
| `provider-unhealthy` | availability | yes | The provider did not answer its last capability refresh |
| `driver-unsupported` | mismatch | no | The provider does not offer the task's driver |
| `arch-unsupported` | mismatch | no | The provider does not offer the required architecture |
| `image-unsupported` | mismatch | no | The task names an image; the provider cannot run arbitrary images |
| `network-unsupported` | mismatch | no | The provider cannot satisfy the `network` block |
| `vault-unsupported` | mismatch | no | The task has a `vault` block; the provider does not set `vault = true` |
| `files-unsupported` | mismatch | no | A template writes a file; the provider places none |
| `service-unsupported` | mismatch | no | The task is a service; the provider hosts none |
| `resources-exceeded` | mismatch | no | The task asks for more CPU or memory than the provider offers |
| `duration-exceeded` | mismatch | no | The task's `timeout` exceeds the provider's maximum |
| `attribute-unknown` | mismatch | no | A constraint or affinity names an attribute Vagabond does not publish |
| `constraint-unmet` | mismatch | no | A constraint evaluated false |
| `quota-exhausted` | capacity | yes | A pool has no room for this task and the job will not pay |

The codes are stable: they appear in `job plan` output and in the `Reason` and
`Also` fields of [plan responses](api.md).
