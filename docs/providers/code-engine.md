---
title: "IBM Code Engine Jobs"
linkTitle: "Code Engine Jobs"
seoTitle: "IBM Code Engine Jobs Provider"
description: "The code-engine provider: configuration, credentials and IAM, task translation and sizing, API calls, failure classification, quota pools and limits."
weight: 615
---

The `code-engine` provider runs `container` tasks as IBM Code Engine job runs.
Each execution creates one job run with the image and settings inline, reads
the status from the v2 API and the exit code and output from the run's pod
through the project's Kubernetes API, then deletes the run.

| | |
|---|---|
| Provider type | `code-engine` |
| Package | `internal/providers/ibm` |
| Drivers | `container` |
| Execution family | asynchronous: `Submit` returns `accepted`, dispatch polls `Status` |
| Optional interfaces | `LogCapturer`, `Releaser`, `Recredentialer` |
| APIs | Code Engine API v2 and v1 (`api.<region>.codeengine.cloud.ibm.com`), the project's Kubernetes API (`proxy.<region>.codeengine.cloud.ibm.com`), IAM (`iam.cloud.ibm.com`) |

The plugin calls every API over plain HTTPS with an OAuth2 client. It does not
use IBM's generated SDK.

## Configuration

```hcl
provider "ibm-code-engine" {
  type = "code-engine"

  config {
    # Region the project lives in. Every call goes to this region's hosts.
    region = "us-east"

    # The project's ID, a UUID.
    project_id = "9d90b2a8-8b5d-4ed9-be66-9cae546ee5ca"

    # Optional: a registry secret already in the project, for private images.
    # image_secret = "ghcr"
  }

  # An IAM API key. Any one of file, env or exec.
  credentials {
    exec = ["vault", "kv", "get", "-field=api_key", "secret/vagabond/code-engine"]
  }

  # 80% of the free tier: 100,000 vCPU-seconds and 200,000 GB-seconds, which is
  # 186,264 in gb_seconds, since Vagabond counts GiB and IBM bills decimal GB.
  pool "cpu" {
    meter  = "cpu_seconds"
    limit  = 80000
    period = "monthly"
  }

  pool "memory" {
    meter  = "gb_seconds"
    limit  = 149011
    period = "monthly"
  }
}
```

The `provider`, `credentials` and `pool` block syntax is common to every
provider and is documented in [Configuration](../configuration.md). This page
covers the `config` block and the provider's behaviour.

### `config` block

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `region` | string | yes | none | Code Engine region, e.g. `us-east`. Builds the API and Kubernetes hosts |
| `project_id` | string | yes | none | The project's ID, a UUID. Used in every v2 URL and the kubeconfig call |
| `image_secret` | string | no | none | Name of a registry secret already in the project, sent as `image_secret` on every run |

**Validation**, at startup, reported against the configuration file:

| Condition | Diagnostic |
|---|---|
| No `config` block | `Missing provider configuration`: "Provider "ibm-code-engine" is a code-engine provider and declares no config block. It needs region and project_id." |
| An attribute absent | HCL's missing-attribute diagnostic, against the block |
| An unknown attribute | HCL's unsupported-argument diagnostic, against the line |
| An attribute set to `""` or whitespace | `Empty provider setting`: "Provider "ibm-code-engine" sets region to an empty string." |
| `project_id` not a UUID | `Invalid project_id` |
| `region` not one of `au-syd`, `br-sao`, `ca-tor`, `eu-de`, `eu-gb`, `jp-osa`, `jp-tok`, `us-east`, `us-south` | `Unknown Code Engine region`, a **warning**: the server starts, so a region IBM adds later still works |
| Credential empty | `Unusable credential`: "Provider "ibm-code-engine": no credential supplied." |
| The credentials source cannot be read | `Cannot resolve credentials`: "Provider "ibm-code-engine": ..." |

The errors stop `vagabond server` from starting. Nothing is checked against IBM
at startup.

> [!WARNING]
> Code Engine answers `403 forbidden` for a project called in the wrong region,
> the same answer as a missing permission. Every 403 from this provider names
> the region and project it called.

## Credentials

The credential is an IAM API key, ideally a service ID's. The `credentials`
block may supply it from a file, an environment variable or a command; see
[Configuration](../configuration.md#credentials-block). Surrounding whitespace,
such as a trailing newline from `vault kv get`, is trimmed.

- The key is exchanged at `https://iam.cloud.ibm.com/identity/token` with the
  `urn:ibm:params:oauth:grant-type:apikey` grant for an access token, which
  lasts an hour. A token is replaced a minute before it expires.
- The same token authenticates the v2 API and the Kubernetes API.
- The kubeconfig call, made once per provider, also takes a delegated refresh
  token from the same exchange with `response_type=delegated_refresh_token` and
  `receiver_client_ids=ce`.
- No call is made at startup. A key IAM refuses fails at its first use.
- **A refused key is resolved again.** IAM answering 400 (an unknown key), 401
  or 403 is classified `internal` wrapping `ErrUnauthorized`, so a call made by
  dispatch resolves the `credentials` block again, at most once a minute, and is
  made once more. A rotated key takes effect without a restart.
- A Code Engine API call answered 401 or 403 is treated the same way.

## IAM

One identity: the one the API key belongs to. The workload itself runs with no
identity in the project; see `run_service_account` below.

| Role | Scope | Covers |
|---|---|---|
| `Writer` (service role) | the Code Engine project | Creating, reading and deleting job runs; the kubeconfig call; listing pods and reading their logs |

No platform role is needed. `Manager` additionally allows changing the
project's own configuration and is not needed.

The calls the plugin makes:

| Call | Used by |
|---|---|
| `POST https://iam.cloud.ibm.com/identity/token` | every token, and the one delegated refresh token |
| `POST /v2/projects/{p}/job_runs` | `Submit` |
| `GET /v2/projects/{p}/job_runs/{run}` | `Status`, `Result` |
| `DELETE /v2/projects/{p}/job_runs/{run}` | `Cancel`, `Release` |
| `GET /api/v1/project/{p}/config` | the first pod lookup, for the namespace |
| `GET /api/v1/namespaces/{ns}/pods?labelSelector=codeengine.cloud.ibm.com/job-run={run}` | `Result`, `CaptureLogs` |
| `GET .../pods/{pod}/log?container=user-container&follow=true` | `CaptureLogs`, while the run goes |
| `GET .../pods/{pod}/log?container=user-container` | `CaptureLogs`, once the run is over, when the follow did not see the container exit |

Every v2 call carries `version=2026-09-04`.

## Capabilities

Returned from constants on every refresh. No API call is made, so a
`code-engine` provider never becomes `provider-unhealthy` from a refresh.

| Attribute | Value | Field |
|---|---|---|
| `provider.drivers` | `container` | `Drivers` |
| `provider.architecture` | `amd64` | `Architectures` |
| `provider.max_cpu` | `12000` (12 vCPU) | `MaxResources.CPU` |
| `provider.max_memory` | `45776` (48 GB) | `MaxResources.Memory` |
| `provider.max_duration` | `24h0m0s` | `MaxDuration` |
| `provider.internet` | `true` | `Features`, `FeatureInternetEgress` |
| `provider.private_network` | `false` | `Features`, `FeaturePrivateNetwork` |
| `provider.arbitrary_images` | `true` | `Features`, `FeatureArbitraryImages` |
| `provider.vault` | `true` when the provider block sets `vault = true` | `Features`, `FeatureVault` |
| `provider.files` | `false` | `Features`, `FeatureFiles` |
| `provider.estimated_cost` | `0` | `EstimatedCost` |

Admission rejects a task above these limits before anything is submitted, with
the reason codes in [Scheduling](../scheduling.md#reason-codes).

## Task translation

```hcl
task "test" {
  driver  = "container"
  timeout = "20m"

  config {
    image   = "golang:1.27"
    command = "sh"
    args    = ["-c", "go test ./..."]
  }

  env {
    GOFLAGS = "-mod=mod"
  }

  resources {
    cpu    = 1000
    memory = 3814
  }
}
```

### Driver `config` keys

| Key | Type | Required | Maps to |
|---|---|---|---|
| `image` | string | yes | `image_reference` |
| `command` | string | no | `run_commands`, as a one-element list |
| `args` | list of strings | no | `run_arguments` |

The same keys as [Cloud Run](cloud-run.md#driver-config-keys), read the same
way: other keys are ignored, a value of the wrong type is ignored as if absent,
and values are evaluated against the job's variables. `command` replaces the
image's entrypoint. `command` and `args` are escaped, and carried when they
hold a line break; see [Command line](#command-line).

### Job run fields

| Vagabond | Code Engine job run | Notes |
|---|---|---|
| none | `name` | `vagabond-<execution id>`, 45 characters, inside Code Engine's 53 |
| `config.image` | `image_reference` | |
| `image_secret` | `image_secret` | From provider config; omitted when unset |
| `resources.cpu` and `resources.memory` | `scale_cpu_limit`, `scale_memory_limit` | Rounded **up** to a valid size; see below |
| The size | `scale_ephemeral_storage_limit` | The size's memory, at least `0.4G`; see below |
| `timeout` | `scale_max_execution_time` | Whole seconds, rounded **up**, at least 1 |
| `env` block, `meta` and rendered templates | `run_env_variables` | Each `type: literal`, escaped, sorted by name, then any carried variables |
| none | `run_mode` | Always `task` |
| none | `scale_array_spec` | Always `"0"`: one instance |
| none | `scale_retry_limit` | Always `0`, always sent |
| none | `run_service_account` | Always `none` |

**Defaults** when the task does not state a value:

| Field | Default |
|---|---|
| `resources.cpu` | `1000` millicores (1 vCPU) |
| `resources.memory` | `2048` MiB, which runs at 4G |
| `timeout` | `24h` (`86400`) |

**Retries:** `scale_retry_limit` is always `0`. Code Engine's default of 3
would run a failing task up to four times and bill each run while the ledger
records one execution. The field is sent even though it is zero, since an absent
one means the default.

**Service account:** Code Engine's default gives the workload's pod an identity
that can call Code Engine's own API in the project. `none` gives it nothing, as
Cloud Run's runtime service account holds nothing.

**Environment:** the task's `env` block plus one `VAGABOND_META_<KEY>` variable
per job `meta` key, and what its
[templates](../job-specification.md#template-block) rendered, exactly as on
[Cloud Run](cloud-run.md#job-spec-fields). One that fails to evaluate fails
the submission as `internal`.

**Secrets:** a rendered Vault secret is a literal value in the job run's
`run_env_variables`, readable through the Code Engine API until `Release`, or
a cancel, deletes the run ([Cleanup](#cleanup)). IBM's documentation says the
`requestData` of Code Engine's activity tracking events includes the request
body, so an event for the request that created the run may hold it as well.
Set `vault = true` on the provider only
where that is acceptable ([Configuration](../configuration.md#vault-secrets)).

**Not translated:** `source`, `working_directory`, `network` and `execution`
blocks are not sent. `network` and `execution.architecture` are enforced by
admission against the capabilities above. A job run has no working directory
setting, so a task's command starts in the image's.

### Command line

Code Engine runs a job run as a Kubernetes pod, which changes two things before
the container starts:

- **Line breaks:** a `run_commands` or `run_arguments` item holding a newline is
  refused with `400 field_invalid ... REGEXP`. Env values may hold one.
- **Expansion:** in a command, an argument or an env value, `$(NAME)` becomes
  the value of `NAME` when the spec sets it, and `$$` becomes `$`.

The translation undoes both, so the container receives what the task wrote:

| Task value | Sent as |
|---|---|
| `command` or `args` item on one line | The item with every `$` doubled |
| `command` holding `\n` or `\r` | `$(VAGABOND_COMMAND)`, with the value in a literal variable of that name |
| `args` item `<i>` holding `\n` or `\r` | `$(VAGABOND_ARG_<i>)`, counting from 0, likewise |
| Env value: `env`, `meta`, carried | The value with every `$` doubled |

```hcl
config {
  image   = "alpine:3.20"
  command = "sh"
  args    = ["-ec", "go vet ./...\necho \"vetted $PWD\""]
}
```

is sent as:

```json
"run_commands": ["sh"],
"run_arguments": ["-ec", "$(VAGABOND_ARG_1)"],
"run_env_variables": [
  {"type": "literal", "name": "VAGABOND_ARG_1", "value": "go vet ./...\necho \"vetted $$PWD\""}
]
```

- The carried variables are visible to the workload in its environment.
- A task whose `env` sets a carried name, while that item is carried, fails as
  `internal`. When the item is on one line, the name is the task's own.

### Sizes

Code Engine runs only fixed vCPU and memory pairs, and its `G` is decimal
(10^9 bytes): `0.25G` reaches the pod as a `250M` limit, and `Gi` is rejected.
A task gets the first pair, in order of CPU and then memory, with at least its
declared CPU and at least its declared memory in bytes (MiB times 2^20 against
G times 10^9).

| vCPU | Memory options |
|---|---|
| 0.125 | 0.25G, 0.5G, 1G |
| 0.25 | 0.5G, 1G, 2G |
| 0.5 | 1G, 2G, 4G |
| 1 | 2G, 4G, 8G |
| 2 | 4G, 8G, 16G |
| 4 | 8G, 16G, 32G |
| 6 | 12G, 24G, 48G |
| 8 | 16G, 32G |
| 10 | 20G, 40G |
| 12 | 24G, 48G |

| Declared | Runs at |
|---|---|
| nothing | 1 vCPU, 4G |
| `cpu = 100`, `memory = 128` | 0.125, 0.25G |
| `cpu = 1000`, `memory = 3814` | 1, 4G |
| `cpu = 1000`, `memory = 4096` | 1, 8G (4096 MiB is 4.29 GB) |
| `cpu = 250`, `memory = 8192` | 2, 16G (no smaller CPU offers 8.59 GB) |
| `cpu = 1500`, `memory = 1024` | 2, 4G |

Each G size in MiB, rounded down so a task declaring it lands on that size:

| G | MiB | G | MiB |
|---|---|---|---|
| 0.25G | 238 | 12G | 11444 |
| 0.5G | 476 | 16G | 15258 |
| 1G | 953 | 20G | 19073 |
| 2G | 1907 | 24G | 22888 |
| 4G | 3814 | 32G | 30517 |
| 8G | 7629 | 40G | 38146 |
| | | 48G | 45776 |

A task above 12 vCPU or 48G fails as `internal` before any call; admission
rejects it first through the capabilities.

**Disk:** a run's ephemeral storage is separate from its memory, and Code
Engine caps it at the larger of `0.4G` and the size's memory. Without
`scale_ephemeral_storage_limit` a run gets `0.4G`, which a Go build's module and
build caches fill in seconds. The pod is then evicted and the container killed
with exit 137. Code Engine bills vCPU and memory, not disk, so every run is
sent the most its size allows: `4G` at 2 vCPU / 4G, `0.4G` at 0.125 / 0.25G.
A task needing more disk declares more memory.

## Operations

| Method | API calls | Returns |
|---|---|---|
| `Submit` | `POST .../job_runs` | `ProviderID` = run name, state `accepted` |
| `Status` | `GET .../job_runs/{run}` | State from the run's `status`; `StartedAt`, `EndedAt` from the run's `start_time`, `completion_time` |
| `Result` | `GET .../job_runs/{run}`, then the pod lookup | Exit code, reason, duration |
| `CaptureLogs` | the pod lookup until the container starts, the followed log, and the whole log when needed | Writes the output into the log as the container prints it; `nil` once the run is over and the log holds all of it |
| `Cancel` | `DELETE .../job_runs/{run}` | `nil`, also when the run is already gone (404) |
| `Release` | `DELETE .../job_runs/{run}` | Same call as `Cancel` |

**Stateless:** every call derives the run name from the execution ID. The
plugin keeps nothing between calls but the project's namespace, so a server
that restarts, or a different server that takes over the dispatch, can poll an
execution it did not submit.

**Idempotency:** the run name is the idempotency key. A second `Submit` with the
same ID answers `409 resource_already_exists`, which fails as `internal`
without starting a second run.

**Namespace:** the Kubernetes calls need the project's namespace, which the v2
API does not report. It is read from `current-context` in the kubeconfig
(`GET /api/v1/project/{p}/config`, JSON) on the first pod lookup and kept for
the provider's lifetime. A failed read is not kept.

### State mapping

| Run `status` | Vagabond state |
|---|---|
| `pending` | `accepted`, including a run Code Engine holds back while the project is over its limits |
| `running` | `running` |
| `completed` | `succeeded` |
| `failed` | `failed` |
| anything else | an `internal` error naming the status |

`Status` uses the run's own times rather than its instance's. The instance
finishes a few seconds before the run reports `completed` or `failed`, and an
end time is not reported on a run still `running`.

| Lookup result | Error |
|---|---|
| Run does not exist (404) | `internal`, wraps `plugin.ErrUnknownExecution` |

### Exit code

Read from the pod: `status.containerStatuses[name=user-container].state.terminated.exitCode`.
The pod is found by its `codeengine.cloud.ibm.com/job-run` label; with retries
off there is one, named `<run>-0-0`, and if there are ever more the newest by
`creationTimestamp` is used.

When the pod is gone, the exit code comes from the run's own status: 0 for
`completed`, N from a `last_failure_reason` of `ContainerExitedCode<N>`, and
nil for any other reason, such as `OOMKilled` or `ExceededEphemeralStorage`.

`Result.Duration` is the instance's `finished_at` minus its `started_at`. An
evicted instance reports `finished_at` as `1970-01-01T00:00:00Z`, so when the
instance's times do not give a positive duration, the run's `completion_time`
minus its `start_time` is used, and zero when those fail too.

A pod lookup that fails fails `Result`, classified, so a transient outage is
not recorded as a missing exit code.

### Reason

`Result.Reason` is why the platform ended the task, first match wins:

| Source | Example |
|---|---|
| The pod's `status.reason` and `status.message`, set when the kubelet ended the pod | `Evicted: Pod ephemeral local storage usage exceeds the total limit of containers 400M.` |
| The task container's `state.terminated.reason` and `message` | `OOMKilled` |
| With the pod gone, the instance's `last_failure_reason` | `ExceededEphemeralStorage` |

`Completed`, `Error` and `ContainerExitedCode<N>` say no more than the exit code
and are not a reason. A run that exited on its own has none.

### Output

`CaptureLogs` copies the task container's log into the execution's log while
the run goes. The runner calls it from submission until the output is whole
([Dispatch](../dispatch.md#output)), and every client reads what it stores
([API](../api.md#read-execution-logs)).

stdout and stderr arrive interleaved in one log. Lines keep their order within
each stream, but not always across the two: a stderr line written just after a
stdout line can come first.

**While the run goes:**

- The pod lookup is polled every 2 seconds until `user-container` is running
  or has exited. The log cannot be opened before; asking answers 400.
- `GET .../pods/{pod}/log?container=user-container&follow=true` is copied
  into the log as bytes arrive. The log starts at the container's first line,
  so the bytes the execution's log already holds, from an earlier call or
  another server, are skipped.
- When the follow ends, the pod is looked up again. A container still running
  means the follow was cut, as a proxy cuts a quiet connection; the call
  returns `the log of job run <run> ended while its container runs`, and the
  runner opens another. A container that exited means the log was followed to
  its end, and nothing more is read.

**Once the run is over**, a log the follow did not see to the container's
exit is read whole and the bytes already held are skipped:

```text
GET /api/v1/namespaces/{ns}/pods/{pod}/log?container=user-container
```

| Case | Once the run is over |
|---|---|
| Container ran | Writes what the log lacks, nil |
| Container never started, as when its image cannot be pulled | Writes nothing, nil |
| Pod gone, so the log went with it | Infrastructure error; three of them leave the output marked truncated |
| Body cut before its end | Infrastructure error after writing what arrived |
| Pod lookup or log refused | Classified as for any call |

The pod and its log stay readable after the container exits, for at least five
minutes in testing, until the run is deleted.

## Cleanup

| Mechanism | When | Effect |
|---|---|---|
| `Release` | Last step of every execution, by its runner, after `Result`, the output capture and the settle; retried until it succeeds | Deletes the run and its pod |
| `Cancel` | When the execution's dispatch is cancelled, or after a `Submit` that failed as `infrastructure` | Deletes the run, stopping it |

**Cancel destroys the result.** Code Engine has no way to stop a run except
deleting it, and deleting it removes its pod, with the exit code and output.
`Result` after `Cancel` fails with `ErrUnknownExecution`, and a capture that
still needs the whole log finds the pod gone. The `Status` call that follows a
cancel also finds the run unknown, so a cancelled execution is charged for the
time Vagabond saw it running, and nothing if it never reached `running`. The
runner always reads `Result` and finishes the capture before `Release`. A run
cancelled before it ended keeps what was captured while it ran, marked
truncated when the follow had not reached the container's exit.

A project holds 100 job runs before old ones must be removed, so leftover runs
eventually stop new submissions. A run outlives its execution until its runner
reaches `Release`: while the execution is `lost`, which lasts until Code
Engine answers or 24 hours pass, or while its dispatch waits to be claimed
after its server died. Code Engine itself deletes completed runs after about a
week.

## Failure classification

Every error is a `*plugin.Error`. Dispatch reroutes `infrastructure` failures
within the task's retry budget and stops on `internal` ones; see
[Dispatch](../dispatch.md).

| Condition | Class | Reroutable | Notes |
|---|---|---|---|
| Connection, DNS or TLS failure, or error reading the response body | infrastructure | yes | |
| IAM refuses the key: 400, 401 or 403 | internal | no | Wraps `ErrUnauthorized`: on a dispatch call the key is resolved again and the call made once more |
| IAM answers any other failure status | as for any call | | |
| IAM answers 200 without a token | internal | no | |
| HTTP 408 or 429 | infrastructure | yes | |
| HTTP 5xx | infrastructure | yes | |
| Error code `quota_exceeded` or `requests_too_many`, whatever the status | infrastructure | yes | |
| HTTP 404 on the run | internal | no | Wraps `ErrUnknownExecution` |
| HTTP 404 on `Cancel` or `Release` | none | | Returns `nil` |
| HTTP 400, e.g. `field_invalid` or `spec_too_large` | internal | no | Code Engine's code and message are included |
| HTTP 401 or 403 | internal | no | Wraps `ErrUnauthorized`; the message names the region and project |
| HTTP 409, run name already exists | internal | no | |
| Response body is not the expected JSON | internal | no | |
| Run reports a status the plugin does not know | internal | no | |
| Kubeconfig names no namespace | internal | no | |
| Task names no `image`, `timeout` does not parse or is over 24h, resources above the largest size | internal | no | Raised before any call |
| Container exits non-zero | none | | An answer: state `failed`, `Result.ExitCode` set, not rerouted |
| The whole log with the pod gone, or a log body cut short | infrastructure | yes | The runner calls again; three failures after the run ended leave the output marked truncated; the execution is unaffected |
| A follow cut while the container runs | infrastructure | yes | The runner logs it and calls again |
| Followed log cannot be opened | as for any call | | The runner logs it and calls again |

Error messages are lifted from whichever shape the answer takes: the v2 API's
`errors` list, the v1 API's single `code` and `message`, or a Kubernetes
`Status`. Anything else is shown as its first 500 bytes.

## Quota

Code Engine bills job runs by vCPU-seconds and GB-seconds while an instance
runs, image pull included. Both map to Vagabond meters; quota behaviour is
described in [Quotas](../quotas.md).

| Code Engine quantity | Meter |
|---|---|
| vCPU-seconds | `cpu_seconds` |
| GB-seconds | `gb_seconds` |
| HTTP requests | not applicable to job runs |

**Charging:** the reservation is the task's declared `resources` over its
declared `timeout`. `Result` reports no bill, so settlement is the declared
`resources` over `Result.Duration`.

Charges use what the task **declared**, not the size it ran at:

- A task with no `resources` block is charged 0 on both meters, although it runs
  at 1 vCPU and 4G.
- A task declaring `memory = 2048` is charged 2 GiB-seconds per second, although
  it runs at 4G.
- A task with no `timeout` reserves 0 on both meters, so the pools cannot refuse
  it at admission.

Declare `cpu` as one of the vCPU steps and `memory` as one of the MiB values in
[Sizes](#sizes), and a `timeout` on every task, so the ledger matches the bill.

**Units:** Vagabond's `gb_seconds` meter counts GiB-seconds (1024 MiB), and
Code Engine bills decimal GB-seconds. One GB is 0.931 GiB, so a limit written
from IBM's figure is multiplied by 0.931.

### Free tier pools

Code Engine's monthly free allowance is 100,000 vCPU-seconds and 200,000
GB-seconds per account, which is 186,264 GiB-seconds. The example above sets
each pool to 80% of its allowance, leaving room for usage Vagabond does not
see. Vagabond ships no defaults.

> [!WARNING]
> Cloud prices and free tier quotas change. Check your provider's current
> pricing page before setting limits.

- Declare both pools. At these limits a task spends both at the same rate at
  1.86 GiB per vCPU, which is the 1 vCPU / 2G size declared as
  `memory = 1907`; with less memory per vCPU the `cpu_seconds` pool runs out
  first, with more the `gb_seconds` pool does.
- The allowance is per account and shared by every Code Engine app, job and
  build in it, across projects and regions. Two `provider` blocks against the
  same account are counted separately by Vagabond; split the limits between
  them.
- The free allowance needs a Pay-As-You-Go or Subscription account.
- Periods reset at 00:00 UTC on the first of the month.

## Limits and edge cases

- **Architecture:** `amd64` only; runs report `x86_64`. Multi-arch images run
  their `amd64` variant.
- **Region:** a project addressed through another region's hosts answers 403
  on every call. The message names the region and project called.
- **Fixed sizes:** a task runs at the smallest size holding what it declared,
  and is billed at that size.
- **Disk follows memory:** a run gets as much ephemeral storage as its size's
  memory, at least `0.4G`. Past that the pod is evicted, exit 137 with reason
  `Evicted: Pod ephemeral local storage usage exceeds ...`. More disk means
  declaring more memory; see [Sizes](#sizes).
- **Sub-second timeouts** are rounded up to whole seconds.
- **Spec size:** Code Engine refuses a job run spec over 10 KiB with
  `spec_too_large`, classified internal. A task's `env`, `meta` and `args`
  count toward it, each `$` twice once [escaped](#command-line).
- **Project limits:** a run Code Engine holds back while the project is over
  its instance or CPU limits reports `pending`, which is `accepted`, until it
  starts.
- **Private images:** need `image_secret`, naming a registry secret created in
  the project beforehand. Without it the run is created and then fails.
- **Exit code absent:** with the pod gone and a failure reason other than
  `ContainerExitedCode<N>`, the exit code is nil. Dispatch judges success from
  the state, so it fails as `failed`.
- **Deleted outside Vagabond:** a run deleted from the console or CLI while
  running reports `ErrUnknownExecution`, classified internal, on the next
  poll. The execution is `failed` at once, which stops the task, and charged
  for the time it was seen running
  ([Lost executions](../dispatch.md#lost-executions)).
- **Restart during an execution:** the run keeps going. The server that resumes
  the dispatch polls it by name, collects its result and releases it; see
  [Resuming](../dispatch.md#resuming).

## Testing against a real project

The unit tests run against an `httptest` server standing in for IAM, the v2 API
and the Kubernetes API. Three live tests are included and skip unless a key
is supplied:

```bash
VAGABOND_IBM_API_KEY=$(vault kv get -field=api_key secret/vagabond/code-engine) \
VAGABOND_IBM_PROJECT=$(vault kv get -field=project_id secret/vagabond/code-engine) \
VAGABOND_IBM_REGION=$(vault kv get -field=region secret/vagabond/code-engine) \
go test -run TestLive -v -timeout 10m ./internal/providers/ibm/
```

| Variable | Required | Default |
|---|---|---|
| `VAGABOND_IBM_API_KEY` | yes; the test skips when unset | none |
| `VAGABOND_IBM_PROJECT` | yes | none |
| `VAGABOND_IBM_REGION` | yes, since a wrong one answers 403 | none |

`TestLiveRoundTrip` runs `alpine:3.20` at 0.125 vCPU / 0.5G, writing one line
to stdout and one to stderr, sleeping 30 seconds and exiting 3. It captures the
output while the run is going, polls to completion for up to 6 minutes, and
asserts state `failed`, exit code 3, and both lines captured, the first before
the run ends, with the `$` in its args and env as written. It then releases the run, asserts the run is gone, and deletes it
again in a cleanup that runs even when an assertion fails.

`TestLiveMultiLine` runs a multi-line `sh -ec` script with a one-line argument
and an env value holding `$(UNSET)` and `$$`, and asserts that the output is
exactly the script's, `$` for `$`.

`TestLiveLongOutput` prints 20,000 lines and asserts that all of them come
back, past 64 KiB, in order.

The round trip is the one every container provider shares, in
`internal/plugin/plugintest`.
