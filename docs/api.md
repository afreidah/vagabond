---
title: "HTTP API"
seoTitle: "HTTP API Reference for vagabond server"
description: "Every route vagabond server serves under /v1, its signing keys and OpenID Connect discovery under /.well-known, and the service proxy's own answers: parameters, request and response bodies, status codes, and the Go client."
weight: 230
---

`vagabond server` serves a JSON API under `/v1`, the public signing keys task
identities are verified against at `/.well-known/jwks.json`, and with an
issuer, OpenID Connect discovery at `/.well-known/openid-configuration`. The
[CLI](cli.md) is a client of this API; everything it does to a server goes
through the routes below. With a `proxy` block, the server also takes
requests for services on a listener of its own; see
[Service proxy](#service-proxy).

## Conventions

**Address:** the server block's `bind`, default `127.0.0.1:4747`. See
[configuration](configuration.md#server-block).

**Field names:** the Go field names of the types in `internal/api`, untagged,
so keys are `PascalCase` (`DispatchID`, `JobVersion`). Only these are omitted
when empty: `NextLaunch` on a register response, a job and a plan;
`Job.Periodic`; `Job.Service`; `Deployments` on a job, and `Endpoint` and
`Detail` on a deployment; `Deploys` on a task plan; `Disabled` on a provider
and a node, and its `Deadline`; `Meta` on a provider;
`Health.StoreError`; `Error.Diagnostics`; and `Diagnostic.Range`. Every other
field is always present: unset strings as `""`, numbers as `0`, and unset
times, lists and maps as `null`.

**Decoding:** request bodies are decoded with Go's `encoding/json`. Keys match
case-insensitively, unknown keys are ignored, and the body is capped at 1 MiB;
a larger body is a 400.

**Types:**

| Value | Encoding |
|---|---|
| Times | RFC 3339 strings in UTC, e.g. `"2026-09-28T14:03:11.52Z"` |
| Durations | Integer nanoseconds (`Duration`, `Billed.Duration`) |
| IDs | Dispatch and execution IDs are UUIDv7 strings, time-sortable |
| Optional times and results | `null` until set (`Ended`, `Started`, `ExitCode`, `Billed`) |

**Content types:**

| Direction | Content type |
|---|---|
| Request body | JSON. `Content-Type` is not checked; the Go client sends `application/json` |
| Response body | `application/json`, except `GET /v1/execution/{id}/logs` |
| Logs response | `text/plain; charset=utf-8`, with `X-Content-Type-Options: nosniff` |

**Authentication:** API tokens, when the configuration declares `token`
blocks, and client certificates, when the `server` block's `tls` block names a
`ca`; see [Authentication](#authentication) and [TLS](#tls). With neither,
anyone who can reach the listener can register, run and cancel jobs. The
default bind is loopback for this reason, and the server warns at startup when
the API is reachable beyond loopback with neither.

**Logging:** every request is logged at `debug` with method, path, status and
duration. 500s are logged at `error`; a 503 for an unreachable store at `warn`,
except on `/v1/health`. On a server with tokens, what a request's handler
logs carries `token`, the token's name.

## Namespaces

Routes that read or write jobs take `?namespace=<name>`. Routes addressed by a
dispatch or execution ID, the node and provider routes, the health routes and
the `/.well-known` routes ignore it: IDs are unique across namespaces, and
nodes, providers and signing keys belong to none.

| Route | Namespace used |
|---|---|
| `POST /v1/jobs`, `POST /v1/jobs/run`, `POST /v1/jobs/plan` with `Source` | The job file's `namespace` attribute, else `?namespace=`, else `default` |
| `GET /v1/jobs`, `GET` and `DELETE /v1/job/{name}`, `GET /v1/job/{name}/source`, `POST /v1/job/{name}/dispatch`, `POST /v1/jobs/plan` with `Name` | `?namespace=`, else `default` |

- A job file that names a namespace, sent with a different `?namespace=`, is a
  400: `job "build" names namespace "ci", but "team-a" was requested; remove one`.
  The same value in both is accepted.
- A namespace not declared in the configuration is a 400:
  `namespace "ci" is not declared in the configuration`. `default` always exists.
- A registered job lives in the namespace it was registered in. Reading,
  stopping or dispatching it from another namespace is a 404.

Namespace declaration and quota shares: [configuration](configuration.md#namespace-block),
[quotas](quotas.md).

## Errors

Every non-2xx response from a route in the table below has this body:

```json
{
  "Error": "the job is not valid",
  "Diagnostics": [
    {
      "Severity": "error",
      "Summary": "Missing required argument",
      "Detail": "The argument \"driver\" is required, but no definition was found.",
      "Range": "job:4,3-9"
    }
  ]
}
```

| Field | Description |
|---|---|
| `Error` | Message. Always set |
| `Diagnostics` | Job file parse and validation problems; present only for an invalid job |
| `Diagnostics[].Severity` | `error` or `warning` |
| `Diagnostics[].Summary` | One-line problem |
| `Diagnostics[].Detail` | Explanation |
| `Diagnostics[].Range` | `file:line,col-col`, omitted when the problem has no location. The file is `job` for a submitted `Source`, and `<name> (version <n>)` for a registered job |

### Status codes

| Status | Cause |
|---|---|
| 200 | Success. Every route answers 200; none use 201 or 204 |
| 400 | Unreadable or oversized body; invalid job file, or a job a [job plugin](job-plugins.md) refused or changed into an invalid one (with `Diagnostics`); a dispatch or plan of a version whose kept patch no longer applies; metadata the job does not permit; conflicting or undeclared namespace; malformed dispatch or execution ID; plan with both `Source` and `Name`; an `offset` or `limit` that is not a whole number of at least zero; an unknown `state`; a periodic job or a service sent to run, or a service sent to dispatch |
| 401 | On a server with tokens, no token (`this server requires an API token`) or one it does not know (`this server does not accept the API token sent`), with `WWW-Authenticate: Bearer`. On a server whose `tls` block names a `ca`, no verified client certificate (`this server requires a client certificate`). Never on `/v1/health`, `/v1/health/live` or the `/.well-known` routes |
| 403 | The token lacks the access the route needs: `token "ci" has no write access to namespace "default"`, `token "ci" is not a management token`. See [Authentication](#authentication) |
| 404 | Job not registered in the namespace; no such dispatch or execution; discovery on a server with no `oidc_issuer` |
| 409 | Dispatching or planning (by `Name`) a stopped job |
| 500 | Anything else: a store error other than an unreachable store, an internal error. Logged by the server. A panic in a handler is `{"Error":"internal error"}`, never the panic value, and is logged with its stack; one in an output response already begun cuts the connection instead ([Panics](dispatch.md#panics)) |
| 503 | The store is unreachable: connection refused, broken or timed out. Nothing was written; the same request can be retried once the store is back. Other store errors are 500. Also, with `Retry-After`: the signing keys before the server has read any, a register, dispatch, run or plan whose [job plugin](job-plugins.md#failures) got no usable answer under `failure_policy = "fail"`, and a run or dispatch while the server runs `max_dispatches` dispatches ([Retries](#retries)) |

Error messages carry the identifier, for example
`job not registered: "build" in namespace "default"`,
`execution not found: dispatch 0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d`,
`job is stopped: "build"; register it again to dispatch it`.

An unknown path answers 404 and a known path with the wrong method answers 405
with an `Allow` header. Both come from Go's router with a `text/plain` body, not
the JSON error body.

### Store outage

Every route that reads or writes the store answers 503 while the store is
unreachable. Routes that do not touch it keep working:

| Route | During an outage |
|---|---|
| `POST /v1/jobs/plan` with `Source` | 200, priced from the last usage snapshot |
| `POST /v1/jobs/plan` with `Name` | 503, the job is read from the store |
| `POST /v1/jobs/run`, `POST /v1/job/{name}/dispatch` | 503, the dispatch record cannot be written |
| All other job, dispatch and execution routes | 503 |
| `GET /v1/nodes` | 200, held in server memory |
| `POST /v1/node/{name}/disable`, `/enable`, `/drain` | 503, the change cannot be written |
| `GET /v1/providers` | 200, usage from the last snapshot |
| `POST /v1/provider/{name}/disable`, `/enable` | 503, the change cannot be written |
| `GET /v1/health` | 503 with `Store: "unreachable"` |
| `GET /.well-known/jwks.json` | 200, the keys last read |
| `GET /.well-known/openid-configuration` | 200, from the configuration |

A server started with `-dev` keeps everything in memory and never answers 503
for its store.
What happens to dispatches already running: [dispatch](dispatch.md).

### Retries

A `503` with `Retry-After` is a refusal: the server did nothing, so any
request, a run or dispatch included, can be sent again after that many
seconds. The server sends `Retry-After: 5`.

```text
HTTP/1.1 503 Service Unavailable
Retry-After: 5
Content-Type: application/json

{"Error":"the server is running as many dispatches as it allows: retry later"}
```

A `503` without it comes from a store outage. The CLI sends a run or dispatch
only once, and retries only reads through an outage; the
[Go client](#go-client) does the same. With several servers behind one
address, the retry may reach one that is not at its limit
([Limits](deployment.md#limits)).

## Routes

| Method | Path | Access | Description |
|---|---|---|---|
| `POST` | `/v1/jobs` | write | [Register a job](#register-a-job) |
| `GET` | `/v1/jobs` | read | [List jobs](#list-jobs) |
| `GET` | `/v1/job/{name}` | read | [Read a job](#read-a-job) |
| `DELETE` | `/v1/job/{name}` | write | [Stop a job](#stop-a-job) |
| `GET` | `/v1/job/{name}/source` | read | [Read a job version's source](#read-a-job-versions-source) |
| `POST` | `/v1/job/{name}/dispatch` | write | [Dispatch a registered job](#dispatch-a-registered-job) |
| `POST` | `/v1/jobs/run` | write | [Run a job file](#run-a-job-file) |
| `GET` | `/v1/dispatches` | read | [List dispatches](#list-dispatches) |
| `GET` | `/v1/dispatch/{id}` | read | [Read a dispatch](#read-a-dispatch) |
| `DELETE` | `/v1/dispatch/{id}` | write | [Cancel a dispatch](#cancel-a-dispatch) |
| `POST` | `/v1/jobs/plan` | read | [Plan a job](#plan-a-job) |
| `GET` | `/v1/executions` | read | [List executions](#list-executions) |
| `GET` | `/v1/execution/{id}` | read | [Read an execution](#read-an-execution) |
| `GET` | `/v1/execution/{id}/logs` | read | [Read execution logs](#read-execution-logs) |
| `DELETE` | `/v1/execution/{id}` | write | [Cancel an execution](#cancel-an-execution) |
| `GET` | `/v1/event/stream` | read | [Stream events](#stream-events) |
| `GET` | `/v1/nodes` | any token | [List nodes](#list-nodes) |
| `POST` | `/v1/node/{name}/disable` | management | [Disable a node](#disable-and-enable-a-node) |
| `POST` | `/v1/node/{name}/enable` | management | [Enable a node](#disable-and-enable-a-node) |
| `POST` | `/v1/node/{name}/drain` | management | [Drain a node](#drain-a-node) |
| `GET` | `/v1/providers` | any token | [List providers](#list-providers) |
| `POST` | `/v1/provider/{name}/disable` | management | [Disable a provider](#disable-and-enable-a-provider) |
| `POST` | `/v1/provider/{name}/enable` | management | [Enable a provider](#disable-and-enable-a-provider) |
| `POST` | `/v1/system/gc` | management | [Collect garbage](#collect-garbage) |
| `GET` | `/v1/health` | none | [Read health](#read-health) |
| `GET` | `/v1/health/live` | none | [Read liveness](#read-liveness) |
| `GET` | `/.well-known/jwks.json` | none | [Read the signing keys](#read-the-signing-keys) |
| `GET` | `/.well-known/openid-configuration` | none | [Read the discovery document](#read-the-discovery-document) |

Access applies on a server that declares tokens; read and write are in the
namespace the request acts in. See [Authentication](#authentication). The
three routes with no access need no token and no client certificate.

## Jobs

### Register a job

`POST /v1/jobs`

Parses and validates the job file in full, then stores it as a new version when
it differs from the current version once both are formatted; reformatting a
file alone adds no version. Declared `${meta.<key>}` references
are validated as placeholders; values arrive at dispatch. Registering a stopped
job always creates a new version and un-stops it. A job with a
[`periodic`](job-specification.md#periodic-block) block launches on its
schedule from then on, and registering wakes the scheduler on every server so
a launch sooner than its next check is not missed. A [service](services.md) is
deployed to every provider a [plan](#plan-a-job) lists in its `Deploys`, each
new version replacing the last provider by provider, and registering wakes
the deployer on every server so the deployments start at once rather than
within 5 s. The response does not wait for any deployment; read them with
[`GET /v1/job/{name}`](#read-a-job).

Before anything is stored the job passes the server's
[job plugins](job-plugins.md). The version keeps the source as sent and,
beside it, the patches the plugins' mutate hooks answered, applied at every
read.

| Parameter | In | Description |
|---|---|---|
| `namespace` | query | See [namespaces](#namespaces) |

Request, `RegisterRequest`:

```json
{
  "Source": "job \"build\" {\n  task \"compile\" {\n    driver = \"container\"\n    ...\n  }\n}\n"
}
```

| Field | Description |
|---|---|
| `Source` | The job file's HCL, one job |

Response, `RegisterResponse`:

```json
{
  "Namespace": "default",
  "Name": "build",
  "Version": 3,
  "Changed": true,
  "Warnings": [
    "Job plugin \"guardrails\": task compile sets no timeout, so it is given 30m"
  ]
}
```

| Field | Description |
|---|---|
| `Namespace` | Namespace the job was registered in |
| `Name` | Job name from the file |
| `Version` | Current version after the call |
| `Changed` | `false` when the source and the plugins' patches matched the current version and nothing was stored |
| `NextLaunch` | When a periodic job next launches, in UTC. Left out for any other job |
| `Warnings` | What the job plugins warned of, each prefixed with its plugin's name. Left out when there is none |

Errors: 400 (invalid job, or one a job plugin refused or changed into an
invalid one, with `Diagnostics`; namespace), 503 (store, or a job plugin with
no usable answer).

### List jobs

`GET /v1/jobs`

Every job registered in the namespace, stopped ones included, sorted by name.
An empty namespace returns `[]`.

| Parameter | In | Description |
|---|---|---|
| `namespace` | query | Default `default` |

Response, `[]Job`:

```json
[
  {
    "Namespace": "default",
    "Name": "build",
    "Version": 3,
    "Stopped": false,
    "Updated": "2026-09-28T14:03:11.52Z"
  }
]
```

| Field | Description |
|---|---|
| `Namespace` | Namespace |
| `Name` | Job name |
| `Version` | Current version |
| `Stopped` | `true` after [stop](#stop-a-job) until registered again |
| `Updated` | Last register or stop |
| `Periodic` | For a periodic job that is not stopped: `Crons`, `TimeZone` and `ProhibitOverlap`, with the zone and overlap rule filled in when the job file leaves them out. Left out for any other job |
| `NextLaunch` | When that job next launches, in UTC. Left out with `Periodic` |
| `Service` | `true` when the current version is a [service](services.md), stopped or not. Left out for any other job |

A periodic job's entry:

```json
{
  "Namespace": "default",
  "Name": "nightly-lint",
  "Version": 1,
  "Stopped": false,
  "Updated": "2026-11-22T12:47:55Z",
  "Periodic": { "Crons": ["0 3 * * *"], "TimeZone": "UTC", "ProhibitOverlap": true },
  "NextLaunch": "2026-11-23T03:00:00Z"
}
```

Errors: 400 (namespace), 503.

### Read a job

`GET /v1/job/{name}`

The job, every version newest first, and its 20 most recent dispatches and 20
most recent executions, each newest first.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Job name |
| `namespace` | query | Default `default` |

Response, `JobStatus`: the `Job` fields inline, plus `Versions`, `Dispatches`
and `Executions`.

```json
{
  "Namespace": "default",
  "Name": "build",
  "Version": 3,
  "Stopped": false,
  "Updated": "2026-09-28T14:03:11.52Z",
  "Versions": [
    { "Version": 3, "Registered": "2026-09-28T14:03:11.52Z" },
    { "Version": 2, "Registered": "2026-09-27T09:12:40.1Z" }
  ],
  "Dispatches": [ { "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d", "...": "see List dispatches" } ],
  "Executions": [ { "ID": "0192a4c8-8a01-7c55-a1b2-c3d4e5f60718", "...": "see Execution" } ]
}
```

| Field | Description |
|---|---|
| `Versions[].Version` | Version number |
| `Versions[].Registered` | When it was stored. Sources are not returned here; [read one](#read-a-job-versions-source) by version |
| `Dispatches` | [`Dispatch`](#read-a-dispatch) objects as a [listing](#list-dispatches) returns them, newest first, at most 20: no executions and no metadata |
| `Executions` | [`Execution`](#execution-object) objects, newest first, at most 20 |
| `Deployments` | For a [service](services.md): every `Deployment` of it, by version, oldest first, then by provider name. Left out for any other job, and for a service with none |

A service's `Deployment`, one version on one provider:

```json
{
  "Namespace": "default",
  "Name": "thumbnailer",
  "Version": 2,
  "Stopped": false,
  "Updated": "2026-12-14T09:30:12Z",
  "Service": true,
  "Versions": [ { "Version": 2, "Registered": "2026-12-14T09:30:12Z" } ],
  "Dispatches": [],
  "Executions": [],
  "Deployments": [
    {
      "ID": "0193c1e2-4a10-7d3b-9e2f-1c5a8b7d6e40",
      "Provider": "homelab",
      "Version": 2,
      "State": "ready",
      "Instances": 1,
      "Updated": "2026-12-14T09:30:13Z"
    }
  ]
}
```

| Field | Description |
|---|---|
| `Deployments[].ID` | UUIDv7, the deployment's name on the platform |
| `Deployments[].Provider` | Provider label from the configuration |
| `Deployments[].Version` | The job version deployed. An older version stays `ready` on a provider until the current one is `ready` there |
| `Deployments[].State` | `deploying`, `ready`, `failed` or `removing`. Only `ready` takes requests |
| `Deployments[].Endpoint` | Where the platform serves it. Left out for a `containerd` or `firecracker` provider, whose instances are reached through their nodes |
| `Deployments[].Detail` | Why a `failed` deployment failed, such as `not ready after 10m0s`. Left out otherwise |
| `Deployments[].Instances` | Instances running for it on the agent nodes connected to this server or to one it has joined. `0` for a provider not made of nodes; on a `containerd` or `firecracker` provider, `0` until a request starts one and again once every instance has gone the pool's `idle` without a request |
| `Deployments[].Updated` | When its state last changed |

Errors: 400 (namespace), 404, 503.

### Read a job version's source

`GET /v1/job/{name}/source`

One version of a job with its source exactly as it was registered. A stopped
job's versions can still be read. Reverting a job to an earlier version is
this read followed by [registering](#register-a-job) the `Source` it returns,
which is what `job revert` does.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Job name |
| `version` | query | Version to read. Absent or `0` reads the current version |
| `namespace` | query | Default `default` |

Response, `JobVersion`:

```json
{
  "Version": 2,
  "Registered": "2026-09-27T09:12:40.1Z",
  "Source": "job \"build\" {\n  task \"compile\" {\n    driver = \"container\"\n    ...\n  }\n}\n"
}
```

| Field | Description |
|---|---|
| `Version` | Version number |
| `Registered` | When it was stored |
| `Source` | The job file's HCL as it was sent to register |

Errors: 400 (namespace, a `version` that is not a whole number of at least
zero), 404 (job or version not registered), 503.

### Stop a job

`DELETE /v1/job/{name}`

Marks the job stopped so it can no longer be dispatched, and a periodic job
stops launching. Versions and executions are kept; running dispatches are not
cancelled. Registering the job again revives it, and a periodic one starts from
the first match after that. Stopping a stopped job succeeds and changes
`Updated`.

Stopping a [service](services.md) wakes the deployer on every server, which removes
every deployment of it, and the proxy stops answering at its hostnames once
its routes are next built, within 2 s. Each deployment shows `removing` in
`Deployments` until its removal finishes, then leaves the list.

`?purge=true` deletes the job and every version of it instead, whether
registered or stopped. Reading it is then a 404, and registering it again
starts at version 1. Its dispatches and executions are kept until
[garbage collection](background-services.md#garbage-collection) removes them,
and a dispatch in progress finishes as usual. A service's deployments are
removed as for a stop.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Job name |
| `namespace` | query | Default `default` |
| `purge` | query | `true` deletes the job and its versions. Default `false` |

Response: the [`Job`](#list-jobs) after stopping, `Stopped: true`; after a
purge, the job as it stood before.

Errors: 400 (namespace), 404, 503.

```bash
# Register, list, read, read version 2's source, revert to it, stop, purge
jq -Rs '{Source: .}' build.hcl | curl -s -X POST --data-binary @- http://127.0.0.1:4747/v1/jobs
curl -s 'http://127.0.0.1:4747/v1/jobs?namespace=default'
curl -s http://127.0.0.1:4747/v1/job/build
curl -s 'http://127.0.0.1:4747/v1/job/build/source?version=2'
curl -s 'http://127.0.0.1:4747/v1/job/build/source?version=2' | jq '{Source}' | curl -s -X POST --data-binary @- http://127.0.0.1:4747/v1/jobs
curl -s -X DELETE http://127.0.0.1:4747/v1/job/build
curl -s -X DELETE 'http://127.0.0.1:4747/v1/job/build?purge=true'
```

## Dispatches

A dispatch is one run of a job: every task, each with one or more executions
(attempts). Both dispatch routes return as soon as the run is recorded; the run
continues in the server after the response.

**Following a run:** open the [event stream](#stream-events) with `job` set to
the run's job, then read `GET /v1/dispatch/{id}` once, and again each time an
event's `Key` or `DispatchID` is the dispatch, until `State` is not `running`.
Opening the stream first means no change made between the two is missed.
Executions appear as each task is reserved and recorded, so a multi-task job's
later tasks show up as earlier ones finish. Follow an execution's output with
[`/logs?follow=true`](#read-execution-logs), asking again with
`offset=<bytes received>` whenever a response ends before the execution has;
once `Ended` is set, the next response ends with the last of the output. The
CLI follows a run this way, and reads the dispatch once a second instead when
the stream can't be opened or breaks.

**Ownership:** the server that accepted the request runs the dispatch and holds
a lease on it until every execution is released, which can be after `State`
has its verdict. The run is not tied to the HTTP request: a client
disconnecting does not stop it. If the server stops, the lease lapses and
another server resumes the run; see [dispatch](dispatch.md#leases).

### Dispatch a registered job

`POST /v1/job/{name}/dispatch`

Starts a run of the job's current version with the given metadata. Metadata is
checked against the keys the job's `parameterized` block declares, and the
version, with its kept patches applied and its metadata filled in, passes the
[job plugins](job-plugins.md) before anything is recorded. A parameterized job
is changed by their mutate hooks here; any other job was changed when it was
registered and is only validated. The run uses the job as the plugins left it.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Job name |
| `namespace` | query | Default `default` |

Request, `DispatchRequest`. A body is required; `{}` dispatches with no
metadata.

```json
{
  "Meta": { "commit": "4f1c2ab", "branch": "main" },
  "Payload": "LS0tIGEvbWFpbi5nbworKysgYi9tYWluLmdvCg=="
}
```

| Field | Description |
|---|---|
| `Meta` | String map of dispatch metadata. `null` or omitted means none |
| `Payload` | The bytes the run's templates read with `payload`, base64, at most 256 KiB decoded. Omitted means none. Never stored and never sent to a job plugin ([Payload](job-specification.md#payload)) |

Response, `DispatchResponse`:

```json
{
  "Namespace": "default",
  "Job": "build",
  "JobVersion": 3,
  "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d"
}
```

| Field | Description |
|---|---|
| `Namespace` | Namespace the run belongs to |
| `Job` | Job name |
| `JobVersion` | Version dispatched |
| `DispatchID` | ID to read with `GET /v1/dispatch/{id}` |
| `Warnings` | What the job plugins warned of, each prefixed with its plugin's name. Left out when there is none |

Errors:

| Status | Cause |
|---|---|
| 400 | Empty or malformed body; metadata the job does not permit (`job "build" is not parameterized, so dispatch takes no metadata`, undeclared key, missing required key); a payload the job does not take, or one past 256 KiB (with `Diagnostics`); a payload the job requires left out: `job "<job>" requires a payload, and none was sent`; job invalid with this metadata, refused by a job plugin, or changed by one into an invalid job (with `Diagnostics`); a kept patch that no longer applies; namespace; a [service](services.md), which has no runs: `job "<job>" is a service, deployed while it is registered; it has no runs to dispatch` |
| 404 | Job not registered in the namespace |
| 409 | Job is stopped |
| 503 | Store unreachable, a job plugin got no usable answer, or the server runs `max_dispatches` dispatches already; no run was started. The last two carry `Retry-After` ([Retries](#retries)) |

Quota and capacity refusals are not errors on this route. They happen after the
response, and the dispatch ends `unanswered` with the reason in `Error`.

### Run a job file

`POST /v1/jobs/run`

Runs a job file once without registering it. The dispatch records
`JobVersion: 0`. A file with a [`periodic`](job-specification.md#periodic-block)
block is refused with 400,
`job "<job>" is periodic; register it with vagabond job register`: only its
schedule launches it, once it is registered. A [service](services.md) is
refused with 400, `job "<job>" is a service; deploy it with vagabond job register`:
it is deployed only once registered.

| Parameter | In | Description |
|---|---|---|
| `namespace` | query | See [namespaces](#namespaces) |

Request, `RunRequest`:

```json
{
  "Source": "job \"build\" {\n  ...\n}\n",
  "Meta": { "commit": "4f1c2ab" }
}
```

| Field | Description |
|---|---|
| `Source` | Job file HCL |
| `Meta` | Metadata the file's `${meta.<key>}` references resolve against, over the job's `meta` block |
| `Payload` | As for [dispatch](#dispatch-a-registered-job) |

Response: `DispatchResponse`, as for [dispatch](#dispatch-a-registered-job).
The job with its metadata filled in passes the [job plugins](job-plugins.md),
mutate and validate, and the run uses the job as they left it.

Errors: 400 (invalid job, metadata or payload, or refused by a job plugin,
with `Diagnostics`; a required payload left out; a periodic job; a service;
namespace), 503 (store, a job plugin with no usable answer, or the server at
`max_dispatches`; the last two with `Retry-After`).

### List dispatches

`GET /v1/dispatches`

A namespace's most recent dispatches across every job, registered or run from
a file, newest first. Each filter that is set narrows the list; together they
must all match. An entry carries no executions; read one dispatch for them.

| Parameter | In | Default | Description |
|---|---|---|---|
| `namespace` | query | the server's default | Namespace; one the configuration does not declare is a 400 |
| `job` | query | all jobs | Only the job's dispatches |
| `state` | query | all states | Only dispatches in the [state](#read-a-dispatch) |
| `limit` | query | `20` | How many to return; above 1000 returns 1000, and 0 returns none |
| `meta` | query | `false` | `true` includes each entry's `Meta`; otherwise it is `null` |

Response: an array of [`Dispatch`](#read-a-dispatch) with `Executions` `null`,
`[]` when none match.

Errors: 400 (`unknown dispatch state "<value>": valid states are running, succeeded, failed, unanswered`; `limit "<value>" is not a whole number of at least zero`; undeclared namespace), 503.

```bash
curl -s 'http://127.0.0.1:4747/v1/dispatches?job=github-runner&state=running&meta=true'
```

```json
[
  {
    "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d",
    "Namespace": "default",
    "Job": "github-runner",
    "JobVersion": 1,
    "Meta": { "repo": "afreidah/munchbox", "labels": "self-hosted,tf-deep" },
    "State": "running",
    "Error": "",
    "Created": "2026-09-28T14:05:00.001Z",
    "Ended": null,
    "Executions": null
  }
]
```

### Read a dispatch

`GET /v1/dispatch/{id}`

The run's record, the metadata it was given, and every execution it has
created so far, oldest first.

| Parameter | In | Description |
|---|---|---|
| `id` | path | `DispatchID` from a dispatch or run |

Response, `Dispatch`:

```json
{
  "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d",
  "Namespace": "default",
  "Job": "build",
  "JobVersion": 3,
  "Meta": { "commit": "4f1c2ab" },
  "State": "succeeded",
  "Error": "",
  "Created": "2026-09-28T14:05:00.001Z",
  "Ended": "2026-09-28T14:05:42.87Z",
  "Executions": [ { "ID": "0192a4c8-8a01-7c55-a1b2-c3d4e5f60718", "...": "see Execution" } ]
}
```

| Field | Description |
|---|---|
| `Meta` | The metadata the run's tasks saw: the job's `meta` block, overridden by what the run supplied. `null` for none, and for a run recorded before metadata was kept. Stored with the dispatch and returned to anyone who can read the namespace, except a key marked [secret](job-specification.md#secret-metadata), whose value reads `[redacted]` |
| `State` | See table below |
| `Error` | Why an `unanswered` run got no answer; empty otherwise |
| `Created` | When the run was recorded |
| `Ended` | `null` while `running` |
| `Executions` | [`Execution`](#execution-object) objects, oldest first. Empty when the run was refused before any task was submitted |

| `State` | Meaning |
|---|---|
| `running` | In progress |
| `succeeded` | Every task ran and passed |
| `failed` | A task ran and failed |
| `unanswered` | No answer: refused on quota or capacity, every admitted provider failed, or the run was interrupted or cancelled |

Errors: 400 (malformed ID), 404, 503.

```bash
# Run a file, dispatch a registered job, follow the run
jq -Rs '{Source: ., Meta: {commit: "4f1c2ab"}}' build.hcl \
  | curl -s -X POST --data-binary @- http://127.0.0.1:4747/v1/jobs/run
curl -s -X POST -d '{"Meta":{"commit":"4f1c2ab"}}' http://127.0.0.1:4747/v1/job/build/dispatch
id=0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d
until [ "$(curl -s http://127.0.0.1:4747/v1/dispatch/$id | jq -r .State)" != running ]; do sleep 1; done
```

### Cancel a dispatch

`DELETE /v1/dispatch/{id}`

Cancels the run wherever it stands, including while it waits out a retry's
backoff with no execution in flight: it stops its tasks and ends `unanswered`.
Only the server holding the dispatch calls the provider. `job run` and
`job dispatch` send it on Ctrl-C, and `dispatch cancel` sends it by ID.

| Dispatch | Effect |
|---|---|
| Ended | Nothing |
| Held by this server | Cancels it at once |
| Otherwise (held by another server, or by none) | Records the request on the dispatch, keeping the first request's time, and writes a `stopping` dispatch event. The holder hears the event and stops the run at once, or at its next lease renewal, within 20 s, if the notice was lost; a dispatch no server holds is cancelled by the server that claims it |

| Parameter | In | Description |
|---|---|---|
| `id` | path | `DispatchID` from a dispatch or run |

Response: [`Dispatch`](#read-a-dispatch), read once the cancel was asked for,
so a run another server holds still reads `running`.

Errors:

| Status | Cause |
|---|---|
| 400 | Malformed ID |
| 404 | No such dispatch |
| 500 | `requesting the cancel of <dispatch-id>: <error>`, a store error other than an unreachable store |
| 503 | Store unreachable |

```bash
curl -s -X DELETE http://127.0.0.1:4747/v1/dispatch/0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d
```

## Plans

### Plan a job

`POST /v1/jobs/plan`

Runs admission and ranking for every task and reports where each would run.
Nothing is dispatched or reserved. Usage comes from the server's last usage
snapshot. Admission and ranking rules: [scheduling](scheduling.md). The job is
planned as the [job plugins](job-plugins.md) leave it, each sent
`OPERATION_PLAN`, and changed as a dispatch (with `Name`) or a run (with
`Source`) would change it.

| Parameter | In | Description |
|---|---|---|
| `namespace` | query | See [namespaces](#namespaces). Namespace shares apply to admission |

Request, `PlanRequest`. Exactly one of `Source` and `Name`; both is a 400.
Neither is planned as an empty `Source` and fails with
`A job file must declare a job.`

```json
{
  "Name": "build",
  "Meta": { "commit": "4f1c2ab" }
}
```

| Field | Description |
|---|---|
| `Source` | Job file HCL to plan |
| `Name` | Registered job to plan, at its current version |
| `Meta` | Dispatch metadata; with `Name` it is checked as a dispatch would check it |

Response, `Plan`:

```json
{
  "Tasks": [
    {
      "Job": "build",
      "Task": "compile",
      "Driver": "container",
      "Candidates": [
        {
          "Provider": "cloud-run",
          "Node": "",
          "Tier": 0,
          "Score": 82,
          "Scores": [ { "Name": "headroom", "Value": 0.82 } ],
          "Observed": "2026-09-28T14:00:03Z"
        }
      ],
      "Rejections": [
        {
          "Provider": "lambda",
          "Reason": "driver-unsupported",
          "Detail": "The task uses the container driver and this provider offers function.",
          "Also": null
        }
      ],
      "Selected": "cloud-run",
      "EstimatedCost": 0,
      "Retryable": false,
      "Tiers": "strict"
    }
  ]
}
```

| Field | Description |
|---|---|
| `Tasks` | One entry per task, in job order |
| `Driver` | The task's driver |
| `Candidates` | Admitted providers, and nodes of a `containerd` or `firecracker` provider, best first. `[]` when none |
| `Candidates[].Node` | The node, for a node provider's candidate; empty otherwise |
| `Candidates[].Tier` | The provider's configured [tier](configuration.md#tiers) |
| `Candidates[].Score` | Overall score as a percentage, 0 to 100 |
| `Candidates[].Scores` | Each scorer's contribution in `[0,1]`: `headroom`, `affinity`, `tier` (see [scorers](scheduling.md#scorers)) |
| `Candidates[].Observed` | When the provider's capabilities were last observed |
| `Rejections` | Providers that cannot run the task. `[]` when none |
| `Rejections[].Reason` | First rule failed; a [reason code](scheduling.md#reason-codes) |
| `Rejections[].Detail` | Human-readable explanation |
| `Rejections[].Also` | Other reason codes the provider also failed; `null` when none |
| `Selected` | Provider the task would run on; empty when no candidate. For a service, the provider its requests go to first, with quota checked and headroom ranked for one block of the service's usage ([Metering](services.md#metering)) |
| `EstimatedCost` | Estimated cost of `Selected`; always `0` |
| `Retryable` | With no `Selected`: `true` when the refusal may clear on its own (quota recovering, provider healthy again) |
| `Tiers` | Tier mode the candidates were ordered under: `strict` or `weighted` (see [tiers](scheduling.md#tiers)) |
| `Deploys` | For a [service](services.md): every provider it would be deployed to, each once, the admitted ones best first, then those rejected only for reasons that may clear (`quota-exhausted`, `provider-disabled`, `node-disabled`, `provider-unhealthy`), so they take requests once the reasons clear. Left out for any other task, and for a service with nowhere to deploy |
| `NextLaunch` | With a `Source` that has a [`periodic`](job-specification.md#periodic-block) block: when the job would first launch if it were registered now, in UTC. Left out otherwise |
| `Warnings` | What the job plugins warned of, each prefixed with its plugin's name. Left out when there is none |

Errors: 400 (invalid job or metadata, refused by a job plugin, both `Source`
and `Name`, namespace), 404 and 409 (with `Name`: not registered, stopped), 503
(with `Name`, the store; either way, a job plugin with no usable answer).

```bash
jq -Rs '{Source: .}' build.hcl | curl -s -X POST --data-binary @- http://127.0.0.1:4747/v1/jobs/plan
curl -s -X POST -d '{"Name":"build"}' 'http://127.0.0.1:4747/v1/jobs/plan?namespace=ci'
```

## Executions

### Execution object

One attempt of one task. Returned by the execution routes and inside `Dispatch`
and `JobStatus`.

```json
{
  "ID": "0192a4c8-8a01-7c55-a1b2-c3d4e5f60718",
  "Namespace": "default",
  "Job": "build",
  "JobVersion": 3,
  "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d",
  "Task": "compile",
  "Provider": "cloud-run",
  "Node": "",
  "Attempt": 1,
  "PreviousID": "",
  "State": "succeeded",
  "ProviderID": "build-compile-x7k2p",
  "Failure": "",
  "Created": "2026-09-28T14:05:00.113Z",
  "Started": "2026-09-28T14:05:04.9Z",
  "Ended": "2026-09-28T14:05:42.8Z",
  "Updated": "2026-09-28T14:05:42.86Z",
  "HasResult": true,
  "ExitCode": 0,
  "Duration": 37900000000,
  "Billed": null,
  "Reason": "",
  "LogsStart": 0,
  "LogsTruncated": false
}
```

| Field | Description |
|---|---|
| `ID` | Execution ID, minted before submission |
| `DispatchID` | Owning dispatch |
| `Task` | Task name |
| `Provider` | Provider name from configuration |
| `Node` | The agent node it runs on, for a `containerd` or `firecracker` provider; empty otherwise |
| `Attempt` | 1 for the first attempt; increments on retry or reroute |
| `PreviousID` | The attempt this one follows; empty on attempt 1 |
| `State` | See table below |
| `ProviderID` | The provider's own identifier; empty until submitted |
| `Failure` | `infrastructure` or `internal` when a provider operation failed; empty otherwise. A non-zero exit is not a failure here |
| `Created` | When the ID was minted, read from the UUIDv7 |
| `Started`, `Ended` | `null` until the provider reports them |
| `Updated` | Last change to the record |
| `HasResult` | `true` once the result fields below are set |
| `ExitCode` | Process exit code; `null` without a result or for a driver with no process |
| `Duration` | Run time in nanoseconds |
| `Billed` | What the platform reported it charged, `{"CPU": <millicores>, "Memory": <MiB>, "Duration": <ns>}`; `null` when the platform does not report it |
| `Reason` | Why the platform ended the workload, in its words, such as `OOMKilled`; empty when the process exited on its own or the platform did not say |
| `LogsStart` | First byte of output still stored; above 0 once output past the server's `max_log_mib`, or the node's `-max-log-mib` on an agent node, was dropped from the front |
| `LogsTruncated` | The provider gave less output than the task printed, as when a read of it failed or a function returned only the tail |

| `State` | Terminal | Meaning |
|---|---|---|
| `pending` | no | Recorded, not yet submitted |
| `submitted` | no | Sent to the provider |
| `accepted` | no | Provider accepted it, not yet running |
| `running` | no | Running |
| `succeeded` | yes | Exited successfully |
| `failed` | yes | Exited unsuccessfully or the provider failed |
| `cancelled` | yes | Cancelled |
| `lost` | no | Stopped answering after submission; the server keeps asking until it reaches its real outcome, or records it `failed` once it has been `lost` 24 hours and still cannot be asked |

### List executions

`GET /v1/executions`

A namespace's most recent executions across every job, registered or run from
a file, newest first. Each filter that is set narrows the list; together they
must all match.

| Parameter | In | Default | Description |
|---|---|---|---|
| `namespace` | query | the server's default | Namespace; one the configuration does not declare is a 400 |
| `job` | query | all jobs | Only the job's executions |
| `state` | query | all states | Only executions in the [state](#execution-object) |
| `provider` | query | all providers | Only executions on the provider. A name no execution ran on matches nothing, since an execution outlives a provider removed from the configuration |
| `limit` | query | `20` | How many to return; above 1000 returns 1000, and 0 returns none |

Response: an array of [`Execution`](#execution-object), `[]` when none match.

Errors: 400 (`unknown execution state "<value>": valid states are pending, submitted, accepted, running, succeeded, failed, cancelled, lost`; `limit "<value>" is not a whole number of at least zero`; undeclared namespace), 503.

```bash
curl -s 'http://127.0.0.1:4747/v1/executions?job=go-test&state=succeeded&limit=1'
```

```json
[
  {
    "ID": "0192a4c8-8a01-7c55-a1b2-c3d4e5f60718",
    "Namespace": "default",
    "Job": "go-test",
    "JobVersion": 3,
    "DispatchID": "0192a4c8-7f3e-7b21-9c4d-5e6f7a8b9c0d",
    "Task": "test",
    "Provider": "homelab",
    "Node": "nuc-01",
    "Attempt": 1,
    "PreviousID": "",
    "State": "succeeded",
    "ProviderID": "0192a4c8-8a01-7c55-a1b2-c3d4e5f60718",
    "Failure": "",
    "Created": "2026-09-28T13:41:10.012Z",
    "Started": "2026-09-28T13:41:11.204Z",
    "Ended": "2026-09-28T13:42:09.416Z",
    "Updated": "2026-09-28T13:42:09.416Z",
    "HasResult": true,
    "ExitCode": 0,
    "Duration": 58204000000,
    "Billed": null,
    "Reason": "",
    "LogsStart": 0,
    "LogsTruncated": false
  }
]
```

### Read an execution

`GET /v1/execution/{id}`

| Parameter | In | Description |
|---|---|---|
| `id` | path | Execution ID |

Response: [`Execution`](#execution-object).

Errors: 400 (malformed ID), 404, 503.

### Read execution logs

`GET /v1/execution/{id}/logs`

Interactive version of how output is captured and read, end to end:
[Live output](https://vagabond.munchbox.cc/diagrams/live-output/).

The execution's combined stdout and stderr as `text/plain`. Errors use the
JSON error body.

| Parameter | In | Default | Description |
|---|---|---|---|
| `id` | path | | Execution ID |
| `offset` | query | `0` | Bytes of output the caller already has. The body starts after them |
| `follow` | query | `false` | `true` holds the response open, sending output as it is stored, until the output is complete |

**Stored output.** The server holding the execution's dispatch copies its
output into the store while it runs, storing what arrives at least once a
second, so any server answers with the same bytes. The body is what is stored
so far: up to the server's `max_log_mib` (16 MiB by default), the end of it,
kept for `log_retention` (7 days by default) after the execution ends. Before
any output arrives, and after it is collected, the body is empty with status 200.
On Cloud Run and Cloud Build, a line Cloud Logging delivers late is stored
where it arrives, after lines printed later; see
[Cloud Run](providers/cloud-run.md#output).

Offsets count from the first byte the task printed, whether or not the front
was dropped. The `Vagabond-Logs-Start` header says where in the output the
body begins.

| `offset` | Body | `Vagabond-Logs-Start` |
|---|---|---|
| `0` | All that is stored | `0`, or where what is kept begins |
| At or after the first byte kept | From `offset` on | `offset` |
| In output dropped past the ceiling | From the first byte kept on | The first byte kept |
| At or past the end | Empty | `offset` |

The body is read from the store one 256 KiB chunk at a time. A read that fails
before anything is written is answered with its error; one that fails later
ends the body early, and the server logs `reading stored output ended early`.

**Following.** With `follow=true`, the server sends what is stored from
`offset`, then reads the record and the store again every second, sending
output as it is stored and flushing each write. Headers go out with the first
output.

- The response ends once the output is complete: after a read made once the
  record was terminal, which the runner writes only after the last of the
  output is stored. A follow of an ended execution is a plain read.
- It also ends when the client disconnects or the server begins shutting
  down. A response that ends before the client has seen the execution end is
  asked for again with `offset` set to the bytes received.
- Output dropped past the ceiling after the body began ends the response, so
  the client asks again and is told where the output now begins.

Errors: 400 (malformed ID; `offset "<value>" is not a whole number of at least zero`), 404, 503.

### Cancel an execution

`DELETE /v1/execution/{id}`

Cancels the execution's whole dispatch: the run stops its tasks and ends
`unanswered`. Only the server holding the dispatch calls the provider.

| Execution | Effect |
|---|---|
| Terminal (`succeeded`, `failed`, `cancelled`) | Nothing; returns the record |
| Its dispatch is held by this server | Cancels the dispatch at once. Returns the record as read before cancelling |
| Otherwise (dispatch held by another server, or by none) | Records the request on the dispatch, keeping the first request's time, writes a `stopping` dispatch event, and returns the record unchanged. The holder hears the event and stops the run at once, or at its next lease renewal, within 20 s, if the notice was lost; a dispatch no server holds is cancelled by the server that claims it |

| Parameter | In | Description |
|---|---|---|
| `id` | path | Execution ID |

Response: [`Execution`](#execution-object). Read it again, or its dispatch, to
see the final state: `cancelled`, once the holder has stopped it at the
provider. See [dispatch](dispatch.md#cancellation).

Errors:

| Status | Cause |
|---|---|
| 400 | Malformed ID |
| 404 | No such execution |
| 500 | `requesting the cancel of <dispatch-id>: <error>`, a store error other than an unreachable store |
| 503 | Store unreachable |

```bash
curl -s http://127.0.0.1:4747/v1/execution/0192a4c8-8a01-7c55-a1b2-c3d4e5f60718
curl -s http://127.0.0.1:4747/v1/execution/0192a4c8-8a01-7c55-a1b2-c3d4e5f60718/logs
curl -sN 'http://127.0.0.1:4747/v1/execution/0192a4c8-8a01-7c55-a1b2-c3d4e5f60718/logs?follow=true'
curl -s 'http://127.0.0.1:4747/v1/execution/0192a4c8-8a01-7c55-a1b2-c3d4e5f60718/logs?offset=4096'
curl -s -X DELETE http://127.0.0.1:4747/v1/execution/0192a4c8-8a01-7c55-a1b2-c3d4e5f60718
```

## Events

### Stream events

`GET /v1/event/stream`

The namespace's events as the store writes them, as newline-delimited JSON
(`application/x-ndjson`), one object per line, until the client disconnects or
the server begins shutting down. Each change below writes one event in the
same transaction as the change itself:

| Topic | Key | Written when | State |
|---|---|---|---|
| `job` | The job's name | A register that makes a new version; a stop; a purge | `registered`, `stopped`, `purged` |
| `dispatch` | Dispatch ID | A run starts; someone asks to stop it; it ends | `running`; `stopping` once per stop request while it runs; then `succeeded`, `failed` or `unanswered` |
| `execution` | Execution ID | An execution is created; its state changes | `pending`, then each state it reaches; see [Execution object](#execution-object) |
| `deployment` | Deployment ID | A deployment is created; its state changes; it is deleted | `deploying`, `ready`, `failed`, `removing`; `removed` once deleted |

A register of unchanged source, and a save that only moves an execution's
output or billing along, write nothing.

| Parameter | In | Default | Description |
|---|---|---|---|
| `namespace` | query | `default` | See [Namespaces](#namespaces) |
| `topic` | query | Every topic | Only these topics, comma-separated |
| `job` | query | Every job | Only the job's events |
| `index` | query | The head | Send the events after this index; `0` sends every event still kept. Without it, only events written after the request |

**Event object:**

| Field | Description |
|---|---|
| `Index` | Position in the store's one sequence of events, across every namespace, from 1 |
| `Time` | When the store wrote it, UTC |
| `Topic` | `job`, `dispatch`, `execution` or `deployment` |
| `Namespace`, `Job`, `JobVersion` | What the event belongs to. A run of a job file has version 0 |
| `Key` | The dispatch, execution or deployment ID, or the job's name |
| `Task` | An execution's task; omitted otherwise |
| `Provider` | Where an execution ran or a deployment is; omitted for jobs and dispatches |
| `Node` | The agent node an execution runs on; omitted off agent pools and for other topics |
| `DispatchID` | The dispatch an execution belongs to; omitted otherwise |
| `Meta` | The metadata a dispatch's tasks saw, a [secret](job-specification.md#secret-metadata) key's value reading `[redacted]`, as [Read a dispatch](#read-a-dispatch) answers it; on its `running` event only, and omitted when there is none |
| `State` | The state reached |
| `Detail` | Why a dispatch, execution or deployment failed; omitted otherwise |

```json
{"Index":4182,"Time":"2026-12-17T14:02:41.07Z","Topic":"dispatch","Namespace":"default","Job":"build","JobVersion":3,"Key":"01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70","Meta":{"ref":"main","repo":"https://github.com/afreidah/vagabond"},"State":"running"}
{"Index":4183,"Time":"2026-12-17T14:02:41.11Z","Topic":"execution","Namespace":"default","Job":"build","JobVersion":3,"Key":"01a27c5e-03b2-7e14-9c3a-5d8f1b2e4a60","Task":"compile","Provider":"homelab","Node":"box-1","DispatchID":"01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70","State":"pending"}
```

**Order.** Indexes follow the order the store committed the changes, without
gaps: each transaction that writes events advances one counter row, so the
next waits for it to commit. Every server reads the same table, so a stream on
any server sends what every server wrote, in the same order. A stream skips
the indexes of events it does not pick, other namespaces' included.

**Delivery.**

- The server reads the table as soon as it hears of an event the stream
  picks, up to 1000 events at a time. It hears of an event written on itself
  once it is saved, and of one written on another server when that server
  sends it on ([Joining peers](background-services.md#joining-peers)). A
  client behind catches up in reads of 1000, without a wait between them.
- A stream also reads the table after 10 seconds without hearing anything, in
  case a notice was lost, and sends `{}` if it has still sent nothing for 10
  seconds, so a proxy that closes idle connections leaves it open. A client
  skips a line with no `Index`.
- A read that fails while the stream is open is tried again at the next
  notice, or 10 seconds later.
- To resume after a disconnect, ask again with `index` set to the last `Index`
  received. Nothing still kept is missed.

**Retention.** Garbage collection deletes events older than `event_retention`
(7 days by default), oldest first; see
[Background services](background-services.md#garbage-collection). A request
whose `index` is before the oldest event kept is refused with 410, since the
events after it are gone. A stream that falls that far behind while open
ends, and asking again is refused the same way. Ask again without `index`, or
with `index=0` for everything still kept.

Errors are answered before the stream begins:

| Status | Cause |
|---|---|
| 400 | `unknown topic "<topic>": valid topics are job, dispatch, execution, deployment`; `index "<value>" is not a whole number of at least zero` |
| 403 | The token cannot read the namespace |
| 410 | `events after index <n> were collected; the oldest kept is <m>` |
| 503 | Store unreachable |

```bash
curl -sN http://127.0.0.1:4747/v1/event/stream
curl -sN 'http://127.0.0.1:4747/v1/event/stream?topic=dispatch,execution&job=build'
curl -sN 'http://127.0.0.1:4747/v1/event/stream?index=4182'
```

## Nodes

### List nodes

`GET /v1/nodes`

Every [agent](agent.md) node connected now to this server or to a server it
has [joined](deployment.md#multiple-servers), sorted by name. Held in server
memory: a node disappears when its connection closes, or when the server
holding it leaves. A node on another server shows as that server last
reported it, up to a second old. An empty list is `[]`.

Response, `[]NodeListStub`:

```json
[
  {
    "Name": "rack-01",
    "Pool": "homelab",
    "Server": "server:vagabond-1:1",
    "Address": "10.0.0.21:51844",
    "Labels": { "zone": "basement" },
    "Architecture": "amd64",
    "CPU": 4000,
    "Memory": 8192,
    "UsedCPU": 1000,
    "UsedMemory": 2048,
    "Executors": [ "containerd", "firecracker" ],
    "Unavailable": {
      "firecracker": "asking containerd at /run/containerd/containerd.sock for its plugins: ... timeout"
    },
    "Version": "0.4.0",
    "Executions": 2,
    "Connected": "2026-09-28T09:00:12Z",
    "Disabled": {
      "At": "2026-09-28T09:30:00Z",
      "By": "alice",
      "Deadline": "2026-09-28T10:30:00Z"
    }
  }
]
```

| Field | Description |
|---|---|
| `Name` | Node name the agent registered |
| `Pool` | Pool the node joins |
| `Server` | Name of the server the agent is connected to, `server:<hostname>:<pid>` |
| `Address` | Remote address of the agent's connection |
| `Labels` | Labels the agent reported |
| `Architecture` | CPU architecture |
| `CPU` | Millicores the agent may use |
| `Memory` | MiB the agent may use |
| `UsedCPU`, `UsedMemory` | What the node's running workloads take, their declared size and their executor's overhead, as last reported, plus the reservations held by the server it is connected to |
| `Executors` | What the node runs workloads with: `containerd`, and `firecracker` with `-firecracker` |
| `Unavailable` | Present only when the agent cannot reach one of `Executors`: each such executor, with the error its last check failed with. It takes no new work until it answers again ([Executor health](agent.md#executor-health)) |
| `Version` | Agent version |
| `Executions` | Workloads running on the node, as last reported |
| `Connected` | When the current connection was established |
| `Disabled` | Set only when an operator [disabled](#disable-and-enable-a-node) or [drained](#drain-a-node) the node: `At` and `By` as on a [provider](#list-providers), and `Deadline`, set by a drain, when workloads still running are cancelled |

Errors: none specific; the route does not touch the store.

```bash
curl -s http://127.0.0.1:4747/v1/nodes
```

### Disable and enable a node

`POST /v1/node/{name}/disable`, `POST /v1/node/{name}/enable`

Disabling stops new work going to an agent node. Admission rejects the node as
`node-disabled`, in plans and in dispatches, including the retries of
dispatches already running; the rest of its pool still takes work. Workloads
already running on it are left to finish. Enabling it lets new work go there
again and ends a [drain](#drain-a-node).

The node must be connected to this server or to one it has joined. The change
is written to the store
under the node's name, so it survives the agent reconnecting and the server
restarting, and applies to every server sharing the store: this one before
answering, the others within 5 seconds.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Node name |

No body. `At` and `By` are as for a [provider](#disable-and-enable-a-provider).
Disabling a node that is already disabled keeps its first `At` and `By`, and
any drain's `Deadline`.

Response: the node's [`NodeListStub`](#list-nodes) after the change.

| Status | When |
|---|---|
| 403 | On a server with tokens, the token is not a management token |
| 404 | No node named `name` is connected to this server or to one it has joined |
| 503 | The store is unreachable; nothing changed |

Each change is logged at `info` as `node disabled` or `node enabled`, with the
node and `by`.

```bash
curl -s -X POST http://127.0.0.1:4747/v1/node/rack-01/disable
curl -s -X POST http://127.0.0.1:4747/v1/node/rack-01/enable
```

### Drain a node

`POST /v1/node/{name}/drain`

Disables the node as [disable](#disable-and-enable-a-node) does and sets
`Deadline` to `deadline` after the request. From then on, the answer to each of
the node's reports, every 10 seconds, names the workloads to cancel: those
whose executions have not ended and were not released. A cancelled workload
ends `cancelled`, which the server takes as the provider giving no answer, so
its job takes its next attempt elsewhere when its
[`retry`](job-specification.md#retry-block) block sets `reroute = true`.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Node name |
| `deadline` | query | How long the node's workloads have to finish, a Go duration such as `30m`. Default `1h`; `0` cancels them at the next report |

Draining a node again replaces `Deadline` and keeps the first `At` and `By`.

Response: the node's [`NodeListStub`](#list-nodes) after the change.

| Status | When |
|---|---|
| 400 | `deadline` does not parse or is negative |
| 403 | On a server with tokens, the token is not a management token |
| 404 | No node named `name` is connected to this server or to one it has joined |
| 503 | The store is unreachable; nothing changed |

Logged at `info` as `node drained`, with the node, `by` and `deadline`.

```bash
curl -s -X POST 'http://127.0.0.1:4747/v1/node/rack-01/drain?deadline=30m'
```

## Providers

### List providers

`GET /v1/providers`

Every provider the server is configured with, sorted by name, and how much of
each [quota pool](quotas.md) it has used this period. No provider is contacted:
usage comes from the ledger's [snapshot](quotas.md#usage-snapshot), and
`Refreshed` says when that was read.

Figures are provider totals across every namespace. `Used` counts settled
charges plus what running executions have reserved, at their declared resources
for their full timeout.

Response, `ProviderList`:

```json
{
  "Refreshed": "2026-11-05T14:02:11Z",
  "Providers": [
    {
      "Name": "gcp-cloud-run",
      "Tier": 0,
      "Enabled": true,
      "Healthy": true,
      "Meta": {
        "groups": "free,us",
        "region": "us-central1"
      },
      "Pools": [
        {
          "Name": "cpu",
          "Meter": "cpu_seconds",
          "Unit": "vCPU-seconds",
          "Period": "monthly",
          "Used": 1179.5,
          "Limit": 192000,
          "FreePercent": 99
        }
      ]
    },
    {
      "Name": "homelab",
      "Tier": 1,
      "Enabled": true,
      "Healthy": true,
      "Pools": []
    }
  ]
}
```

| Field | Description |
|---|---|
| `Refreshed` | When the usage shown was last read from the store |
| `Providers[].Name` | Provider label |
| `Providers[].Tier` | Operator's preference, lower first |
| `Providers[].Enabled` | Whether it can take work: `false` when its configuration has `enabled = false` or an operator [disabled](#disable-and-enable-a-provider) it |
| `Providers[].Disabled` | Set only when an operator disabled it through the API: `At`, when, and `By`, the name of their token or, on a server without tokens, the common name on their client certificate (`""` when they presented neither) |
| `Providers[].Healthy` | Whether it answered its last capability refresh; for a `containerd` or `firecracker` provider, whether any node is connected now |
| `Providers[].Meta` | Its [`meta` block](configuration.md#meta-block), which constraints match as `provider.meta.<key>`; omitted when it has none |
| `Providers[].Pools` | Its quota pools; `[]` when it declares none |
| `Pools[].Name` | Pool name |
| `Pools[].Meter` | What the pool counts: `executions`, `gb_seconds`, `cpu_seconds` or `seconds` |
| `Pools[].Unit` | The unit `Used` and `Limit` are in: `executions`, `GB-seconds`, `vCPU-seconds` or `seconds` |
| `Pools[].Period` | When it resets: `daily` or `monthly` |
| `Pools[].Used` | Charged this period, in the meter's unit |
| `Pools[].Limit` | The pool's limit, in the meter's unit |
| `Pools[].FreePercent` | Whole percent left, rounded down; `0` when `Used` passes `Limit` |

`Used` and `Limit` are for display. The ledger counts in whole base units, so a
figure here can differ from the stored value by rounding.

Errors: none specific; the route does not touch the store.

```bash
curl -s http://127.0.0.1:4747/v1/providers
```

### Disable and enable a provider

`POST /v1/provider/{name}/disable`, `POST /v1/provider/{name}/enable`

Disabling stops new work going to a provider without editing the
configuration. Admission rejects it as `provider-disabled`, in plans and in
dispatches, including the retries of dispatches already running. Executions
already running on it are left to finish. Enabling it lets new work go there
again.

The change is written to the store, so it survives a restart and applies to
every server sharing the store. The server that took the request applies it
before answering; the others read the store every 5 seconds. Capability
refreshes keep checking a disabled provider, so its health is current the
moment it is enabled.

| Parameter | In | Description |
|---|---|---|
| `name` | path | Provider label |

No body. `At` is when the server took the request. `By` is the name of the
token the request carried or, on a server without tokens, the common name on
the client certificate it presented, `""` when it presented neither. Disabling
a provider that is already disabled keeps its first `At` and `By`.

Response: the provider's [`ProviderListStub`](#list-providers) after the change.

```json
{
  "Name": "gcp-cloud-run",
  "Tier": 0,
  "Enabled": false,
  "Disabled": { "At": "2026-11-21T10:00:00Z", "By": "alice" },
  "Healthy": true,
  "Pools": []
}
```

| Status | When |
|---|---|
| 403 | On a server with tokens, the token is not a management token |
| 404 | No provider is configured under `name` |
| 409 | `enable` on a provider its configuration turns off with `enabled = false`; only the configuration can turn it on |
| 503 | The store is unreachable; nothing changed |

Each change is logged at `info` with the provider and `by`.

```bash
curl -s -X POST http://127.0.0.1:4747/v1/provider/gcp-cloud-run/disable
curl -s -X POST http://127.0.0.1:4747/v1/provider/gcp-cloud-run/enable
```

## System

### Collect garbage

`POST /v1/system/gc`

Runs the server's hourly garbage collection at once, in every namespace,
under its configured retention: deletes the output of executions that ended
more than `log_retention` ago, then every dispatch done more than
`execution_retention` ago, with its executions and any output they still
have, then every event written more than `event_retention` ago, then, on a
server with a [`cache` block](configuration.md#cache-block), every cache
saved more than its `max_age` ago. A dispatch still running, or with an
execution still releasing, is never deleted. See
[Background services](background-services.md#garbage-collection).

No body. Response: how many executions lost their output (`Logs`), how many
dispatches were deleted (`Dispatches`) with how many executions
(`Executions`), and how many events (`Events`) and caches (`Caches`) were
deleted. `Caches` is `0` on a server without a `cache` block.

```json
{
  "Logs": 12,
  "Dispatches": 3,
  "Executions": 4,
  "Events": 5120,
  "Caches": 2
}
```

| Status | When |
|---|---|
| 403 | On a server with tokens, the token is not a management token |
| 500 | The cache bucket could not be listed, or a cache in it deleted; what the store and the bucket could delete was deleted |
| 503 | The store is unreachable; no record was deleted, and the bucket was still pruned |

A pass that deleted anything from the store is logged at `info` as
`collected old executions`, with the four counts, and one that deleted
caches as `deleted old caches`, with `count`.

```bash
curl -s -X POST http://127.0.0.1:4747/v1/system/gc
```

## Health

### Read health

`GET /v1/health`

Whether the server can take new work. Pings the store with a 5 s timeout.

| Status | Store |
|---|---|
| 200 | Store answered |
| 503 | Store ping failed for any reason; the body is still `Health`, not the error body |

Response, `Health`:

```json
{
  "Store": "unreachable",
  "StoreError": "the store is unreachable: failed to connect to `user=vagabond database=vagabond`: 10.0.0.5:5432 (10.0.0.5): dial error: dial tcp 10.0.0.5:5432: connect: connection refused",
  "UsageRefreshed": "2026-09-28T14:02:30Z",
  "Running": 1
}
```

| Field | Description |
|---|---|
| `Store` | `ok` or `unreachable` |
| `StoreError` | Why the ping failed; omitted when `ok` |
| `UsageRefreshed` | When the usage snapshot plans are priced from was last read. Ages while the store is unreachable |
| `Running` | Dispatches this server holds, started or resumed here, until every one of their executions is released |

Use the status code for load balancer checks: a 503 server still answers plans
from its snapshot and finishes running dispatches, but refuses new ones.

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:4747/v1/health
```

### Read liveness

`GET /v1/health/live`

Whether the process is serving. Always 200 with `{}`, touching neither the
store nor any provider, so a supervisor restarts only a server that has
stopped answering, not one waiting out a database outage.

```bash
curl -s http://127.0.0.1:4747/v1/health/live
```

## Signing keys

### Read the signing keys

`GET /.well-known/jwks.json`

The public half of every key the server signs task identities with, as a JSON
Web Key Set (RFC 7517). Vault's JWT auth method reads it from its `jwks_url`
to verify the token a task logs in with
([Deployment: Reading secrets from Vault](deployment.md#reading-secrets-from-vault)),
and whoever else trusts the tokens reads it too. It needs no token, and no
client certificate even when the `tls` block names a `ca`, since those
readers present neither.

| Status | When |
|---|---|
| 200 | The server has read its keys |
| 503 | The server has not read its keys yet: `no signing key has been read yet`. The first read is made before the server serves, so this follows a store that failed that read, until the next read 10 minutes later |

Response, a JWK Set (`n` shortened):

```json
{
  "keys": [
    {
      "use": "sig",
      "kty": "RSA",
      "kid": "Q8wD1pXr7c3mJ0bV2nYtK5hL9sF4gA6eU1iO3zW8xRk",
      "alg": "RS256",
      "n": "xjlCRBqkOgq...hL2pQ",
      "e": "AQAB"
    }
  ]
}
```

| Field | Description |
|---|---|
| `keys` | Every key the server last read from the store, newest first. Two or more while a rotated key's tokens may still be live |
| `kid` | The key's ID, its RFC 7638 thumbprint; each token names the key that signed it in its `kid` header |
| `kty`, `alg`, `use` | Always `RSA`, `RS256` and `sig` |
| `n`, `e` | The RSA-2048 public key |

- The body is the keys as read at startup and every 10 minutes since, the
  same on every server sharing the store once each has read them. A store
  outage keeps the keys last read.
- Rotation and the token's claims:
  [Architecture: Workload identity](architecture.md#workload-identity).

```bash
curl -s --cacert /etc/vagabond/ca.crt https://vagabond.internal:4747/.well-known/jwks.json
```

### Read the discovery document

`GET /.well-known/openid-configuration`

The OpenID Connect discovery document for the server's `oidc_issuer`
([Configuration: `server` block](configuration.md#server-block)): where the
signing keys are and how tokens are signed. A cloud's workload identity
federation reads it to trust the tokens tasks are handed by their
[`identity` blocks](job-specification.md#identity-block). Vault needs only
the key set. It takes no token and no certificate, as the key set does.

| Status | When |
|---|---|
| 200 | The configuration sets `oidc_issuer` |
| 404 | It does not: `this server answers no discovery: its configuration sets no oidc_issuer` |

Response:

```json
{
  "issuer": "https://vagabond.example.com",
  "jwks_uri": "https://vagabond.example.com/.well-known/jwks.json",
  "id_token_signing_alg_values_supported": ["RS256"],
  "response_types_supported": ["id_token"],
  "subject_types_supported": ["public"]
}
```

| Field | Description |
|---|---|
| `issuer` | `oidc_issuer` without a trailing `/`, as every token names it in `iss` |
| `jwks_uri` | The issuer and `/.well-known/jwks.json` |
| `id_token_signing_alg_values_supported` | Always `RS256` |
| `response_types_supported`, `subject_types_supported` | Always `id_token` and `public`, which the discovery spec requires; the server issues tokens only to tasks |

```bash
curl -s https://vagabond.example.com/.well-known/openid-configuration
```

## Authentication

A server whose configuration declares [`token` blocks](configuration.md#token-block)
requires one of them on every route but `/v1/health`, `/v1/health/live` and
the `/.well-known` routes. The secret goes in either header:

| Header | Form |
|---|---|
| `X-Vagabond-Token` | `X-Vagabond-Token: <secret>`. Read first |
| `Authorization` | `Authorization: Bearer <secret>`; the scheme is matched in any case |

```bash
curl -s -H "X-Vagabond-Token: $VAGABOND_TOKEN" http://127.0.0.1:4747/v1/jobs
curl -s -H "Authorization: Bearer $VAGABOND_TOKEN" http://127.0.0.1:4747/v1/providers
```

Each route needs one level of access, listed in [Routes](#routes):

| Access | Granted to |
|---|---|
| any token | Every token the server accepts |
| read | A token with `read` or `write` in the namespace, or a management token |
| write | A token with `write` in the namespace, or a management token |
| management | A management token |

| Check | When | Refusal |
|---|---|---|
| The token is one the server accepts | Before the route runs | 401 |
| A management token, where the route needs one | Before the route runs | 403 `token "ci" is not a management token` |
| Read or write in the namespace | Once the route knows its namespace | 403 `token "ci" has no write access to namespace "default"` |

The namespace checked:

| Route | Namespace |
|---|---|
| Job routes, `GET /v1/dispatches`, `GET /v1/executions` and `GET /v1/event/stream` | The one the request resolves to; see [Namespaces](#namespaces) |
| `GET` and `DELETE /v1/dispatch/{id}` | The dispatch's |
| `GET` and `DELETE /v1/execution/{id}`, `GET /v1/execution/{id}/logs` | The execution's |

- A route checks the namespace once it knows it. A job file is read first, so
  an invalid one is a 400 even for a token that may not write there, and an ID
  no record has is a 404 for any token.
- A request's secret is compared, as a SHA-256 digest in constant time, with
  every token's, so how long the server takes to answer says nothing about a
  guess. No secret is logged; the token's name is.
- With client certificates as well ([TLS](#tls)), a request needs both. The
  certificate is checked first, and the token decides what the request may do.
- Every request to a write or management route, and every 401 and 403 on any
  route, is written to the server's [audit log](logging.md#audit-log) with
  the token's name.

## TLS

A `tls` block in the `server` block serves the API over HTTPS, and with a `ca`
requires a client certificate:

```hcl
server {
  bind = "0.0.0.0:4747"

  tls {
    cert = "/etc/vagabond/server.crt"    # PEM certificate, chain included
    key  = "/etc/vagabond/server.key"    # PEM private key
    ca   = "/etc/vagabond/clients-ca.pem" # optional: CA client certificates chain to
  }
}
```

- `cert` and `key` are required. Minimum protocol TLS 1.3.
- The files are loaded once at startup. A missing or mismatched pair stops the
  server with `loading the certificate <cert>: <error>`; an unreadable `ca`
  with `loading the CA from <path>: <error>`.
- `ca` is a PEM file of one or more certificates, or a directory of them.

With `ca`:

| Client | Result |
|---|---|
| Certificate that chains to `ca` | Every route |
| No certificate | `GET /v1/health`, `GET /v1/health/live`, `GET /.well-known/jwks.json` and `GET /.well-known/openid-configuration` only; every other route answers 401 |
| Certificate that does not chain to `ca`, or is expired | The handshake fails; no route answers, health included |

- The health routes are exempt so load balancers, supervisors and service
  checks can probe the server without a certificate, and the `/.well-known`
  routes so Vault and clouds can read the signing keys, presenting none.
- Any verified certificate is accepted; its subject is not checked. Issue API
  client certificates from a CA of their own, not `agent_tls`'s: the agent
  listener registers a node under any certificate its CA signed. See
  [Deployment](deployment.md#network-exposure).

Without `ca` no client certificate is requested. Without the block the API is
plain HTTP.

```bash
curl -s --cacert /etc/vagabond/ca.crt https://vagabond.internal:4747/v1/health
curl -s --cacert /etc/vagabond/ca.crt --cert ci.pem --key ci-key.pem https://vagabond.internal:4747/v1/jobs
```

## Service proxy

A `proxy` block in the `server` block opens a second HTTP listener, apart
from the API, that takes requests for [services](services.md). Each request
is matched to a service by its host and sent to a ready deployment of it, the
best-ranked provider first. The response is the service's own; the proxy
answers by itself only when it cannot send the request on. The listener
serves no `/v1` route.

```hcl
server {
  proxy {
    bind   = "0.0.0.0:4750"              # default
    domain = "svc.example.com"           # optional
    tls {
      cert = "/etc/vagabond/proxy.crt"
      key  = "/etc/vagabond/proxy.key"
    }
  }
}
```

| Setting | Effect |
|---|---|
| No `proxy` block | No listener. Services are still deployed, but nothing answers at their hostnames |
| `bind` | Where the proxy listens. Default `0.0.0.0:4750`, every interface: callers come from anywhere, and the proxy checks a `token` service's callers by their token |
| `domain` | Every service also answers at `<job>.<namespace>.<domain>`. Without it, a service answers only at the `hostnames` it declares |
| `tls` | `cert` and `key` serve HTTPS, TLS 1.3 at least, reloaded on `SIGHUP` with the other pairs. No client certificate is asked for, and a `ca` here is refused with `Unused proxy CA`. Without the block the proxy serves plain HTTP, for a load balancer in front to end TLS |

A request's `Host` is matched without its port or a trailing dot, in lower
case. Routes are built from the store every 2 s, so a change made through
any server, a service registered or stopped or a deployment become `ready` or
removed, reaches every proxy within 2 s. A hostname two services claim goes
to the first by namespace, then by name.

The proxy's own answers, each a `text/plain` body:

| Status | Body | When |
|---|---|---|
| 404 | `No service answers at <host>.` | No service that is registered and not stopped answers at the host |
| 401 | `Service <name> takes requests carrying a token with read on namespace <namespace> in X-Vagabond-Token.` | A `token` service, and `X-Vagabond-Token` is missing or carries a secret the server does not accept. On a server that declares no `token` blocks, every request to a `token` service |
| 403 | The same | The token has no `read` or `write` in the service's namespace and is not a management token |
| 502 | `Service <name> failed to answer.` | A provider failed before answering a request that has a body, which cannot be sent twice |
| 503 | `No provider can answer for service <name> now.` | No deployment of the service is `ready`, or every provider with one refused the request or failed |

- `access = "token"`, the default, reads the token from `X-Vagabond-Token`
  only. `Authorization` is passed to the service untouched, for its own use.
- `X-Vagabond-Token` is removed before the request is sent on, for a
  `public` service too, so a service never sees a Vagabond secret.
- Each refresh ranks the providers with a `ready` deployment as admission
  does, charging the service one block: a minute of instance time for each of
  its `max_instances`, and `concurrency` x `max_instances` requests
  ([Metering](services.md#metering)). A provider whose pools cannot hold one
  more block, by the usage snapshot, is left out of the route until they can,
  and one admission rejects for any other reason is left out too.
- A provider whose quota pools refuse the proxy a block when it reserves one
  is skipped, and left out for 15 s. A provider that fails before answering,
  because no instance could start or the connection failed, passes a request
  with no body to the next provider.
- Once a response's headers arrive, it is passed through unchanged, streamed
  as it comes, and an upgraded connection such as a WebSocket is carried
  both ways. The service sees the `Host` the caller sent, with
  `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` set.
- While the store is unreachable the proxy keeps the routes it last built. A
  provider with quota pools then takes requests only while the block it holds
  has room, since no new block can be reserved.
- A server reaches only the agent nodes connected to it, so its proxy starts
  and reaches a `containerd` or `firecracker` provider's instances only on
  those nodes.
- A failed attempt is logged at warn as
  `a provider failed to answer for a service`, with `namespace`, `service`,
  `provider` and `error`. Requests are counted in the
  `vagabond_proxy_*` metrics ([Telemetry](telemetry.md)) and traced, one span
  per request named `proxy <service>.<namespace>`, but not logged one by one.

```bash
# A token service, at the name the domain gives it
curl -s -H "X-Vagabond-Token: $VAGABOND_TOKEN" https://reports.default.svc.example.com/
# A public service, at a hostname it declares
curl -s https://thumbs.example.com/healthz
```

## Go client

`internal/api` has a client with one method per `/v1` route, taking and
returning the types above. It has none for the `/.well-known` routes, which
only what trusts the tokens reads.

```go
client, err := api.NewClient("vagabond.internal:4747", nil, os.Getenv("VAGABOND_TOKEN"))
if err != nil {
	return err
}

started, err := client.Dispatch(ctx, "default", "build", map[string]string{"commit": "4f1c2ab"})
if failure, ok := errors.AsType[*api.ResponseError](err); ok {
	fmt.Println(failure.Status, failure.Body.Error, len(failure.Body.Diagnostics))
}
```

**Constructor:** `NewClient(address string, tlsConfig *tls.Config, token string) (*Client, error)`.
The client has a pooled transport of its own (`go-cleanhttp`), not
`http.DefaultClient`'s.

| Input | Behaviour |
|---|---|
| `address` empty | `api.DefaultAddress`, `http://127.0.0.1:4747` |
| `address` without `://` | Prefixed with `http://`; pass `https://...` for TLS |
| `address` unparseable | Error `server address "<addr>": <error>` |
| `tlsConfig` nil | Default TLS for an `https://` address: the system's roots, no client certificate |
| `tlsConfig` set | Used for the connection: a private CA, a client certificate. An empty `ServerName` is the address's host |
| `tlsConfig` set with an `http://` address | Error `server address "<addr>": TLS options need an https:// address` |
| `token` empty | No token is sent |
| `token` set | Sent in `X-Vagabond-Token` on every request, retries and output streams included |

```go
cfg, err := tlsconfig.Client("/etc/vagabond/ca.pem", "ci.pem", "ci-key.pem", "")
if err != nil {
	return err
}

client, err := api.NewClient("https://vagabond.internal:4747", cfg, "")
```

The client does not read environment variables. The CLI passes `-address`,
`-token` and the `-tls-*` flags, defaulting to `$VAGABOND_ADDR`,
`$VAGABOND_TOKEN` and `$VAGABOND_TLS_*`; see
[CLI](cli.md#connecting-to-the-server).

**Retrying:** `client.Retrying(api.Retries)` returns a copy that retries a GET
the server did not answer, or answered `429`, `502`, `503` or `504`, through
`go-retryablehttp`. Any other method is retried only on a `503` with
`Retry-After`, a [refusal](#retries); one that got no answer may have run, so
it is not sent again. `job run` and `job dispatch` send their run and read it
this way, and `execution logs -f` its reads.

| `Retries` field | Meaning |
|---|---|
| `Wait` | First wait, doubling per retry; a `429` or `503` with `Retry-After` waits that long instead |
| `MaxWait` | Ceiling on every doubled wait |
| `Attempts` | Retries after the first try |
| `Retrying` | Called before a request's first retry, when set |

`api.DefaultRetries` is 1s doubling to 15s, 10 retries: about two minutes, or
50 seconds of `Retry-After: 5`.
Transport errors a retry cannot change are not retried: an untrusted
certificate, a bad scheme or header, too many redirects. The last answer comes
back as any answer would, so a final `503` is still a `*ResponseError`.
`api.Unanswered(err)` reports whether an error is one of those a retrying
client retries: a connection failure, or one of those four statuses.

**Methods:**

| Method | Route |
|---|---|
| `Register(ctx, namespace, source)` | `POST /v1/jobs` |
| `Jobs(ctx, namespace)` | `GET /v1/jobs` |
| `JobStatus(ctx, namespace, name)` | `GET /v1/job/{name}` |
| `JobSource(ctx, namespace, name, version)` | `GET /v1/job/{name}/source`; `version` 0 is not sent |
| `StopJob(ctx, namespace, name, purge)` | `DELETE /v1/job/{name}`, with `?purge=true` when `purge` is set |
| `Dispatch(ctx, namespace, name, meta)` | `POST /v1/job/{name}/dispatch` |
| `Run(ctx, namespace, source, meta)` | `POST /v1/jobs/run` |
| `Plan(ctx, namespace, PlanRequest)` | `POST /v1/jobs/plan` |
| `ListDispatches(ctx, namespace, DispatchFilter)` | `GET /v1/dispatches`; a filter field left empty, or `Limit` 0, is not sent |
| `DispatchStatus(ctx, id)` | `GET /v1/dispatch/{id}` |
| `CancelDispatch(ctx, id)` | `DELETE /v1/dispatch/{id}` |
| `ListExecutions(ctx, namespace, ExecutionFilter)` | `GET /v1/executions`; a filter field left empty, or `Limit` 0, is not sent |
| `Execution(ctx, id)` | `GET /v1/execution/{id}` |
| `Logs(ctx, id, offset, w)` | `GET /v1/execution/{id}/logs?offset=`, copied to `w`, an `api.LogWriter` told through `StartsAt` where the body begins when that is past `offset` |
| `FollowLogs(ctx, id, offset, w)` | `GET /v1/execution/{id}/logs?follow=true&offset=`, copied to `w` as `Logs` does until the server ends the response. An error means it broke |
| `Cancel(ctx, id)` | `DELETE /v1/execution/{id}` |
| `OpenEvents(ctx, namespace, EventFilter)` | `GET /v1/event/stream`, returning an `*EventStream` once the server has answered, so every event written after it returns is sent. `Index` below 0 sends no `?index=`, starting at the head. `Next()` returns the next event, skipping heartbeats, and `io.EOF` when the server ends the stream; `Close()` ends it |
| `Nodes(ctx)` | `GET /v1/nodes` |
| `DisableNode(ctx, name)` | `POST /v1/node/{name}/disable` |
| `EnableNode(ctx, name)` | `POST /v1/node/{name}/enable` |
| `DrainNode(ctx, name, deadline)` | `POST /v1/node/{name}/drain?deadline=` |
| `Providers(ctx)` | `GET /v1/providers` |
| `DisableProvider(ctx, name)` | `POST /v1/provider/{name}/disable` |
| `EnableProvider(ctx, name)` | `POST /v1/provider/{name}/enable` |
| `CollectGarbage(ctx)` | `POST /v1/system/gc` |
| `Health(ctx)` | `GET /v1/health` |
| `Address()` | The server's address, as the client parsed it |

An empty `namespace` sends no `?namespace=`, so the server applies its default.
A method that fails returns a nil result beside the error.

**Errors:**

| Case | Error |
|---|---|
| Non-2xx response | `*api.ResponseError` with `Status` and the decoded `Body` (`api.Error`, diagnostics included). `Error()` returns `Body.Error`. A body that is not the JSON error, such as a router 404 or 405, gives `Body.Error` as the status line, e.g. `405 Method Not Allowed` |
| Connection failure | `contacting the server at <address>: <error>` |
| Undecodable 2xx body | `<METHOD> <path>: decoding the answer: <error>` |
| `Health` with 503 | Returns the decoded `*Health` and a `*ResponseError` whose `Body.Error` is `StoreError`. A 503 whose body is not a health report, as from a proxy, is a plain `*ResponseError` |
