---
title: "Google Cloud Run Jobs"
linkTitle: "Cloud Run Jobs"
seoTitle: "Google Cloud Run Jobs Provider"
description: "The cloud-run provider: configuration, credentials and IAM, task translation, API calls, failure classification, quota pools and limits."
weight: 610
---

The `cloud-run` provider runs `container` tasks as Google Cloud Run Jobs. Each
execution creates one Job, runs it once, reads the exit code from the Task
resource and the output from Cloud Logging, then deletes the Job.

| | |
|---|---|
| Provider type | `cloud-run` |
| Package | `internal/providers/gcp/cloudrun`, on the shared `internal/providers/gcp` |
| Drivers | `container` |
| Execution family | asynchronous: `Submit` returns `accepted`, dispatch polls `Status` |
| Optional interfaces | `LogCapturer`, `Releaser`, `Recredentialer` |
| APIs | Cloud Run Admin API v2 (`run.googleapis.com`), Cloud Logging API v2 (`logging.googleapis.com`) |

The plugin calls both APIs over plain HTTPS with an OAuth2 client. It does not
use Google's generated client libraries.

## Configuration

```hcl
provider "gcp-cloud-run" {
  type = "cloud-run"

  config {
    # GCP project ID that owns the jobs and the logs.
    project = "my-project"

    # Cloud Run region. Every job is created here.
    region = "us-central1"

    # Identity the container executes as. Not the identity Vagabond
    # authenticates with; see IAM below.
    runtime_service_account = "vagabond-run@my-project.iam.gserviceaccount.com"
  }

  # A service account key in JSON. Any one of file, env or exec.
  credentials {
    file = "/etc/vagabond/gcp-dispatcher.json"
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

The `provider`, `credentials` and `pool` block syntax is common to every
provider and is documented in [Configuration](../configuration.md). This page
covers the `config` block and the provider's behaviour.

### `config` block

| Name | Type | Required | Default | Description |
|---|---|---|---|---|
| `project` | string | yes | none | GCP project ID. Used in every Cloud Run URL and as the Cloud Logging resource name `projects/<project>` |
| `region` | string | yes | none | Cloud Run location, e.g. `us-central1` |
| `runtime_service_account` | string | yes | none | Email of the service account set as the job's `serviceAccount` |

**Validation**, at startup, reported against the configuration file:

| Condition | Diagnostic |
|---|---|
| No `config` block | `Missing provider configuration`: "Provider "gcp-cloud-run" is a cloud-run provider and declares no config block. It needs project, region and runtime_service_account." |
| An attribute absent | HCL's missing-attribute diagnostic, against the block |
| An unknown attribute | HCL's unsupported-argument diagnostic, against the line |
| An attribute set to `""` or whitespace | `Empty provider setting`: "Provider "gcp-cloud-run" sets region to an empty string." |
| Credential missing or unparseable | `Unusable credential`: "Provider "gcp-cloud-run": ..." |
| The credentials source cannot be read: missing file, unset variable, failing command | `Cannot resolve credentials`: "Provider "gcp-cloud-run": ..." |

Any of these stops `vagabond server` from starting. Nothing is checked
against Google at startup: a wrong project or region surfaces as an HTTP error
on the first dispatch.

## Credentials

The credential is a service account key in JSON, as downloaded from the IAM
console. The `credentials` block may supply it from a file, an environment
variable or a command; see
[Configuration](../configuration.md#credentials-block).

```hcl
credentials {
  exec = ["vault", "kv", "get", "-field=key", "secret/vagabond/gcp"]
}
```

- Parsed with `google.JWTConfigFromJSON` under the
  `https://www.googleapis.com/auth/cloud-platform` scope. Only service account
  keys are accepted. External-account (workload identity federation)
  configurations, which can name an executable to run for a token, are
  rejected.
- Application Default Credentials and the metadata server are not used. A
  `cloud-run` provider without a `credentials` block fails with
  `no credential supplied`.
- The key is resolved when the registry is built. Access tokens are minted and
  refreshed from it automatically.
- When a Cloud Run Admin API call made by dispatch returns 401 or 403, the
  `credentials` block is resolved again, at most once a minute, the client is
  rebuilt from the new key, and the call is made once more. See
  [`credentials` block](../configuration.md#credentials-block).
- A key the token endpoint refuses with a status below 500, such as a deleted
  one, fails before any API call. It is treated as a 401: on a dispatch call
  the `credentials` block is resolved again and the call made once more, so a
  replaced key takes effect without a restart. The token endpoint failing with
  5xx is classified `infrastructure` and rerouted when the task's `retry`
  block allows.

## IAM

Two service accounts, kept separate so the workload cannot use the
dispatcher's permissions.

| Identity | Configured as | Needs |
|---|---|---|
| Dispatcher | the `credentials` key | `roles/run.developer` and `roles/logging.viewer` on the project; `roles/iam.serviceAccountUser` on the runtime account only |
| Runtime | `runtime_service_account` | nothing from Vagabond; grant only what the workload itself needs |

Grant `roles/iam.serviceAccountUser` on the runtime service account resource,
not at project scope, so the dispatcher can attach that one identity and no
other.

The permissions the plugin exercises, by call:

| Call | Used by | Permission |
|---|---|---|
| `POST /v2/projects/{p}/locations/{r}/jobs?jobId=...` | `Submit` | `run.jobs.create`, and `iam.serviceAccounts.actAs` on the runtime account |
| `POST .../jobs/{job}:run` | `Submit` | `run.jobs.run` |
| `GET .../jobs/{job}/executions` | `Status`, `Result` | `run.executions.list` |
| `GET /v2/{execution}/tasks` | `Result` | `run.tasks.list` |
| `DELETE .../jobs/{job}` | `Cancel`, `Release`, failed `Submit` | `run.jobs.delete` |
| `POST /v2/entries:list` | `CaptureLogs` | `logging.logEntries.list` |
| `POST /v2/entries:tail` | `CaptureLogs` | `logging.logEntries.list` |

`roles/run.developer` covers every `run.*` permission above;
`roles/logging.viewer` covers `logging.logEntries.list`. `roles/run.admin` is
not needed.

## Capabilities

Returned from constants on every refresh. No API call is made, so a
`cloud-run` provider never becomes `provider-unhealthy` from a refresh.

| Attribute | Value | Field |
|---|---|---|
| `provider.drivers` | `container` | `Drivers` |
| `provider.architecture` | `amd64` | `Architectures` |
| `provider.max_cpu` | `8000` (8 vCPU) | `MaxResources.CPU` |
| `provider.max_memory` | `32768` (32 GiB) | `MaxResources.Memory` |
| `provider.max_duration` | `24h0m0s` | `MaxDuration` |
| `provider.internet` | `true` | `Features`, `FeatureInternetEgress` |
| `provider.private_network` | `false` | `Features`, `FeaturePrivateNetwork` |
| `provider.arbitrary_images` | `true` | `Features`, `FeatureArbitraryImages` |
| `provider.files` | `false` | `Features`, `FeatureFiles` |
| `provider.estimated_cost` | `0` | `EstimatedCost` |

Admission rejects a task above these limits before anything is submitted, with
the reason codes in [Scheduling](../scheduling.md#reason-codes): an `arm64`
task gets `arch-unsupported`, a `timeout` over 24h gets `duration-exceeded`, a
task requiring a private network gets `network-unsupported`.

## Task translation

```hcl
task "test" {
  driver  = "container"
  timeout = "20m"

  config {
    image   = "us-central1-docker.pkg.dev/my-project/ci/go:1.25"
    command = "sh"
    args    = ["-c", "go test ./..."]
  }

  env {
    GOFLAGS = "-mod=mod"
  }

  resources {
    cpu    = 2000
    memory = 4096
  }
}
```

### Driver `config` keys

| Key | Type | Required | Maps to |
|---|---|---|---|
| `image` | string | yes | `containers[0].image` |
| `command` | string | no | `containers[0].command`, as a one-element list |
| `args` | list of strings | no | `containers[0].args` |

Other keys in the block are ignored. A `command` that is not a string, or
`args` that is not a list of strings, is ignored as if absent; validation does
not check either. Values are evaluated against the job's variables, so
`image = "ci/go:${meta.commit}"` works.

`command` is a single string. It replaces the image's entrypoint; put every
argument in `args`.

### Job spec fields

| Vagabond | Cloud Run Job | Notes |
|---|---|---|
| `resources.cpu` (millicores) | `template.template.containers[0].resources.limits.cpu` | Rounded **up** to whole vCPU, minimum 1: `250` becomes `1`, `1500` becomes `2` |
| `resources.memory` (MiB) | `...limits.memory` | `<n>Mi`, unchanged |
| `timeout` | `template.template.timeout` | Whole seconds, e.g. `1200s` |
| `env` block, `meta` and rendered templates | `containers[0].env` | Literal values, sorted by name |
| `working_directory` | `containers[0].workingDir` | Omitted when unset, leaving the image's |
| none | `template.taskCount` | Always `1` |
| none | `template.template.maxRetries` | Always `0` |
| `runtime_service_account` | `template.template.serviceAccount` | From provider config |

**Defaults** when the task does not state a value:

| Field | Default |
|---|---|
| `resources.cpu` | `1000` millicores (1 vCPU) |
| `resources.memory` | `2048` MiB |
| `timeout` | `24h` (`86400s`) |

Validation refuses a `cpu` or `memory` of 0 or below and a `timeout` of zero,
so these defaults apply only when the field is omitted.

**Environment:** the task's `env` block plus one `VAGABOND_META_<KEY>` variable
per job `meta` key, with an `env` entry winning over a metadata variable of the
same name, and what its [templates](../job-specification.md#template-block)
rendered over both. Validation refuses an `env` value that is not a string; one that
still fails to evaluate fails the submission as `internal`, never a container
with no environment.

**Secrets:** a rendered secret is a literal value in the execution's
Job, as every variable is. Google's documentation says environment variables
are visible to anyone with project Viewer permissions or more, and
`gcloud run jobs describe` prints them. The Job is deleted by `Release`, or
by a cancel ([Cleanup](#cleanup)). Creating it is an Admin Activity audit log
entry, kept 400 days; Google does not document whether that entry records the
container's environment. Keep tasks with secrets off this provider where
that is not acceptable ([Dispatch](../dispatch.md#where-the-values-end-up)).

**Retries:** `maxRetries` is always `0`. Cloud Run's default of 3 would run a
failing task up to four times and bill each run while the ledger records one
execution. Retry and reroute are decided by dispatch, per the task's `retry`
block.

**Not translated:** `source`, `network` and `execution`
blocks are not sent to Cloud Run. `network` and `execution.architecture` are
enforced by admission against the capabilities above.

## Operations

Cloud Run has no ad-hoc run: a Job resource must exist before an Execution of it
can start. The plugin creates one Job per Vagabond execution, named
`vagabond-<execution id>` (45 characters, inside Cloud Run's 63-character
limit).

| Method | API calls | Returns |
|---|---|---|
| `Submit` | `POST .../jobs?jobId=vagabond-<id>`, then `POST .../jobs/vagabond-<id>:run` | `ProviderID` = job name, state `accepted` |
| `Status` | `GET .../jobs/vagabond-<id>/executions` | State from the execution's counters; `StartedAt`, `EndedAt` from `startTime`, `completionTime` |
| `Result` | `GET .../executions` again, then `GET /v2/<execution>/tasks` | Exit code, duration |
| `CaptureLogs` | `POST /v2/entries:tail` while the job runs, `POST /v2/entries:list` (paged) with each tail and once at the end | Writes the output into the log as it is logged; `nil` once the job has ended and the last catch-up is done |
| `Cancel` | `DELETE .../jobs/vagabond-<id>` | `nil`, also when the job is already gone (404) |
| `Release` | `DELETE .../jobs/vagabond-<id>` | Same call as `Cancel` |

If the `:run` call fails, `Submit` deletes the job it just created, ignoring
the delete's own error, and returns the `:run` error.

**Stateless:** every call derives the job name from the execution ID. The
plugin keeps nothing in memory between calls, so a server that restarts, or a
different server that takes over the dispatch, can poll an execution it did not
submit.

**Idempotency:** the job name is the idempotency key. A second `Submit` with the
same ID collides on the name, Google answers `409`, and the call fails as
`internal` without starting a second run. Dispatch mints a new ID for every
attempt, so this only guards against a duplicate call.

### State mapping

Google names the execution (`vagabond-<id>-<suffix>`), so `Status` lists the
job's executions rather than addressing one. If more than one exists, the one
with the latest `startTime` is used. State is read from the counters, not from
the `conditions` array.

| Execution fields | Vagabond state |
|---|---|
| no `completionTime`, `runningCount` = 0, no `startTime` | `accepted` |
| no `completionTime`, `runningCount` > 0 or `startTime` set | `running` |
| `completionTime` set, `cancelledCount` > 0 | `cancelled` |
| `completionTime` set, `failedCount` > 0 | `failed` |
| `completionTime` set, otherwise | `succeeded` |

Image pull and instance start are reported as `accepted`. `startTime` counts as
running because `runningCount` drops to 0 when the container exits, before
`completionTime` is written.

| Lookup result | Error |
|---|---|
| Job does not exist (404) | `internal`, wraps `plugin.ErrUnknownExecution` |
| Job exists with no execution | `infrastructure`, wraps `plugin.ErrUnknownExecution` |

The second case is infrastructure because the executions listing can lag the
`:run` call for a moment.

### Exit code

Read from `lastAttemptResult.exitCode` on the execution's single task.
`Result.Duration` is the task's `completionTime` minus its `startTime`, and
zero when either is missing or the completion is not after the start, as for a
task that ended before it started.

When the task was stopped before its process ran, `exitCode` is absent and
`Result.ExitCode` is nil rather than 0.

### Output

`CaptureLogs` copies the job's output from Cloud Logging into the execution's
log while it runs. The runner calls it from submission until the output is
whole ([Dispatch](../dispatch.md#output)), and every client reads what it
stores ([API](../api.md#read-execution-logs)). The entries outlive the job, so
`Release` and `Cancel` destroy nothing it reads. Both calls pick the job's
entries with:

```text
resourceNames = ["projects/<project>"]
filter        = resource.type="cloud_run_job" resource.labels.job_name="vagabond-<id>"
```

stdout and stderr arrive one `textPayload` per line. Entries with an empty
`textPayload` (structured platform entries) are skipped. Platform lines such
as `Container called exit(0).` arrive the same way and are not filtered.

**Tail.** While the job runs, the capture holds `entries:tail` open, a
streaming method, over HTTP through gRPC transcoding:

- The request body is a JSON array holding one request, with the resource
  name and filter above and `bufferWindow = "5s"`. A bare object is rejected
  with `400 Invalid value (Object)`.
- Cloud Logging holds entries for the buffer window to deliver them in
  timestamp order; within about a second, stderr arrives ahead of the stdout
  printed before it. An entry later than the window is delivered on its own,
  out of order. The window is also how far the live output trails the job.
- The response is one JSON array that stays open; each element is decoded as
  it arrives. It is read into a queue of up to 10,000 entries from the moment
  it opens, since Cloud Logging drops entries a client does not read quickly
  enough (`suppressionInfo` reason `NOT_CONSUMED`).
- A tail never ends of its own accord, so every end is an error, which the
  runner logs as `capturing output failed` before calling again: the array closing,
  a read or decode error, or the error Google sends as the array's last
  element, with its status and message.

**Catch-up.** A tail starts at the present and can leave entries out, so each
time one opens, and once more after the job ends, the capture lists the job's
entries with `entries:list` (`orderBy = timestamp asc`, `pageSize = 1000`) and
appends each whose line the log does not hold:

- Lines are matched by their text and counted, so a line the log holds twice
  matches two entries. Nothing lives only in one server's memory: a capture
  another server began, as after a takeover, is finished from the log alone.
- An entry's text is matched as the log would hold it, with the task's secret
  values masked ([Dispatch](../dispatch.md#secret-values-in-output)), so a
  line holding one is not appended again.
- The tail's copies of what the catch-up listed, matched by `timestamp` and
  `insertId`, are dropped.
- A log ending part way through a line, as a server that stopped mid-write
  leaves one, is ended with a line break before anything is appended.
- After the job ends, the capture waits 5 s for entries still on their way,
  then catches up once more and returns.

A line found late is appended where it is found, after lines printed later.
The log is never rewritten, so every client reads the same bytes in the same
order, and nothing printed is left out. `entries:list` and the Cloud Console
show the same entries in timestamp order.

**Paging.** `entries:list` returns one page per storage shard, so an empty
page with a `nextPageToken` is not the end. The reader follows tokens until
the token is empty or it has read 20 pages. A catch-up that stops at 20 pages
appends what it read. While the run runs, the tail then carries on; the last
catch-up stopping there returns an infrastructure error, and the output is
marked truncated.

**Quotas.** Each page is one request against Cloud Logging's quota of 60
`entries:list` requests a minute per project, which cannot be raised, and each
running execution holds one of the project's 10 open tails. Many executions
starting, reopening a tail or ending in the same minute can be refused with
`429`; the runner calls again after its backoff. An execution whose tail is
refused has no live output until one opens, and its output arrives whole in the
catch-up at the end.

## Cleanup

| Mechanism | When | Effect |
|---|---|---|
| `Release` | Last step of every execution, by its runner, after `Result`, the output capture and the settle; retried until it succeeds | Deletes the job |
| `Cancel` | When the execution's dispatch is cancelled, or after a `Submit` that failed as `infrastructure` | Deletes the job, stopping its execution |
| Failed `:run` | Inside `Submit` | Deletes the job |

**Cancel destroys the result.** Deleting the job deletes its executions and
tasks, and the exit code with them. `Result` after `Cancel` fails with
`ErrUnknownExecution`, and so does the `Status` call that follows a cancel, so
a cancelled execution is charged for the time Vagabond saw it running, and
nothing if it never reached `running`. The runner always reads `Result`
before `Release`.

A job outlives its run until its runner reaches `Release`: while the
execution is `lost`, which lasts until Cloud Run answers or 24 hours pass, or
while its dispatch waits to be claimed after its server died. Leftover jobs
count against Cloud Run's per-region job quota until then.

## Failure classification

Every error is a `*plugin.Error`. Dispatch reroutes `infrastructure` failures
within the task's retry budget and stops on `internal` ones; see
[Dispatch](../dispatch.md).

| Condition | Class | Reroutable | Notes |
|---|---|---|---|
| Connection, DNS or TLS failure, or error reading the response body | infrastructure | yes | |
| Token exchange refused below 500, e.g. a deleted or disabled key | internal | no | Raised by the OAuth2 transport before the API call. Wraps `ErrUnauthorized`: on a dispatch call the key is resolved again and the call made once more |
| Token exchange failing with 5xx | infrastructure | yes | |
| HTTP 408 or 429 | infrastructure | yes | |
| HTTP 5xx | infrastructure | yes | |
| HTTP 404 on the executions listing | internal | no | Wraps `ErrUnknownExecution` |
| HTTP 404 on the tasks call | internal | no | Wraps `ErrNotFound` |
| HTTP 404 on `Cancel` or `Release` | none | | Returns `nil` |
| HTTP 400, e.g. a CPU and memory pairing Cloud Run does not offer | internal | no | Google's `error.message` is included |
| HTTP 401 or 403: an access token Google refuses, a missing IAM permission or a disabled API | internal | no | Wraps `ErrUnauthorized`: on a dispatch call the key is resolved again and the call made once more |
| HTTP 409, job name already exists | internal | no | |
| Response body is not the expected JSON | internal | no | |
| Task names no `image` | internal | no | Raised before any call |
| `timeout` does not parse | internal | no | Raised before any call |
| Job exists with no execution | infrastructure | yes | Wraps `ErrUnknownExecution` |
| Execution has no task | infrastructure | yes | |
| Execution reports `cancelled` | infrastructure | yes | Raised by dispatch after `Result`: no verdict was produced |
| Container exits non-zero | none | | An answer: state `failed`, `Result.ExitCode` set, not rerouted |
| A catch-up fails or stops at 20 pages | as for any call; infrastructure at the cap | | The runner calls again; three failures after the job ended leave the output marked truncated; the execution is unaffected |
| `entries:tail` cannot be opened, or ends | as for any call; an ended tail is infrastructure | | The runner logs it and calls again; the execution is unaffected |

Google's error message is lifted out of the JSON error body; if the body is not
in that shape, its first 500 bytes are used.

## Quota

Cloud Run bills Jobs by vCPU-seconds and GiB-seconds. Both map to Vagabond
meters; quota behaviour is described in [Quotas](../quotas.md).

| Cloud Run quantity | Meter |
|---|---|
| vCPU-seconds | `cpu_seconds` |
| GiB-seconds | `gb_seconds` |
| Requests | not applicable to Jobs |
| Cloud Logging ingestion | none; not tracked by Vagabond |

**Charging:** the reservation is the task's declared `resources` over its
declared `timeout`. `Result` reports no bill, so settlement is the declared
`resources` over `Result.Duration` (task start to task completion).

Charges use what the task **declared**, not what the plugin sent:

- A task with no `resources` block is charged 0 on both meters, although Cloud
  Run runs it at 1 vCPU and 2 GiB.
- A task declaring `cpu = 250` is charged 0.25 vCPU-seconds per second, although
  Cloud Run bills 1 vCPU.
- A task with no `timeout` reserves 0 on both meters, so the pools cannot refuse
  it at admission.

Declare `resources` in whole vCPU and a `timeout` on every task sent here so
the ledger matches the bill.

### Free tier pools

Cloud Run's monthly free tier for Jobs is 240,000 vCPU-seconds and 450,000
GiB-seconds per billing account. The example below sets each pool to 80% of
its allowance, leaving room for usage Vagabond does not see. Vagabond ships no
defaults.

> [!WARNING]
> Cloud prices and free tier quotas change. Check your provider's current
> pricing page before setting limits.

```hcl
provider "gcp-cloud-run" {
  type = "cloud-run"

  # config and credentials as above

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

- Declare both pools. At these limits, tasks declaring 1 vCPU per 2 GiB spend
  both at the same rate; with less memory per vCPU the `cpu_seconds` pool runs
  out first, with more the `gb_seconds` pool does.
- The allowance is per billing account and shared by every Cloud Run service
  and job in it. Two `provider` blocks against the same billing account are
  counted separately by Vagabond; split the limits between them.
- Periods reset at 00:00 UTC on the first of the month.

## Limits and edge cases

- **Architecture:** `amd64` only. Multi-arch images run their `amd64` variant.
- **Provisioning time:** a measured job spent about 110 seconds provisioning
  before its container started. Short tasks are dominated by image pull and
  cold start, and billable instance time exceeds the task's own duration. An
  image in Artifact Registry in the same region reduces it.
- **CPU and memory pairs:** Cloud Run constrains which memory sizes each vCPU
  count accepts. A pairing it rejects fails `Submit` with a 400, classified
  internal, and is not rerouted.
- **Sub-second timeouts** are rounded up to whole seconds, so `90.5s` is sent
  as `91s`: the run is never ended before its timeout.
- **Exit code absent:** a task stopped before its process ran has a nil exit
  code. Dispatch judges success from the state, so it fails as `failed`.
- **Hand-run executions:** if someone runs a `vagabond-` job by hand, `Status`
  and `Result` follow the execution with the latest start time.
- **Deleted from the console:** a job deleted outside Vagabond while running
  reports `ErrUnknownExecution`, classified internal, on the next poll. The
  execution is `failed` at once, which stops the task, and charged for the
  time it was seen running ([Lost executions](../dispatch.md#lost-executions)).
  A job whose execution listing is still empty is classified infrastructure
  instead, since the listing can lag the run: the execution goes `lost` and
  is polled on.
- **Restart during an execution:** the job keeps running. The server that
  resumes the dispatch polls it by name, collects its result and releases it;
  see [Resuming](../dispatch.md#resuming).

## Testing against a real project

The unit tests run against an `httptest` server standing in for both APIs. A
live round trip is included and skips unless credentials are supplied:

```bash
VAGABOND_GCP_CREDENTIALS=/path/to/key.json \
VAGABOND_GCP_PROJECT=my-project \
VAGABOND_GCP_RUNTIME_SA=vagabond-run@my-project.iam.gserviceaccount.com \
go test -run TestLive -v -timeout 12m ./internal/providers/gcp/cloudrun/
```

| Variable | Required | Default |
|---|---|---|
| `VAGABOND_GCP_CREDENTIALS` | yes; the test skips when unset | none |
| `VAGABOND_GCP_PROJECT` | yes | none |
| `VAGABOND_GCP_RUNTIME_SA` | yes | none |
| `VAGABOND_GCP_REGION` | no | `us-central1` |

`TestLiveRoundTrip` is the round trip every container provider shares, in
`internal/plugin/plugintest`. It runs `alpine:3.20` writing one line to
stdout and one to stderr, sleeping 30 seconds so its first line is captured
while it runs, and exiting 3. It polls to completion for up to 6 minutes,
asserts state `failed`, exit code 3, and both lines captured, the first before
the job ends, with the `$` in its args and env as written, and deletes the job
in a cleanup that runs even when an assertion fails.

`TestLiveLateCapture` prints 12,000 lines, waits, and prints one more. It
asserts that a capture begun after most of it was printed, as a server taking
one over begins, holds all 12,001 lines once, past 64 KiB, and that a capture
begun on a log holding the first lines adds only the rest.
