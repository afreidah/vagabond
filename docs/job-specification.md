---
title: "Job Specification"
linkTitle: "Job specification"
seoTitle: "Job Specification: Job File Reference"
description: "Every block and attribute a job file accepts: job types, routing, constraints, tasks, drivers, environment, secrets from Vault or job plugins, templates, workload identities, caches, resources, retry, services, parameters and schedules, with defaults and validation."
weight: 210
---

A job file is HCL and declares exactly one `job`. The conventional name is
`<name>.vagabond.hcl`. The job states what to run and what it needs; the
server decides where it runs (see [scheduling](scheduling.md)).

Check a file locally with [`vagabond job validate`](cli.md#job-validate). The
same parse and validation runs again on the server for `job plan`, `job run`,
`job register` and `job dispatch`.

## Structure

```hcl
job "<name>" {
  namespace = "<namespace>"
  type      = "batch"     # or "service"

  meta { ... }            # job metadata, strings
  parameterized { ... }   # metadata and payload a dispatch must or may supply
  periodic { ... }        # launches on a schedule once registered

  routing {
    strategy     = "free-first"
    tiers        = "strict"
    providers    = [...]
    max_cost_usd = 0

    constraint { ... }    # repeatable, hard requirement
    affinity { ... }      # repeatable, preference
  }

  task "<name>" {         # one or more, run in declaration order; a service has one
    driver            = "container"
    working_directory = "/workspace"
    timeout           = "15m"

    config { ... }        # driver-specific
    env { ... }
    vault { ... }         # log in to Vault at submit
    secret "db" { ... }   # repeatable, fetched from Vault or a job plugin at submit
    template { ... }      # repeatable, rendered into the environment
    source { ... }
    cache { ... }         # directories kept from one successful run to the next
    resources { ... }
    network { ... }
    execution { ... }

    retry {
      backoff { ... }
    }

    service {             # a service job's task only
      check { ... }
    }
  }
}
```

Every block except `task` is optional, and at most one of each non-repeatable
block is accepted. An attribute or block not listed on this page is a decode
error:

```text
Error: Unsupported argument

  on build.vagabond.hcl line 14, in job "build":
  14:     colour = "blue"

An argument named "colour" is not expected here.
```

## `job` block

```hcl
job "go-test" {
  # Optional. Omit to take -namespace / $VAGABOND_NAMESPACE, then "default".
  namespace = "ci"

  # Optional. "batch" or "service".
  type = "batch"

  task "test" { ... }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | - | Job name. Identifies the job in the registry, plans and execution records |
| `namespace` | string | no | see below | Namespace the job runs and registers in |
| `type` | string | no | `batch` | Scheduling model, `batch` or `service`. See below |

**Job types:**

| Type | Started by | Runs |
|---|---|---|
| `batch` | `job run`, `job dispatch`, or a [`periodic`](#periodic-block) launch of a registered job | Each task once, in declaration order, to completion |
| `service` | `job register`; `job stop` removes it | Its one task, deployed to every provider that can host it, answering HTTP requests through the server's [proxy](configuration.md#proxy-block) until the job is stopped. See [`service` block](#service-block) and [Services](services.md) |

`job run` refuses a service file with `job "<job>" is a service; deploy it
with vagabond job register`, and `job dispatch` refuses a registered service
with `job "<job>" is a service, deployed while it is registered; it has no
runs to dispatch`.

**Namespace resolution:** the server takes the job's `namespace`, else the
CLI's `-namespace` (or `$VAGABOND_NAMESPACE`), else `default`. The `default`
namespace always exists; any other must be declared in the server
[configuration](configuration.md).

| Situation | Result |
|---|---|
| Job names `ci`, no flag | Runs in `ci` |
| Job names `ci`, `-namespace ci` | Runs in `ci` |
| Job names `ci`, `-namespace dev` | `Error: job "go-test" names namespace "ci", but "dev" was requested; remove one` |
| Namespace not declared on the server | `Error: namespace "ci" is not declared in the configuration` |
| `namespace = ""` | Validation error `Empty namespace in "go-test"` |

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Empty specification` | The file declares no `job` |
| `Too many jobs` | More than one `job` block. Detail lists the names |
| `Missing job name` | Empty label |
| `Unknown job type in "<job>"` | `type` other than `batch` or `service` |
| `No tasks in "<job>"` | No `task` block |
| `Duplicate task name in "<job>"` | Two tasks share a label |

## `meta` block

Key/value strings carried with the job. Every key reaches each task as the
environment variable `VAGABOND_META_<KEY>` (see
[`parameterized`](#parameterized-block)).

```hcl
meta {
  project = "example"
  purpose = "ci"
}
```

- Keys are free-form. Values must be strings or convert to one (numbers and
  bools do). A list or object is an error:

  ```text
  Error: Invalid value

    on build.vagabond.hcl line 3, in job "build":
     3:     tags = ["x"]

  The value for "tags" must be a string: string required, but have tuple.
  ```

- A value supplied with `-meta` overrides the same key here, and
  `${meta.<key>}` reads the result, so a value here is the default for an
  optional key a submission leaves out (see [Interpolation](#interpolation)).

## `parameterized` block

Declares the metadata a submission supplies, and whether it takes a payload.
Values are passed with `-meta <key>=<value>` on `job validate`, `job plan`,
`job run` and `job dispatch`, or the `Meta` field of the [API](api.md).

Each `meta` block declares one key, named by its label:

```hcl
parameterized {
  payload = "optional"

  # Must be supplied on every run and dispatch.
  meta "version" {}

  # May be supplied.
  meta "target" { optional = true }

  # Must be supplied, and never stored or shown.
  meta "token" { secret = true }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `payload` | string | no | `"optional"` | Whether a run takes a payload: `"optional"`, `"required"` or `"forbidden"` (see [Payload](#payload)) |

`meta` block attributes:

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `optional` | bool | no | `false` | The key may be left out; otherwise every submission supplies it |
| `secret` | bool | no | `false` | The key's value reaches the tasks but no record of the run (see [Secret metadata](#secret-metadata)) |

A `parameterized` block with no `meta` blocks takes no metadata. Keys and
`payload` are read before anything else in the file is evaluated, so they must
be literal; a `${meta.*}` reference there fails with `Variables not allowed`.
A key declared twice is refused at the second declaration:

```text
Error: Duplicate metadata key in job "build"

  on dup.vagabond.hcl line 6, in job "build":
   6:     meta "version" { optional = true }

Key "version" is declared more than once. Remove one.
```

### Supplying values

| Command | Metadata rule |
|---|---|
| `job validate`, `job plan <file>`, `job run` | Every required key must be supplied. Undeclared keys are accepted |
| `job register` | No values. Each declared key stands as its own literal text (`${meta.version}` becomes the string `${meta.version}`), even one with a default in `meta`, so the file validates in full |
| `job dispatch`, `job plan <name>` | Job with no `parameterized` block: no metadata at all. Otherwise every key must be declared, and every required key supplied |

A missing required key fails before any other evaluation, pointing at its
declaration:

```text
Error: Unset metadata for job "go-test"

  on examples/go-test.vagabond.hcl line 39, in job "go-test":
  39:     meta "version" {}

This job requires metadata that was not supplied: version. Pass each one with
-meta <key>=<value>.
```

Dispatch errors, returned by the server:

| Error | Cause |
|---|---|
| `job "<job>" is not parameterized, so dispatch takes no metadata` | `-meta` given for a job with no `parameterized` block |
| `job "<job>" does not declare metadata <keys>; declare each in a meta block in parameterized` | Key not declared |
| `job "<job>" requires metadata that was not supplied: <keys>` | Required key missing |

### Secret metadata

A key marked `secret = true` is delivered like any other: its task receives it
as `VAGABOND_META_<KEY>` and `${meta.<key>}` reads it. What changes is what
Vagabond keeps:

- The dispatch record stores `[redacted]` in place of the value, so
  `dispatch status`, `GET /v1/dispatch/{id}` and `GET /v1/dispatches?meta=true`
  show `[redacted]`.
- A provider error quoting the value has it replaced with `[redacted]` before
  it is recorded or returned, as for rendered template values (see
  [Provider errors](dispatch.md#provider-errors)).
- Output the task prints has the value masked, each byte a `*`, before it is
  stored ([Secret values in output](dispatch.md#secret-values-in-output)).

The provider still receives the value in the task's environment and keeps it
where it keeps the rest of the request, as it does rendered template values
([Where the values end up](dispatch.md#where-the-values-end-up)).

The `-meta` flag itself rejects a pair without `=` (`expected key=value, got "a"`),
an empty key, and a key given twice (`key "a" was given more than once`).

### Payload

A payload is bytes sent with one run, such as a patch or an input file. The
task's templates read it with the [`payload`](#template-block) function;
nothing else sees it.

```hcl
job "apply-patch" {
  parameterized {
    payload = "required"
  }

  task "apply" {
    driver = "container"

    config {
      image   = "alpine:3.20"
      command = "sh"
      args    = ["-c", "git apply /local/change.patch"]
    }

    template {
      data        = "{{ payload }}"
      destination = "local/change.patch"
    }
  }
}
```

```sh
git diff | vagabond job dispatch -payload - apply-patch
```

| `payload` | A run |
|---|---|
| `"optional"` | May send one. A template's `payload` renders empty when none was sent |
| `"required"` | Must send one |
| `"forbidden"` | Must send none |

- A job with no `parameterized` block takes no payload.
- It is sent with `-payload <file>` on `job run` and `job dispatch`, `-` for
  standard input, or the `Payload` field of the [API](api.md), base64 in JSON.
  `job validate` and `job plan` take none.
- At most 256 KiB.
- It is never stored: not in the dispatch record, not in the job's versions,
  and never sent to a [job plugin](job-plugins.md). A file template writes it
  whole, so a binary payload arrives as sent; only the `containerd` and
  `firecracker` pools place files. An `env` template can carry a one-line
  payload to any provider.
- A required payload is checked when a run starts, so `job register`,
  `job validate` and `job plan` accept the job without one.

| Error | Cause |
|---|---|
| `Invalid payload setting in job "<job>"` | `payload` is not `"optional"`, `"required"` or `"forbidden"` |
| `Unexpected payload for job "<job>"` | A payload sent to a job with no `parameterized` block, or one forbidding it |
| `Payload too large` | More than 256 KiB |
| `job "<job>" requires a payload, and none was sent` | A run of a job requiring one, started without it |

### Interpolation

`${meta.<key>}` is available in every attribute of the job, including inside
`config`, `env` and `meta`, except inside `parameterized` and in block labels.
It resolves against the job's `meta` block overridden by supplied values
(`-meta`), the same map the [`VAGABOND_META_<KEY>`](#vagabond_meta_key-variables)
variables carry. A value in `meta` is therefore the default for an optional
key:

```hcl
meta {
  tag = "1.27"
}

parameterized {
  meta "tag" { optional = true }
}

task "test" {
  driver = "container"

  config {
    # golang:1.27 unless a submission supplies tag
    image = "golang:${meta.tag}"
  }
}
```

Inside the `meta` block itself, references resolve against supplied values
only, so one `meta` value cannot read another.

A reference to a key that was neither supplied nor set in `meta` fails with
its position, whether the key is misspelled or an optional one left out:

```text
Error: Unsupported attribute

  on build.vagabond.hcl line 9, in job "build":
   9:       image = "golang:${meta.vrsion}"

This object does not have an attribute named "vrsion".
```

Declare every key a submission supplies in a `meta` block in `parameterized`,
so that `job register` and `job dispatch` accept it. A key only the job's
`meta` block sets is readable but cannot be overridden at dispatch.

### `VAGABOND_META_<KEY>` variables

Every task's environment receives one variable per metadata key: the job's
`meta` block, overridden by supplied values.

- The key is upper-cased and every character outside `[A-Z0-9_]` becomes `_`:
  `build-id` becomes `VAGABOND_META_BUILD_ID`.
- Two keys that become the same variable, such as `build-id` and `build_id`,
  are refused: `Metadata keys "build-id" and "build_id" both reach its tasks
  as VAGABOND_META_BUILD_ID. Rename one.`
- An `env` entry with the same name wins over the generated variable, and a
  rendered [`template`](#template-block) key over both.

## `periodic` block

Launches a registered job on a schedule. The block takes effect once the job
is registered with [`job register`](cli.md#job-register). From then on, each
time a cron matches, the job's current version is dispatched, the same as
[`job dispatch`](cli.md#job-dispatch) would. `job run` refuses a file with a
`periodic` block, and `job dispatch` still launches a periodic job at once,
outside its schedule.

```hcl
periodic {
  # Required. Five-field crons or macros; the earliest match wins.
  crons = ["0 3 * * 1-5", "@weekly"]

  # Optional. The zone the crons are read in.
  time_zone = "Europe/Berlin"

  # Optional. Skip a launch while a dispatch of the job is still running.
  prohibit_overlap = true

  # Optional. false keeps the block but launches nothing.
  enabled = true
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `crons` | list(string) | yes | - | When to launch. At least one |
| `time_zone` | string | no | `UTC` | The [IANA zone](https://en.wikipedia.org/wiki/List_of_tz_database_time_zones) the crons are read in, such as `America/New_York` |
| `prohibit_overlap` | bool | no | `false` | Skip a launch while any dispatch of the job is running, including one started by hand |
| `enabled` | bool | no | `true` | `false` stops launches without removing the block |

A periodic job cannot have a `parameterized` block. A scheduled launch has no
metadata to give it, so a job that needed some would fail at every launch.
A service takes neither block ([`service` block](#service-block)).

### Crons

A cron is five fields, or one of the macros below. Every launch falls on a
whole minute.

| Field | Values |
|---|---|
| minute | `0-59` |
| hour | `0-23` |
| day of month | `1-31` |
| month | `1-12`, or `jan` to `dec` |
| day of week | `0-7`, where `0` and `7` are both Sunday, or `sun` to `sat` |

Each field takes `*`, a list (`1,15`), a range (`1-5`) or a step (`*/15`).
When both day of month and day of week are restricted, a day matching either
one launches, as in cron. A day-of-week range may end on Sunday: `5-7` and
`fri-sun` are both Friday to Sunday. Crons are read as Nomad's periodic jobs
read them, with the same library.

| Macro | Same as |
|---|---|
| `@yearly`, `@annually` | `0 0 1 1 *` |
| `@monthly` | `0 0 1 * *` |
| `@weekly` | `0 0 * * 0` |
| `@daily` | `0 0 * * *` |
| `@hourly` | `0 * * * *` |

Macros are read in either case. A seconds field, a year field and any other
macro are refused.

### When launches happen

- **The first launch** is the first match after the job is registered.
  Registering never launches a time that has already passed. The same holds
  when a stopped job is registered again, a `periodic` block is added to a
  job, or `enabled` goes back to `true`. Registering a changed version of a
  job that was already periodic keeps its place in the schedule.
- **Missed launches:** when no server ran across one or more matches, the
  first server to run again launches the job once, not once per match it
  missed.
- **Overlap:** with `prohibit_overlap`, a launch while a dispatch of the job
  is running is skipped. The skipped launch counts as made, so nothing
  launches until the next match.
- **Several servers:** every server sharing the database watches the
  schedules, and the database lets exactly one of them make each launch. A
  job registered through one server is seen by the others within a minute.
- **A refused launch,** for quota or any other reason, is recorded as a
  refused dispatch, the same as any other, and is not retried. The next match
  tries again.
- **A server that stops** between claiming a launch and starting its dispatch
  loses that launch. The window is one read of the job's version.

### Clock changes

Crons follow the clock in `time_zone`, and a launch waits for the clock to
show a matching time later than any it has shown before.

- When clocks go back, the repeated hour launches nothing, since its times
  already launched the first time round. `30 1 * * *` in `America/New_York`
  launches once on the first Sunday of November, and a job due every minute
  pauses for that hour.
- When clocks go forward, a time in the skipped hour launches when the clock
  jumps past it. `30 2 * * *` launches at 03:00 on the second Sunday of March.

`UTC`, the default, has no clock changes.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `No crons in "<job>"` | `crons = []` |
| `Invalid cron in "<job>"` | Not five fields or a macro, a malformed or out-of-range field, or a cron no date matches, such as `0 0 30 2 *`. The detail names the cron |
| `Invalid time zone in "<job>"` | An unknown zone, an empty one, or `Local`, which servers in different zones would read differently |
| `Periodic job "<job>" is parameterized` | A `parameterized` block beside `periodic` |

## `routing` block

The job's provider selection policy. Omitting the block admits every provider
and uses every default.

```hcl
routing {
  # Base scorer for ranking. "free-first" is the only strategy.
  strategy = "free-first"

  # How provider tiers order candidates. Defaults to the server's setting.
  tiers = "weighted"

  # Allowlist. Order carries no meaning; ranking decides.
  providers = ["gcp-cloud-run", "homelab"]

  # Ceiling per execution. 0 refuses any provider that charges.
  max_cost_usd = 0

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
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `strategy` | string | no | `free-first` | Base scorer used to rank admitted providers. See [ranking](scheduling.md#ranking) |
| `tiers` | string | no | server's `scheduling.tiers`, else `strict` | Tier mode, `strict` or `weighted`. See [tiers](scheduling.md#tiers) |
| `providers` | list(string) | no | all providers | Provider names the job may use. Empty or omitted admits all |
| `max_cost_usd` | integer | no | `0` | Highest per-execution estimated cost accepted |
| `constraint` | block | no | - | Hard requirement, repeatable |
| `affinity` | block | no | - | Preference, repeatable |

**`providers`:** an allowlist, not a failover chain. A provider absent from a
non-empty list is rejected with `not-allowlisted`; the rest are admitted or
rejected on their own merits and ranked by score. Names are the labels of
`provider` blocks in the server configuration and are not checked at
validation; an unknown name matches nothing.

**`tiers`:** overrides the server's
[`scheduling` block](configuration.md#scheduling-block) for this job. `strict`
ranks every admitted provider in a lower `tier` ahead of any in a higher one;
`weighted` averages the tier into the score. Providers without a `tier` are in
tier 0, so on a deployment that sets no tiers both modes rank the same.

**`max_cost_usd`:** a whole number (`0.5` is a decode error:
`value must be a whole number`). A provider whose `provider.estimated_cost`
exceeds it is rejected with `cost-policy`. Every provider publishes an
estimated cost of `0`. The value also decides how quota pools apply:

| `max_cost_usd` | Quota |
|---|---|
| `0` or omitted | A provider whose quota pools cannot fit the task is rejected with `quota-exhausted`, and dispatch refuses a reservation that no longer fits |
| Greater than `0` | Neither refuses. The task runs past a spent allowance and its usage is still charged (see [quotas](quotas.md)) |

A service's task is charged one block of its usage at admission, and the
value decides as above whether a provider without room for one is rejected.
The proxy's charges for its requests are refused at a pool's limit whatever
the value ([Quotas: Services](quotas.md#services)).

A negative value is accepted and rejects every provider with `cost-policy`.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Unknown routing strategy in "<job>"` | `strategy` other than `free-first` |
| `Unknown tier mode in "<job>"` | `tiers` other than `strict` or `weighted` |

### `constraint` block

A hard requirement. A provider that fails any constraint is rejected with
`constraint-unmet`, naming the first constraint it failed and the value it
publishes. Constraints are evaluated in file order.

```hcl
constraint {
  attribute = "provider.max_duration"
  operator  = ">="
  value     = "30m"
}

constraint {
  attribute = "provider.meta.region"
  operator  = "is_set"
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `attribute` | string | yes | - | Attribute to test. See [attributes](#attributes) |
| `operator` | string | yes | - | Comparison. See [operators](#operators) |
| `value` | string | for comparisons | `""` | Right-hand side. Must be omitted for `is_set` and `is_not_set` |

Plan output for a failed constraint:

```text
gcp-cloud-run  rejected  constraint-unmet  The job requires provider.architecture set_contains "arm64" and this provider publishes "amd64".
```

### `affinity` block

A preference. A provider that fails an affinity stays admitted and scores
lower. Affinities never reject.

```hcl
affinity {
  attribute = "provider.meta.region"
  operator  = "="
  value     = "us-central1"
  weight    = 25
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `attribute` | string | yes | - | Attribute to test |
| `operator` | string | yes | - | Comparison |
| `value` | string | for comparisons | `""` | Right-hand side |
| `weight` | integer | no | `50` | Relative importance. Must be positive |

**Scoring:** the affinity score is the sum of the weights of satisfied
affinities divided by the sum of all weights, from 0 to 1. It is averaged with
the strategy's base score, and the tier score under `weighted` tiers, into the
plan's `score`. A job with no affinities
has no affinity scorer at all, so it does not halve every score. See
[ranking](scheduling.md#ranking).

**Validation (constraints and affinities):**

| Diagnostic | Cause |
|---|---|
| `Unknown constraint attribute in "<job>"` / `Unknown affinity attribute in "<job>"` | Attribute not published and not under an open prefix. Detail lists the known attributes |
| `Unknown constraint operator in "<job>"` / `Unknown affinity operator in "<job>"` | Operator outside the table below |
| `Missing constraint value in "<job>"` / `Missing affinity value ...` | Comparison operator with no `value` |
| `Unexpected constraint value in "<job>"` / `Unexpected affinity value ...` | `value` given with `is_set` or `is_not_set` |
| `Invalid affinity weight in "<job>"` | `weight` zero or negative |

The server repeats the attribute check at admission; a job reaching it with an
unknown attribute is rejected by every provider with `attribute-unknown`.

### Operators

Every attribute is a string. The operator decides how it is read.

| Operator | Holds when | Attribute absent |
|---|---|---|
| `=` | Exact string equality | false |
| `!=` | Not exactly equal | **true** |
| `<` `<=` `>` `>=` | Ordered comparison, see below | false |
| `set_contains` | The comma-separated attribute has `value` as a member; whitespace around members is ignored | false |
| `is_set` | The provider publishes the attribute; takes no `value` | false |
| `is_not_set` | The provider does not publish it; takes no `value` | **true** |

Ordering operators read both sides as the first of these that parses on both
sides:

1. Go durations (`15m`, `1h30m`). `provider.max_duration` is published as
   `15m0s` and compares correctly against `value = "10m"`.
2. Integers.
3. Floats.
4. Strings, compared lexically.

A bare number is not a valid duration, so numeric attributes are never read as
durations.

`provider.architecture` and `provider.drivers` hold sets. Use `set_contains`;
`=` asks whether the set is exactly that one value.

### Attributes

A constraint or affinity can name three kinds of attribute:

| Prefix | Source | Checked at validation |
|---|---|---|
| `provider.<name>` | Published by Vagabond from the provider's capabilities, quota and tier | Yes, against the table below |
| `provider.meta.<key>` | The `meta` block of the provider's configuration block | No |
| `node.label.<key>` | An agent's `-label` flags, present only while a node is judged and ranked | No |

Published attributes:

| Attribute | Type | Published | Description |
|---|---|---|---|
| `provider.architecture` | set | When the provider lists any | Architectures offered, e.g. `amd64,arm64` |
| `provider.drivers` | set | When the provider lists any | Drivers offered, e.g. `container` |
| `provider.max_duration` | duration | When the provider states a limit | Longest task accepted, e.g. `15m0s` |
| `provider.max_cpu` | integer | When the provider states a limit | Millicores available to one task |
| `provider.max_memory` | integer | When the provider states a limit | MiB available to one task |
| `provider.internet` | bool | Always | `true` when the provider offers outbound internet |
| `provider.private_network` | bool | Always | `true` when the provider offers private network access |
| `provider.arbitrary_images` | bool | Always | `true` when any container image may be run |
| `provider.files` | bool | Always | `true` when the provider places the files a task's templates write: the `containerd` and `firecracker` pools |
| `provider.services` | bool | Always | `true` when the provider hosts a service job's task: a `firecracker` node, or a `containerd` node whose agent runs without `-host-network` |
| `provider.caches` | bool | Always | `true` when the provider restores and saves a task's [`cache`](#cache-block): the `containerd` pool |
| `provider.isolation` | string | When the provider states it | How a workload is kept from others on the same machine: `vm` for its own virtual machine (`firecracker`, Cloud Run jobs, Lambda), `container` for a container on a shared kernel (`containerd`, Code Engine) |
| `provider.estimated_cost` | integer | Always, including `0` | Estimated cost per execution |
| `provider.free_quota_percent` | integer | Always | Tightest remaining allowance, 0-100, see below |
| `provider.tier` | integer | Always, including `0` | The provider's [`tier`](configuration.md#tiers) from the server configuration |

A limit the provider never stated is absent rather than `0`, so `is_set` and
`is_not_set` distinguish "no limit stated" from "a limit of zero".

**`provider.isolation`:** a task that must run in a virtual machine of its
own, such as one running code nobody reviewed, constrains it, and every
provider sharing a kernel between workloads, or stating nothing, is rejected
with `constraint-unmet`:

```hcl
constraint {
  attribute = "provider.isolation"
  operator  = "="
  value     = "vm"
}
```

**`provider.free_quota_percent`:** computed per task at admission. It is the
lowest remaining percentage among the quota pools this task would charge,
across the provider's own pools and the namespace's share of them, floored to
an integer. A pool the task does not charge (for example a duration-metered
pool for a task with no `timeout`) does not lower it. A provider with no pools,
or a task that charges none, reports `100`. See [quotas](quotas.md).

**`provider.meta.*`:** from the provider block in the server configuration:

```hcl
# server configuration
provider "gcp-cloud-run" {
  type = "cloud-run"
  meta {
    region = "us-central1"
  }
}
```

```hcl
# job file
constraint {
  attribute = "provider.meta.region"
  operator  = "="
  value     = "us-central1"
}
```

A group of providers is a `meta` key holding comma-separated names, selected
with `set_contains`; a provider outside it is rejected `constraint-unmet`. See
[grouping providers](configuration.md#grouping-providers).

**`node.label.*`:** a [`containerd` or `firecracker`](agent.md) provider judges and ranks each
connected node separately, and while it does, that node's labels are
published under `node.label.`. A node failing a constraint is not a
candidate, and an affinity ranks the nodes it matches first. On any other
provider the attribute is absent, so `=` fails and `!=` and `is_not_set`
hold.

```hcl
constraint {
  attribute = "node.label.disk"
  operator  = "="
  value     = "ssd"
}
```

## `task` block

One unit of work. A job runs its tasks one after another in declaration order
and stops at the first task that fails or gets no answer. Each task is
admitted, ranked and dispatched independently, so tasks of one job may run on
different providers. A service job has exactly one task, which is deployed
rather than run ([`service` block](#service-block)).

```hcl
task "test" {
  driver            = "container"
  working_directory = "/workspace"
  timeout           = "15m"

  config {
    image   = "golang:1.27"
    command = "go"
    args    = ["test", "./..."]
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | - | Task name, unique within the job |
| `driver` | string | yes | - | Execution contract: `container`, `function` or `worker` |
| `working_directory` | string | no | image default | Directory the command runs in. Applied by `cloud-run`, `cloud-build`, `containerd` and `firecracker`; on an agent node one the image lacks is made, owned by root. Cloud Build ignores the image's own directory and starts a task with none set in `/workspace`, so an image whose entrypoint uses relative paths needs it set. Code Engine has no setting for it, so a task there starts in the image's |
| `timeout` | duration | no | none | Maximum runtime. See [`timeout`](#timeout) |
| `config` | block | depends on driver | - | Driver configuration |
| `env` | block | no | - | Environment variables |
| `vault` | block | no | - | Vault login at submit; see [`vault` block](#vault-block) |
| `template` | block, repeatable | no | - | Text rendered into the environment at submit; see [`template` block](#template-block) |
| `secret` | block, repeatable | no | - | A value fetched at submit, read in `config` and `env` as `${secret.<name>.<key>}`; see [`secret` block](#secret-block) |
| `identity` | block, repeatable | no | - | A token the server signs for the task; see [`identity` block](#identity-block) |
| `source` | block | no | - | Source repository reference |
| `cache` | block | no | - | Directories kept from one successful run to the next; see [`cache` block](#cache-block) |
| `resources` | block | no | - | CPU and memory required |
| `network` | block | no | - | Connectivity required |
| `execution` | block | no | - | Architecture and privilege required |
| `retry` | block | no | - | Retry and reroute policy |
| `service` | block | in a service job | - | How the task answers requests; see [`service` block](#service-block) |

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Missing required argument` (`The argument "driver" is required, but no definition was found.`) | No `driver` |
| `Missing task name in "<job>"` | Empty label |
| `Unknown driver in "<job>" task "<task>"` | Driver outside `container, function, worker`. Names are lowercase and exact |

### Drivers

| Driver | Contract | Providers offering it |
|---|---|---|
| `container` | Run an arbitrary container image to completion; the exit status is the result | Cloud Run (`cloud-run`), Cloud Build (`cloud-build`), Code Engine (`code-engine`), agent nodes (`containerd`, `firecracker`) |
| `function` | Invoke a predeployed function that replies with the task's exit code and output | Lambda (`lambda`), OCI Functions (`oci-functions`) |
| `worker` | Invoke a predeployed constrained executor, such as an edge or Wasm runtime | None; every provider rejects it with `driver-unsupported` |

A provider that does not offer the task's driver is rejected with
`driver-unsupported`.

A service's task uses `container`, and only `containerd` and `firecracker`
providers host one. Every other provider is rejected with
`service-unsupported`.

### `config` block

Driver-specific attributes. Vagabond itself reads only `image`; each provider
reads the keys it needs and ignores the rest.

- Attributes only. A nested block is an error:

  ```text
  Error: Blocks are not supported in config

    on build.vagabond.hcl line 10, in job "build":
    10:       limits {

  A task config block holds attributes only, and "limits" is a block. Write it
  as an attribute instead, for example limits = { ... }.
  ```

- Values may reference `${meta.*}`; every reference is checked at validation.
- Values may read a [secret](#secret-block) as `${secret.<name>.<key>}`, all
  but `image`.
- An unknown key is ignored silently, so a misspelled optional key has no
  effect.
- A key of the wrong type (for example a list for `command`) is treated as
  absent by the provider.

**`image` and admission:** when the task sets `image`, a provider that runs
only its own images (`provider.arbitrary_images = false`, e.g. Lambda) is
rejected with `image-unsupported`. A non-string `image` fails admission with
`Invalid image`.

#### `container` driver

Read by the Cloud Run, Cloud Build, Code Engine, `containerd` and `firecracker` providers.

```hcl
config {
  image   = "golang:1.27"
  command = "go"
  args    = ["test", "-race", "./..."]
}
```

| Key | Type | Required | Default | Description |
|---|---|---|---|---|
| `image` | string | yes | - | Image reference to pull and run |
| `command` | string | no | image entrypoint | Replaces the entrypoint with this single executable |
| `args` | list(string) | no | image default | Arguments. Each element is one argument; nothing is split on spaces |

`command` is one string, not a list. Put flags and arguments in `args`. For a
shell pipeline use `command = "sh"` and `args = ["-c", "..."]`.

A container task without `image` fails validation:
`Missing image in "<job>" task "<task>"` (`A container task runs an image, so its config block must set one.`).

#### `function` driver

Read by the Lambda and OCI Functions providers, which invoke a function
deployed outside Vagabond with the same event and read the same reply.

```hcl
config {
  function = "arn:aws:lambda:us-east-1:123456789012:function:lint"
  args     = ["--strict"]
}
```

| Key | Type | Required | Default | Description |
|---|---|---|---|---|
| `function` | string | yes | - | The function to invoke: a Lambda function name or ARN, or an OCI function OCID |
| `args` | list(string) | no | - | Passed in the event as `args` |

Do not set `image` on a function task: both providers publish
`provider.arbitrary_images = false` and would reject the task with
`image-unsupported`.

The function is invoked synchronously with this JSON event; `args` and `env`
are omitted when empty:

```json
{
  "execution_id": "01926f3a-7c4e-7b1a-9d2e-5b8f4c1e9a2f",
  "args": ["--strict"],
  "env": {
    "CI": "true",
    "VAGABOND_META_VERSION": "1.4.2"
  }
}
```

Neither platform reports an exit code, so the function replies with the
task's:

```json
{
  "exit_code": 0,
  "output": "lint: 0 issues\n"
}
```

| Reply | Result |
|---|---|
| `exit_code` 0 | `succeeded`, with `output` as the task's logs |
| Any other `exit_code` | `failed` with that exit code, with `output` as the task's logs |
| Anything else: no `exit_code`, not JSON, or the platform's own error for a function that crashed or timed out | `failed` with exit code 1, with the whole reply as the task's logs |

`env` carries the whole task environment, rendered
[`template`](#template-block) values included, so a function reads its secrets
from the event, not from its process environment.

What the function prints goes to the platform's own logs, not the task's.
`function` is not checked at validation. A task without it passes
validation and fails at dispatch as an internal failure
(`task "<task>" names no function`).

#### `worker` driver

No provider offers `worker`. No config keys are read.

### `env` block

Environment variables for the task, as free-form key/value pairs.

```hcl
env {
  CI          = "true"
  CGO_ENABLED = "0"
  VERSION     = "${meta.version}"
}
```

- Values may reference `${meta.*}`, and read a [secret](#secret-block) as
  `${secret.<name>.<key>}`.
- Values must be strings or convert to one: numbers and bools do. A list or
  object fails validation with `Invalid value: The value for "<NAME>" must be
  a string`, at its line, so the job is refused by `job validate`,
  `register` and `run`.

**The task's environment**, lowest precedence first; a later source wins on
the same name:

| Source | Set |
|---|---|
| `VAGABOND_META_<KEY>` | One per metadata key ([`VAGABOND_META_<KEY>` variables](#vagabond_meta_key-variables)) |
| `env` block | As written, `${meta.*}` substituted, and `${secret.*}` at each submission |
| [`template`](#template-block) blocks | What they render at each submission, in declaration order, a later template over an earlier one |

Cloud Run passes the variables sorted by name. Lambda and OCI Functions pass
them in the event's `env` object, not as the function's process environment.
Where each platform keeps them afterwards:
[Dispatch: Where the values end up](dispatch.md#where-the-values-end-up).

### `vault` block

Asks for a Vault login for the task. At each submission, and at each start of
a service's instance, the server signs the task an identity token, logs in at
Vault's JWT auth method with it, fetches the task's `vault`
[secrets](#secret-block) and renders its [templates](#template-block) as that
login, and revokes the
Vault token unless a read took out a lease
([Dispatch: Secrets and templates](dispatch.md#secrets-and-templates),
[Services: Secrets](services.md#secrets)).

```hcl
vault {
  role = "vagabond-ci" # optional
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `role` | string | no | the server's `vault` `role`, else Vault's `default_role` | Role in the JWT auth method to log in as |

- `vault {}` logs in as the server's role
  ([`vault` block](configuration.md#vault-block)).
- The block puts nothing in the environment by itself; its secrets and
  templates do.
- What Vault sees: an RS256 token whose `sub` is `<namespace>:<job>:<task>`,
  with `vagabond_namespace`, `vagabond_job`, `vagabond_task` and
  `vagabond_execution` claims
  ([Architecture: Workload identity](architecture.md#workload-identity)). Its
  audience and lifetime are the task's `vault_default`
  [identity](#identity-block) when it declares one, else the server's
  `default_identity`, else `vault.io` and 15 minutes
  ([Configuration: `vault` block](configuration.md#vault-block)).
- `role = ""` fails validation: `Empty Vault role in "<job>" task "<task>"`.
  Omit it to log in as the default.
- Any other attribute, such as Nomad's `policies`, `change_mode` or `env`, is
  `Unsupported argument`, at its line.

### `template` block

Text rendered at each submission, or at each start of a service's instance,
either into the task's environment as `KEY=value` lines or into a file under
the task directory. Repeatable;
templates are numbered from 1 in declaration order, the number errors name
them by.

```hcl
vault {}

# Into the environment
template {
  data = <<-EOT
    {{ with secret "secret/data/vagabond-jobs/ci/build/registry" }}
    REGISTRY_USER={{ .Data.data.username }}
    REGISTRY_TOKEN={{ .Data.data.token }}
    {{ end }}
  EOT
  env  = true
}

# Into a file the task reads at /secrets/ca.pem
template {
  data        = "{{ with secret \"pki_int/cert/ca\" }}{{ .Data.certificate }}{{ end }}"
  destination = "secrets/ca.pem"
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `data` | string | yes | - | A Go `text/template` |
| `env` | bool | `env` or `destination` | `false` | Render into the task's environment as `KEY=value` lines |
| `destination` | string | `env` or `destination` | - | Render into this file: a path under `local/` or `secrets/` |
| `perms` | string | no | `"0644"` | The file's permission bits in octal, at most `"0777"`; only with `destination` |

**Functions:** three beyond Go's built-in template functions (`printf`,
`index`, `eq`, ...). Any other name, such as consul-template's `key` or
`toJSON`, fails validation as `Invalid template`.

| Call | Returns |
|---|---|
| `secret "<path>"` | The Vault response at `<path>`, read as the task's login: `.Data` is what Vault returned, with `.LeaseDuration`, `.Warnings` and the rest of the response beside it |
| `env "<NAME>"` | The task's environment variable `<NAME>` as it stands before any template renders: its `VAGABOND_META_<KEY>` variables, then its `env` block. Empty for a name the task lacks |
| `payload` | The bytes the run was sent, exactly, or empty when none was sent (see [Payload](#payload)) |

- The path is read as written. A KV v2 secret is read at `<mount>/data/<path>`
  and its keys are under `.Data.data`: `{{ with secret "secret/data/x" }}KEY={{ .Data.data.key }}{{ end }}`.
  A KV v1 secret's keys are under `.Data`.
- `secret` takes one argument, the path, and only reads.
- A path that holds nothing fails the render rather than rendering empty.
- A key the secret lacks fails the render. Go's default would write
  `<no value>` into the environment; templates render with
  `missingkey=error`.
- `secret` reads with the task's login, so a template calling it in a task
  with no `vault` block fails validation: `Template reads Vault without a
  vault block in "<job>" task "<task>"`.
- `env` never reads the server's own environment, and sees nothing a
  template rendered, an earlier one included.
- `env` picks a secret by dispatch, still only within what the task's Vault
  policy lets it read:
  `{{ with secret (printf "secret/data/vagabond-jobs/ci/runner/%s" (env "VAGABOND_META_REPO")) }}`.
- `payload` is output as sent, never run as a template, so `{{` in it stays
  `{{`. A template calling it in a job that takes no payload fails validation:
  `Template reads a payload its job does not take in "<job>" task "<task>"`.

**Files:**

- The task directory has two parts, `local/` and `secrets/`, which the task
  sees at `/local` and `/secrets`, as in Nomad. A destination is a path under
  either, cleaned: `secrets/./ca.pem` is `secrets/ca.pem`.
- What a file template renders is written whole, not read as `KEY=value`.
- Each part holding a file is mounted read-only. A file belongs to root inside
  the task: at the default `0644` any process reads it, at `0600` only root.
- Only the `containerd` and `firecracker` pools place files. Admission
  rejects every other provider with `files-unsupported`
  ([Scheduling](scheduling.md)).
- Files travel inside the message the server sends the agent, which carries
  at most 4 MiB, so they are for certificates and configuration, not data.
- On containerd they are written under the agent's data directory, at
  `files/<execution>/`, and deleted with the execution. In a microVM they are
  written into its root, the execution's own snapshot, deleted with it.

**Output** of an `env` template is read as an env file, by
[go-envparse](https://github.com/hashicorp/go-envparse):

- One `KEY=value` per line. Blank lines and lines starting with `#` are
  skipped; an `export ` prefix and the whitespace around the key and the value
  are dropped.
- In an unquoted value, `#` starts a comment and a quote starts a quoted run,
  and each line of a value spanning lines is read as a line of its own. A
  value that may hold `#`, a quote, a backslash or a line break is written
  quoted: `TOKEN={{ printf "%q" .Data.data.token }}`. A double-quoted value
  takes JSON's escapes (`\"`, `\\`, `\n`, `\t`, `\uXXXX`).
- A line that is not `KEY=value`, or holds a control character such as a
  tab, even inside quotes, fails the render, naming the template and the line
  of its output.
- Keys must be environment variable names, `[A-Za-z_][A-Za-z0-9_]*`. Any other
  key fails the render, naming the template.
- A key set twice in one template keeps its last value; a later template
  overrides an earlier one, and every template overrides the `env` block and
  `VAGABOND_META_<KEY>`.

**HCL interpolation:** `data` is an HCL string, evaluated when the job file is
parsed, before the template renders. `${meta.<key>}` is substituted as in any
attribute. A literal `${` or `%{` is written `$${` or `%%{`:

```hcl
template {
  data = "GREETING=hello $${USER}\nVERSION=${meta.version}\n"
  env  = true
}
```

renders `GREETING=hello ${USER}` and the supplied `version`. Go's `{{` and
`}}` need no escape.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Template without output in "<job>" task "<task>"` | Neither `env = true` nor `destination` |
| `Template with two outputs in "<job>" task "<task>"` | Both `env = true` and `destination` |
| `Template perms without a file in "<job>" task "<task>"` | `perms` on an `env` template |
| `Invalid template destination in "<job>" task "<task>"` | A destination outside `local/` and `secrets/`: absolute, climbing out with `..`, elsewhere, or naming the directory itself |
| `Duplicate template destination in "<job>" task "<task>"` | Two templates writing the same file, once cleaned |
| `Invalid template perms in "<job>" task "<task>"` | `perms` not octal, or past `0777` |
| `Invalid template in "<job>" task "<task>"` | `data` does not parse, or calls a function other than `secret`, `env`, `payload` and Go's own: `Template 1 does not parse: template: 1:1: function "key" not defined.`, the second number the line within `data` |
| `Template reads Vault without a vault block in "<job>" task "<task>"` | A template calling `secret` in a task with no `vault` block: `Template 1 calls secret, which reads Vault, but the task has no vault block to log in with.` |
| `Template reads a payload its job does not take in "<job>" task "<task>"` | A template calling `payload` in a job with no `parameterized` block, or one forbidding a payload: `Template 1 calls payload, but the job takes no payload: ...` |
| `Missing required argument` | No `data` |
| `Unsupported argument` | Any other attribute, such as Nomad's `change_mode`, `splay`, `uid` or `gid`, at its line |

Validation reads the job file alone. Paths, policies and what a secret holds
are known only at submit, where a failure fails the run without rerouting it
([Dispatch: Render failures](dispatch.md#render-failures)).

### `secret` block

A value the server fetches at each submission, and at each start of a
service's instance, read in the task's `config` and `env` as
`${secret.<name>.<key>}`. Repeatable.

```hcl
task "api" {
  driver = "container"

  vault {
    role = "api"
  }

  secret "db" {
    provider = "vault"
    path     = "kv/api/db"

    config {
      engine = "kv_v2"
    }
  }

  config {
    image = "registry.example.com/api:1.4"
    args  = ["--user", "${secret.db.user}"]
  }

  env {
    DB_PASSWORD = "${secret.db.password}"
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | - | The name references read it by: up to 128 letters, digits and underscores, not starting with a digit |
| `provider` | string | yes | - | Where it is fetched from: `vault`, or the name of a [`job_plugin`](configuration.md#job_plugin-block) that takes the fetch hook |
| `path` | string | yes | - | Where the provider reads it |
| `config` | block | no | - | The `vault` provider's settings |
| `env` | block | no | - | Values a job plugin is sent with the path |

**The `vault` provider** reads `path` with the task's Vault login, so the task
needs a [`vault` block](#vault-block) and its role's policies must allow the
path. One login serves every secret and template of the submission.

| `config` | Type | Default | Description |
|---|---|---|---|
| `engine` | string | `"kv"` | `kv` reads `path` as written, and references read the keys of Vault's answer. `kv_v2` reads a KV version 2 mount: `kv/api/db` is read at `kv/data/api/db`, unless the path holds `data/` after the mount already, and references read the secret's own keys |

- With the wrong engine the read succeeds and the keys a reference names are
  missing: `kv` on a version 2 mount gives keys `data` and `metadata`.

**A job plugin provider** is asked through its
[fetch hook](job-plugins.md#fetch) with the path, the `env` values, and the
namespace, job, task and execution the secret is for. What the plugin answers
is the secret's keys, each a string. Which paths a namespace may read is the
plugin's decision.

```hcl
secret "registry" {
  provider = "store"
  path     = "ci/registry"

  env {
    REGION = "${meta.region}"
    LOGIN  = "${secret.db.user}"
  }
}
```

- `env` values may read `${meta.*}` and the secrets declared before this
  one, as `${secret.<name>.<key>}`. They are sent to the plugin alone and
  are not set in the task's environment.
- The provider is checked when the job is submitted, after the job plugins'
  hooks, so a plugin's change is checked too. `job validate` does not know
  the server's plugins and accepts any name.

**Reading a secret:**

- Any `config` or `env` attribute reads `${secret.<name>.<key>}`, inside a
  longer string too: `"postgres://${secret.db.user}@db"`.
- A key that is not an HCL name is read with an index:
  `${secret.db["tls.crt"]}`.
- A `vault` secret's values keep their JSON types. A number converts to a
  string in `env`; an object or list there fails the submission with
  `must be a string`. A job plugin's values are strings.
- `image` may not read a secret: admission picks providers by the image
  before any secret is fetched.
- `template` `data` does not read secrets, since it is evaluated when the job
  is read. A template reads one through an `env` variable holding it:
  `{{ env "DB_PASSWORD" }}`.
- Until a submission, each reference reads as its own text, as metadata does
  at `job register`: `job validate -json` and job plugins see
  `${secret.db.password}`, and a plugin's change keeps it a reference.

**At each submission:**

1. Log in to Vault, once, when a `vault` secret or a template needs it.
2. Fetch each `vault` secret in declaration order, then each job plugin
   secret in declaration order.
3. Evaluate `config` and `env` with the values. A key a secret lacks fails
   here, naming it: `This object does not have an attribute named
   "passwrd".`
4. Render the templates, then sign the [identities](#identity-block).

- The values reach only that submission's copy of the task, are kept out of
  every record, are scrubbed from errors, and are masked in the task's output:
  every string and number among them of 4 characters or more
  ([Dispatch: Secret values in output](dispatch.md#secret-values-in-output)).
- A failure fails the run without rerouting it, as a template's does
  ([Dispatch: Render failures](dispatch.md#render-failures)).
- Every provider takes a task with secrets. Which platforms see the values
  is the operator's decision
  ([Dispatch: Where the values end up](dispatch.md#where-the-values-end-up)).

**Dynamic secrets:** a read that takes out a lease, such as database
credentials from a secrets engine, leaves the task's Vault token unrevoked,
since revoking it would revoke the lease. The token, and the lease with it,
ends at the token's TTL, so the role's `token_ttl` must cover the run
([Deployment: Reading secrets from Vault](deployment.md#reading-secrets-from-vault)).
A template's `secret` read that takes out a lease does the same. Nothing
renews the lease.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Invalid secret name in "<job>" task "<task>"` | A name with anything but letters, digits and underscores, starting with a digit, or past 128 characters |
| `Duplicate secret name in "<job>" task "<task>"` | Two secrets with one name |
| `Secret without a provider in "<job>" task "<task>"` | `provider = ""` |
| `Secret without a vault block in "<job>" task "<task>"` | A `vault` secret in a task with no `vault` block |
| `Env block on a vault secret in "<job>" task "<task>"` | A `vault` secret with an `env` block |
| `Config block on a plugin secret in "<job>" task "<task>"` | A job plugin secret with a `config` block |
| `Secret reads a later secret in "<job>" task "<task>"` | An `env` value reading a secret declared after this one, or this one |
| `Secret without a path in "<job>" task "<task>"` | An empty `path`, or one of slashes alone |
| `Invalid secret engine in "<job>" task "<task>"` | An `engine` other than `kv` and `kv_v2` |
| `Secret in image in "<job>" task "<task>"` | `image` reads `${secret...}` |
| `Unsupported attribute` | A reference to a secret the task does not declare, at its line |
| `Unknown variable` | A `${secret...}` reference in a task with no secrets, at its line |
| `Missing required argument` | No `provider` or no `path` |
| `Unsupported argument` | Any other attribute, in the block or its `config`, at its line |

At submit, after the job plugins' hooks, with a 400:

| Diagnostic | Cause |
|---|---|
| `Unknown secret provider` | A provider that is neither `vault` nor a `job_plugin` the server declares |
| `Secret provider does not fetch secrets` | A job plugin that does not take the fetch hook |

A job plugin provider that cannot be asked what it takes fails the submit
with a 503: `job plugin "<name>", the provider of secret "<secret>", did not
describe itself: ...`.

### `identity` block

A token the server signs for the task at each submission, and at each start
of a service's instance, handed to it in its environment, as a file, or both.
Whoever trusts the server's signing keys can check the token, such as a
cloud's workload identity federation. Repeatable, one block per name.

```hcl
# In the environment as VAGABOND_TOKEN_aws, and at /secrets/vagabond_aws.jwt
identity {
  name = "aws"
  aud  = ["sts.amazonaws.com"]
  ttl  = "1h"
  env  = true
  file = true
}

# The token the server logs in to Vault with, in place of its default
vault {}

identity {
  name = "vault_default"
  aud  = ["vault.example.com"]
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `name` | string | yes | - | Letters, digits and underscores; unique within the task |
| `aud` | list of strings | yes | - | Who the token is for, its `aud` claim |
| `ttl` | duration | no | `15m` | How long the token lives, at most `12h` |
| `env` | bool | no | `false` | Hand it over as `VAGABOND_TOKEN_<name>` |
| `file` | bool | no | `false` | Hand it over as `secrets/vagabond_<name>.jwt`, which the task reads at `/secrets/vagabond_<name>.jwt` |

- The token carries the same claims as the Vault login's, with the issuer
  the server names in `oidc_issuer`
  ([Architecture: Identity token](architecture.md#identity-token)). Each
  submission and each instance gets its own, naming its execution.
- `vault_default` is the identity the server logs in to Vault with. Declared
  in a task with a `vault` block, it replaces the server's `default_identity`
  for that task; with `env` or `file`, the task is handed the same audience
  and lifetime too.
- A token is signed once, at submit or instance start, and never renewed: a
  service instance running longer than `ttl` holds an expired token.
- `VAGABOND_TOKEN_<name>` is set after the templates render, so it wins over a
  template setting the same variable.
- `file = true` places a file, so admission sends the task only to the
  `containerd` and `firecracker` pools, as for a file template. The file is
  `0644` and belongs to root inside the task.
- The token is kept out of every record, scrubbed from errors and masked in
  the task's output, as a rendered template is.
- Any other attribute, such as Nomad's `change_mode`, is `Unsupported
  argument`, at its line.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Invalid identity name in "<job>" task "<task>"` | A name with anything but letters, digits and underscores |
| `Duplicate identity name in "<job>" task "<task>"` | Two identities with one name |
| `Identity without an audience in "<job>" task "<task>"` | `aud = []` |
| `Invalid identity ttl in "<job>" task "<task>"` | A `ttl` that is not a duration, is zero, or is longer than `12h` |
| `Identity handed over nowhere in "<job>" task "<task>"` | Neither `env` nor `file`, except `vault_default` in a task with a `vault` block |
| `Template writes an identity's file in "<job>" task "<task>"` | A template whose `destination` is `secrets/vagabond_<name>.jwt` of an identity with `file = true` |
| `Missing required argument` | No `name` or no `aud` |

### `source` block

A source repository reference, stored with the job.

```hcl
source {
  type        = "git"
  repository  = "https://git.example.com/example/service.git"
  ref         = "${meta.version}"
  destination = "/workspace"
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `type` | string | yes | - | Source type, e.g. `git`. Not checked |
| `repository` | string | yes | - | Repository URL |
| `ref` | string | no | - | Revision |
| `destination` | string | no | - | Path |

No provider reads this block: nothing is fetched before the task starts. A
task that needs its source checks it out itself, for example from
`VAGABOND_META_VERSION`.

### `cache` block

Directories the task keeps from one successful run to the next, such as a
module or build cache, and the key they are kept under.

```hcl
cache {
  key          = "go-${meta.repo}-${meta.deps}"
  restore_keys = ["go-${meta.repo}-"]
  paths        = ["/go/pkg/mod", "/root/.cache/go-build"]
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `key` | string | yes | - | What the directories are saved under. Interpolates `${meta.<key>}` |
| `restore_keys` | list(string) | no | `[]` | Key prefixes, tried in order when nothing is saved under `key` yet |
| `paths` | list(string) | yes | - | Absolute directories in the container to restore and save |

Here CI dispatches with `-meta deps=` set to a hash of `go.sum`, so a change
to the dependencies saves a new cache, and the first run after it starts from
the newest cache of the same repository.

**At each submission**, the server looks the key up in the
[cache bucket](configuration.md#cache-block):

| Under `key` | The run starts from | After it exits 0 |
|---|---|---|
| A cache is saved | That cache | Nothing is saved: a saved key is never written again |
| Nothing | The newest cache under the first restore key any cache is under, or empty directories when none is | The directories are saved under `key` |

- **Mounts:** each path is mounted writable at that path, owned by the
  container's root user, over whatever the image has there. A path the
  restored cache does not hold starts empty. The mounts stay writable with the
  agent's `-read-only-root`.
- **Saving:** only a run that exits 0 saves. A failed, cancelled or timed-out
  run saves nothing. The save starts when the server releases the run, after
  its output is captured, and does not hold up the next task.
- **New keys:** since a saved key never changes, put whatever should start a
  fresh cache in the key, such as a lockfile hash. Two runs that start before
  either has saved both save, and the later upload is the one kept.
- **Namespaces:** keys are per namespace. A restore key matches only caches
  saved in the job's own namespace.
- **Lifetime:** a cache is deleted once it is older than the server's
  `max_age`, 7 days by default, and the key can then be saved again
  ([Garbage collection](background-services.md#garbage-collection)).
- **Timeout:** a run's restore and save URLs are signed to last the task's
  `timeout` plus an hour, at most 7 days, S3's limit; with no timeout, 7 days.
  A run that outlasts them saves nothing.
- **Keys and paths are not secret:** both appear in the agent's log and in
  the bucket's object names.

**Where it applies:** only on a provider with `provider.caches`, the
`containerd` pool. Elsewhere, and on a server with no `cache` block, the task
runs without it, with the paths as the image has them. A cache never narrows
placement; a job that must have it says so in `routing`:

```hcl
constraint {
  attribute = "provider.caches"
  operator  = "="
  value     = "true"
}
```

**Failures** never fail the run:

| What fails | The run |
|---|---|
| The bucket, when the server looks the key up | Runs without its cache, and the server logs `cache unavailable, the task runs without it` |
| The download or unpacking of the restored cache | Starts with empty directories, and the agent logs `restoring cache failed, the workload starts without it` |
| The upload | Is unaffected; the agent logs `saving cache failed`, and the next run restores from a restore key |

See [Logging](logging.md#messages) for the fields each message carries.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Empty cache key in "<job>" task "<task>"` | `key = ""` |
| `Empty cache restore key in "<job>" task "<task>"` | An empty string in `restore_keys`, which would match every cache in the namespace |
| `Cache without paths in "<job>" task "<task>"` | `paths = []` |
| `Invalid cache path in "<job>" task "<task>"` | A path that is relative, not clean (`/go/`, `/go/../mod`), or `/` |
| `Overlapping cache paths in "<job>" task "<task>"` | A path given twice, or one inside another. Keep only the outer one |
| `Cache on a service in "<job>" task "<task>"` | A `cache` block in a service job's task, whose instances are stopped rather than exiting 0, so it would never be saved |
| `Missing required argument` | No `key` or no `paths` |

### `resources` block

What the task requires, in platform-neutral units.

```hcl
resources {
  cpu    = 2000  # millicores; 1000 is one vCPU
  memory = 4096  # MiB
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `cpu` | integer | no | provider default | Millicores; `1000` is one vCPU |
| `memory` | integer | no | provider default | MiB |

**Admission:** a value above the provider's `provider.max_cpu` or
`provider.max_memory` is rejected with `resources-exceeded`. An omitted value
is checked at the provider's default size where it publishes one (agent nodes
size it at 1000 millicores / 1024 MiB, Cloud Run and Code Engine at 1000
millicores / 2048 MiB), and passes any provider that publishes none.

**Quota:** the declared values (0 when omitted) are what the task charges
against CPU- and memory-metered pools. See [quotas](quotas.md). A service's
instance time is charged at the same values
([Quotas: Services](quotas.md#services)).

**Per provider:**

| Provider | Omitted `cpu` | Omitted `memory` | How values are applied |
|---|---|---|---|
| Cloud Run | 1000 | 2048 | CPU rounded up to whole vCPUs (minimum 1); memory in MiB. Limits 8000 millicores, 32768 MiB |
| `containerd`, `firecracker` | 1000 | 1024 | Passed to the agent as the workload's cgroup limits, and for a microVM its vCPUs and memory. Limit is the largest node's capacity |
| Lambda | - | - | Not applied; the function's own configuration decides. Limits 6000 millicores, 10240 MiB |
| OCI Functions | - | - | Not applied; the function's own configuration decides. Limit 3072 MiB; no CPU limit, as Oracle publishes none |

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Invalid CPU request in "<job>" task "<task>"` | `cpu` zero or negative. Omit it to state no requirement |
| `Invalid memory request in "<job>" task "<task>"` | `memory` zero or negative |
| `Unsuitable value type` (`value must be a whole number`) | Fractional value, e.g. `cpu = 1.5` |

### `timeout`

The task's maximum runtime, as a [duration](#durations).

```hcl
timeout = "15m"
```

- **Admission:** a timeout above the provider's `provider.max_duration` is
  rejected with `duration-exceeded`. With no timeout, the check is skipped.
- **Quota:** the timeout is the duration charged to duration-metered pools at
  reservation, and at settlement for a run that never answered
  ([Settlement](quotas.md#settlement)). A task with no timeout does not charge
  them.
- **Service:** a service's task cannot set one, since it answers requests
  until the job is stopped: `Timeout on a service in "<job>" task "<task>"`.

| Provider | Omitted | Limit |
|---|---|---|
| Cloud Run | 24h | 24h |
| `containerd`, `firecracker` | No timeout; the agent never stops the workload | none |
| Lambda | Not applied; the function's configured timeout decides | 15m |
| OCI Functions | Not applied; the function's configured timeout decides | 5m |

**Validation:**

| Diagnostic | Detail |
|---|---|
| `Invalid timeout in "<job>" task "<task>"` | `Timeout "15 minutes" is not a duration. Write one as 15m, 90s, or 1h30m.` |
| `Invalid timeout in "<job>" task "<task>"` | `Timeout "-5m" is negative. Write a duration from now, as 15m, 90s, or 1h30m.` |
| `Invalid timeout in "<job>" task "<task>"` | `A timeout of zero bounds nothing. Give the task a duration, or omit the attribute to leave it unbounded.` |

### `network` block

Connectivity the task requires.

```hcl
network {
  internet = true
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `internet` | bool | no | unset | `true` requires outbound internet |
| `private` | bool | no | unset | `true` requires private network access. On an agent node it is also what lets the workload reach the node and its private networks |

Only an explicit `true` is a requirement. `false` or omitted never rejects a
provider. A provider lacking a required capability is rejected with
`network-unsupported`.

What a task's workload reaches, by provider:

| Provider | `provider.internet` | `provider.private_network` | Without `private = true` | With `private = true` |
|---|---|---|---|---|
| Cloud Run, Cloud Build, Code Engine, Lambda | `true` | `false` | The internet | Rejected |
| OCI Functions | `true` | `false` | The internet, when the application's subnet routes to it | Rejected |
| `containerd` | `true` | `true` | The internet only: no private range, not the node, not another workload | Everything the node reaches, the node included, but not another workload |
| `firecracker` | `true` | `true` | The internet only, as for `containerd` | Everything the node's uplink reaches, and the node, but not another workload |

An agent started with `-host-network` runs containers on the node's own
network, so they reach everything the node does whether or not the task sets
`private`. The rules are in [containerd networking](containerd.md#networking)
and [Firecracker networking](firecracker.md#networking).

### `execution` block

The environment the task must run in.

```hcl
execution {
  architecture = "arm64"
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `architecture` | string | no | any | `amd64` or `arm64`. A provider not offering it is rejected with `arch-unsupported` |
| `privileged` | bool | no | - | Accepted and stored. No provider or admission check reads it |

Architectures offered: Cloud Run `amd64`; Lambda and OCI Functions `amd64`,
`arm64`; a `containerd` provider each connected node's own; a `firecracker`
provider `amd64`, as vagabond-firecracker runs only there.

**Validation:** `Unknown architecture in "<job>" task "<task>"`
(`Architecture "x86_64" is not one Vagabond schedules against. Valid architectures are amd64, arm64.`).

### `retry` block

What to do when an execution gets no answer.

```hcl
retry {
  attempts = 3     # total submissions, including the first
  reroute  = true  # allow trying the next ranked provider

  backoff {
    initial = "5s"
    max     = "30s"
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `attempts` | integer | no | `1` | Total submissions, including the first. `0` means `1` |
| `reroute` | bool | no | `false` | Allow later attempts on the next provider in the ranking |
| `backoff` | block | no | - | Delay between attempts |

**Semantics:**

- Without `reroute = true` the task gets exactly one submission, to the
  top-ranked provider, whatever `attempts` says.
- With `reroute = true`, attempts walk down the ranking. Each admitted provider
  is tried at most once, so the number of admitted providers caps the attempts.
- Only an infrastructure failure (the provider gave no verdict) moves to the
  next provider. A task that ran and exited non-zero is a result and is never
  retried. An internal failure is not retried either.
- A provider whose quota reservation is refused at dispatch is passed over
  without spending an attempt.
- When every attempt fails the dispatch ends `unanswered` and `job run` exits
  `2`.

See [dispatch](dispatch.md) for execution records and failure classes.

**Validation:** `Invalid retry attempts in "<job>" task "<task>"` when
`attempts` is negative. A service's task cannot have the block, since it has
no run to retry: `Retry on a service in "<job>" task "<task>"`. A request to a
service that fails before any response, and has no body, goes to the next
provider on its own ([`service` block](#service-block)).

#### `backoff` block

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `initial` | duration | no | `5s` | Wait before the second attempt |
| `max` | duration | no | `30s` | Ceiling on the wait |

The wait before attempt *n* (the first attempt is 0 and never waits) is
`initial * 2^(n-1)`, capped at `max`. With the defaults: 5s, 10s, 20s, 30s,
30s. `0s` falls back to the default, but a `max` of `0s` beside a non-zero
`initial` fails validation as below `initial`. Every wait is capped, the first
included: with `max` omitted, an `initial` above 30s waits 30s each time.

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Invalid backoff initial in "<job>" task "<task>"` / `Invalid backoff max ...` | Not a duration |
| `Invalid backoff in "<job>" task "<task>"` | `max` below `initial` |

### `service` block

How a service job's task answers requests. Only the one task of a job with
`type = "service"` takes it. The task is deployed to every provider that
admits it, and the [proxy](configuration.md#proxy-block) in `vagabond server`
sends each request at one of the service's hostnames to a provider hosting a
ready deployment, the best ranked first. Running a service end to end:
[Services](services.md).

```hcl
task "web" {
  driver = "container"

  config {
    image = "registry.example.com/thumbnailer:v3"
  }

  service {
    port          = 8080                     # required; the port the image listens on
    concurrency   = 50                       # default 80
    max_instances = 3                        # default 1
    access        = "public"                 # default "token"
    hostnames     = ["thumbs.example.com"]   # beside <job>.<namespace>.<domain>

    check {
      path = "/healthz"                      # answered below 400 before it takes requests
    }
  }
}
```

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `port` | integer | yes | - | TCP port the image listens on, 1 to 65535 |
| `concurrency` | integer | no | `80` | Requests one instance takes at once. A request that finds every instance at this many starts another, up to `max_instances` |
| `max_instances` | integer | no | `1` | The most instances one provider runs at once. At the limit, a request goes to the instance with the fewest in flight, past its `concurrency` |
| `access` | string | no | `token` | Who may call the service: `token` or `public`. See below |
| `hostnames` | list(string) | no | `[]` | Hostnames the proxy answers at for this service, beside `<job>.<namespace>.<domain>` |
| `check` | block | no | none | What an instance answers before it takes requests. See below |

`check` block:

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `path` | string | yes | - | Path the check sends a GET to, starting with `/` |

**Instances:** on a `containerd` or `firecracker` provider a deployment runs
nothing until a request arrives. A request that finds no instance with room
starts one, on a node chosen as for a run, sized by the task's
[`resources`](#resources-block). Its agent stops it once it has gone the
provider's [`idle`](configuration.md#containerd-and-firecracker-providers)
time, 5 minutes by default, without a request.

**Hostnames:**

- With a `domain` in the server's [`proxy` block](configuration.md#proxy-block),
  every service answers at `<job>.<namespace>.<domain>`: the job above in
  namespace `default` under `svc.example.com` answers at
  `thumbnailer.default.svc.example.com`. Without a domain a service answers
  only at its `hostnames`.
- A request's `Host` is matched in lower case, without its port or a trailing
  dot.
- Two services claiming one hostname is not an error. The first by namespace,
  then job name, answers there, and the other gets nothing at that name.
- A request for a hostname no service answers at is answered 404,
  `No service answers at <host>.`

**Access:**

| `access` | The proxy takes a request |
|---|---|
| `token` | Carrying, in `X-Vagabond-Token`, an API token with `read` on the service's namespace, or a management token ([`token` block](configuration.md#token-block)). No token, or one the server does not hold, is answered 401; a token without `read` there, 403 |
| `public` | From anyone who reaches the proxy |

- `X-Vagabond-Token` is removed before a request reaches the service, a public
  one's included. `Authorization` passes through untouched for the service's
  own use, and the proxy reads no token from it.
- A server with no `token` blocks holds no token, so a `token` service
  answers every request 401.

**Readiness:** a new instance takes requests once it passes its check, tried
every 250 ms from its start:

| `check` | Passes when |
|---|---|
| Set | A GET of `path` is answered with a status below 400 |
| Omitted | The port accepts a TCP connection |

A start fails when no node has room for the instance, or the instance exits
before it passes, or it has not passed within 2 minutes, in which case it is
stopped. The requests waiting for it go to a running instance of the same
deployment if there is one. Otherwise the provider has failed to answer them:
a request without a body goes to the next provider, and one with a body is
answered 502.

**Admission:** the task is admitted as a batch task is, with two
differences. A provider that hosts no services is rejected with
`service-unsupported`. The quota check charges one
[block](quotas.md#blocks) of the service's usage, a minute of instance time
for each of `max_instances` and `concurrency * max_instances` requests; a
provider without room for one is rejected `quota-exhausted` but still
deployed to, and takes requests once its pools have room
([Scheduling: Services](scheduling.md#services)).

**Validation:**

| Diagnostic | Cause |
|---|---|
| `Too many tasks in service "<job>"` | More than one `task` |
| `Periodic service "<job>"` | A `periodic` block |
| `Parameterized service "<job>"` | A `parameterized` block |
| `Missing service block in "<job>" task "<task>"` | A service's task without a `service` block |
| `Service block in a batch job in "<job>" task "<task>"` | A `service` block in a job whose `type` is `batch` or unset |
| `Unsupported service driver in "<job>" task "<task>"` | A driver other than `container` |
| `Timeout on a service in "<job>" task "<task>"` | `timeout` set |
| `Retry on a service in "<job>" task "<task>"` | A `retry` block |
| `Missing required argument` | No `port`, or a `check` block without `path` |
| `Invalid service port in "<job>" task "<task>"` | `port` outside 1 to 65535 |
| `Invalid service concurrency in "<job>" task "<task>"` | `concurrency` zero or negative |
| `Invalid service max_instances in "<job>" task "<task>"` | `max_instances` zero or negative |
| `Unknown service access in "<job>" task "<task>"` | `access` other than `token` or `public` |
| `Invalid service check in "<job>" task "<task>"` | `path` not starting with `/` |
| `Invalid service hostname in "<job>" task "<task>"` | Not a lowercase DNS name: dot-separated labels of `a-z`, `0-9` and inner `-`, at most 63 characters each and 253 in all, with no trailing dot |
| `Duplicate service hostname in "<job>" task "<task>"` | One name listed twice |

A complete service job: `examples/web-service.vagabond.hcl`.

## JSON form

[`vagabond job validate -json`](cli.md#job-validate) prints a job as it
loaded, as JSON:

- Keys are the job file's own names. A block the file can repeat is a list
  under its singular name: `task`, `template`, `constraint`, `affinity`, and
  `meta` inside `parameterized`.
- Values are evaluated: `${meta.<key>}` is filled in everywhere, and `config`
  and `env` hold values, not expressions. A `config` value keeps its type:
  string, number, bool, list, object or `null`.
- `meta` is the metadata every task sees: the job's `meta` block with what was
  supplied laid over it.
- Secret metadata is included, in `meta` and wherever it was interpolated.
  `secret` in `parameterized.meta` marks which keys are secret.
- A run's [payload](#payload) is not included; `parameterized.payload` is
  only the setting.
- An attribute the file leaves out is left out. Defaults are not filled in.
- Tasks are listed in file order, the order they run in.

It is the form [job plugins](job-plugins.md) are sent a job in, and the form
the paths of their JSON patches name.

For this file, `build.vagabond.hcl`:

```hcl
job "build" {
  meta {
    team = "ci"
  }

  parameterized {
    meta "token" {
      secret = true
    }
  }

  task "compile" {
    driver = "container"

    config {
      image = "golang:1.27"
      args  = ["build", "-ldflags", "-X main.team=${meta.team}"]
    }

    env {
      TOKEN = "${meta.token}"
    }

    resources {
      cpu    = 2000
      memory = 4096
    }
  }
}
```

```shell
$ vagabond job validate -json -meta token=s3cret build.vagabond.hcl
{
  "name": "build",
  "parameterized": {
    "meta": [
      {
        "name": "token",
        "secret": true
      }
    ]
  },
  "meta": {
    "team": "ci",
    "token": "s3cret"
  },
  "task": [
    {
      "name": "compile",
      "driver": "container",
      "resources": {
        "cpu": 2000,
        "memory": 4096
      },
      "config": {
        "args": [
          "build",
          "-ldflags",
          "-X main.team=ci"
        ],
        "image": "golang:1.27"
      },
      "env": {
        "TOKEN": "s3cret"
      }
    }
  ]
}
```

## Durations

Go duration strings: a sequence of numbers with units `ns`, `us`, `ms`, `s`,
`m`, `h`, e.g. `90s`, `15m`, `1h30m`. Days are not a unit. Negative durations
are rejected. Durations are parsed during validation, not decoding, so an
invalid one is reported by name rather than line.

## Diagnostics

Two kinds of diagnostic are reported. Every diagnostic of one kind is reported
in a single run:

- **Decode errors** (syntax, unknown or missing attributes, wrong types,
  metadata references) carry a file, line and source excerpt, as HCL renders
  them.
- **Validation rules** run only when the file decoded cleanly. They have no
  source position and name the job and task instead, and a template its
  number:

  ```text
  Unknown driver in "build" task "test"
    Driver "docker" is not an execution contract Vagabond implements. Valid drivers are container, function, worker.
  Invalid timeout in "build" task "test"
    Timeout "15 minutes" is not a duration. Write one as 15m, 90s, or 1h30m.
  ```

Validation is provider-independent. Whether a provider can run the job
(driver, architecture, limits, quota, constraints) is decided at admission and
shown by [`job plan`](cli.md#job-plan) with a [reason code](scheduling.md#reason-codes)
per rejected provider.

## Complete example

```hcl
job "go-test" {
  namespace = "ci"
  type      = "batch"

  meta {
    project = "example"
  }

  parameterized {
    meta "version" {}
    meta "race" { optional = true }
  }

  routing {
    providers    = ["gcp-cloud-run", "homelab"]
    max_cost_usd = 0

    # Must offer amd64.
    constraint {
      attribute = "provider.architecture"
      operator  = "set_contains"
      value     = "amd64"
    }

    # Prefer providers with over half their free allowance left.
    affinity {
      attribute = "provider.free_quota_percent"
      operator  = ">"
      value     = "50"
      weight    = 75
    }

    # Prefer the operator's us-central1 providers.
    affinity {
      attribute = "provider.meta.region"
      operator  = "="
      value     = "us-central1"
      weight    = 25
    }
  }

  task "test" {
    driver            = "container"
    working_directory = "/src"
    timeout           = "20m"

    config {
      image   = "golang:1.27"
      command = "sh"
      args = [
        "-c",
        "git clone --depth 1 --branch \"$VAGABOND_META_VERSION\" https://git.example.com/example/service.git /src && go test ./...",
      ]
    }

    env {
      CI          = "true"
      CGO_ENABLED = "0"
    }

    resources {
      cpu    = 2000
      memory = 4096
    }

    network {
      internet = true
    }

    execution {
      architecture = "amd64"
    }

    retry {
      attempts = 2
      reroute  = true

      backoff {
        initial = "10s"
        max     = "1m"
      }
    }
  }
}
```

```bash
vagabond job validate -meta version=v1.4.2 go-test.vagabond.hcl
vagabond job run -meta version=v1.4.2 go-test.vagabond.hcl
```
