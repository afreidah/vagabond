---
title: "Job Plugins"
seoTitle: "Job Plugins: Changing and Refusing Jobs Before They Run"
description: "gRPC servers a job passes through when it is registered, dispatched, run or planned: the mutate and validate hooks, what a plugin describes, when each hook is called and with which form of the job, patches kept per version, failure policies, and what plugins log and count."
weight: 250
---

A job plugin is a gRPC server outside Vagabond that sees a job before the
server accepts it. It takes one or both hooks:

- **mutate** changes the job: points an image at a mirror, fills in a default.
  The answer is an RFC 6902 JSON patch.
- **validate** refuses the job: a checkout from a repository nobody approved, a
  credential written into the job file. The answer is a list of violations.

Plugins are declared in [`job_plugin` blocks](configuration.md#job_plugin-block),
which say where each one listens and how it is called. Which hooks a plugin
takes, and for which operations, the plugin says itself. A plugin can be
written in any language gRPC supports;
[Writing a Job Plugin](https://vagabond.munchbox.cc/guides/writing-a-job-plugin/) walks through one in
Ruby, [`examples/job-plugins/guardrails`](https://github.com/afreidah/vagabond/tree/main/examples/job-plugins/guardrails).

```hcl
job_plugin "guardrails" {
  address = "127.0.0.1:9000"
}
```

## The protocol

The service is `vagabond.jobplugin.v1.JobPlugin`, defined in
[`jobplugin/v1/jobplugin.proto`](https://github.com/afreidah/vagabond/blob/main/jobplugin/v1/jobplugin.proto).
The server is the client; the plugin serves three methods:

| Method | Request | Response |
|---|---|---|
| `Describe` | `DescribeRequest`, empty | The plugin's name and version, the hooks it takes, and the operations it is called for |
| `Mutate` | `HookRequest` | A JSON patch against the job sent, and warnings |
| `Validate` | `HookRequest` | Violations, and warnings |

The server calls a plugin concurrently, so a plugin answers several calls at
once.

## Describing

The server calls `Describe` before its first hook call on each connection, and
again after the connection ends and is made anew, so a plugin restarted with
other hooks is asked again.

| Field | Description |
|---|---|
| `name`, `version` | For the server's log. The plugin's declared name, the `job_plugin` label, is what logs, metrics and refusals show for its calls |
| `hooks` | `HOOK_MUTATE`, `HOOK_VALIDATE`, or both. A plugin that names neither is never sent a job. A hook this server does not know is logged as a warning and ignored |
| `operations` | `OPERATION_REGISTER`, `OPERATION_DISPATCH`, `OPERATION_RUN`, `OPERATION_PLAN`. Empty means every operation |

The server logs `job plugin described` with what the plugin said. A
`Describe` that fails is a call with no usable answer
([Failures](#failures)), and is asked again on the next submission.

## When hooks are called

| Operation | The job a plugin is sent | Mutate | Validate |
|---|---|---|---|
| `register` | The job file as sent. In a parameterized job each `${meta.key}` stands as its own text, since the values arrive at dispatch | Yes, except for a parameterized job | Yes |
| `dispatch` | The registered version, with its stored patches applied and the dispatch's metadata filled in | Only a parameterized job | Yes |
| `run` | The job file sent, with its metadata filled in | Yes | Yes |
| `plan` | As for `dispatch` with `Name`, or `run` with `Source`. Nothing is registered or run | As for that operation | Yes |

- A job is changed once. A job that takes no metadata at dispatch is changed
  when it is registered, and its version keeps the change; a dispatch of it is
  only validated, against the rules as they stand then. A parameterized job
  holds its final values only at dispatch, so it is changed at each dispatch,
  and that change is used for that run alone.
- A periodic launch, a service deployment and the proxy call no plugin. Each
  reads the registered version with its stored patches applied, so a plugin
  that is down stops new submissions and nothing already registered.

## Stored versions

A registered version keeps the job file as sent and, beside it, each patch the
plugins answered, under its plugin's name. Every read of the version parses
the file and applies the patches in order.

- `vagabond job inspect` prints the file as sent. The changes are shown as
  warnings when the job is registered (see the plugin's `warnings`).
- The version's fingerprint covers the file and the patches. Registering the
  same file again, with the plugins answering the same patches, stores nothing
  new; a plugin that answers another patch, under a new rule, makes a new
  version.
- A stored patch that no longer applies to its file, such as after a Vagabond
  release that changes the job's JSON form, fails each launch of the version
  with `Job plugin "<name>"'s change no longer applies`. Registering the job
  again asks the plugins anew.

## Order

1. Every plugin taking `mutate` for the operation, in the order declared. Each
   is sent the job as the one before it left it.
2. Every plugin taking `validate` for the operation, in the order declared, on
   the job as the last mutate left it. Every one is asked, so a refusal lists
   every plugin's reasons.

A plugin whose `skip_namespaces` names the job's namespace is left out of both,
and is not described.

## The request

`Mutate` and `Validate` are sent a `HookRequest`:

| Field | Description |
|---|---|
| `operation` | `OPERATION_REGISTER`, `OPERATION_DISPATCH`, `OPERATION_RUN` or `OPERATION_PLAN` |
| `namespace` | The namespace the job goes to: its own, else the one the request named, else `default` |
| `caller` | The name of the [API token](configuration.md#token-block) the request carried, else the common name on its client certificate. Empty when there is neither |
| `job` | The job as `vagabond job validate -json` prints it, UTF-8 JSON in a `bytes` field ([Job specification: JSON form](job-specification.md#json-form)) |

Registering
[`lint.vagabond.hcl`](https://github.com/afreidah/vagabond/blob/main/examples/job-plugins/guardrails/lint.vagabond.hcl)
sends this `job`:

```json
{
  "name": "lint",
  "namespace": "ci",
  "task": [
    {
      "name": "golangci",
      "driver": "container",
      "source": {
        "type": "git",
        "repository": "https://github.com/afreidah/vagabond.git",
        "destination": "/workspace"
      },
      "working_directory": "/workspace",
      "resources": {
        "cpu": 1000,
        "memory": 2048
      },
      "config": {
        "args": ["run", "./..."],
        "image": "golangci/golangci-lint:v2.1"
      }
    }
  ]
}
```

A field the job file leaves unset is absent, not `null`. `meta` holds every
metadata value the tasks see, secret values included, and the `parameterized`
block marks which keys are secret. A plugin is trusted with them as the server
is: keep the request out of its logs.

## Mutate answers

| Field | Description |
|---|---|
| `patch` | An [RFC 6902](https://www.rfc-editor.org/rfc/rfc6902) JSON patch against the job sent: `add`, `remove`, `replace`, `move`, `copy` and `test` operations. Empty, or `[]`, for no change |
| `warnings` | Lines shown to the submitter, each prefixed `Job plugin "<name>": `, whether or not the patch changed anything |

The guardrails plugin's answer for `lint`:

```json
[
  {"op": "replace", "path": "/task/0/config/image", "value": "registry.internal:5000/golangci/golangci-lint:v2.1"},
  {"op": "add", "path": "/task/0/timeout", "value": "30m"}
]
```

- Paths name the JSON form's fields. A field the JSON form does not have, such
  as a misspelling, is refused rather than dropped.
- `-` appends to an array. A negative index is refused.
- `copy` operations may add at most 1 MiB to the job.
- A patch that is not JSON, not a patch, or does not apply to the job sent
  (a `test` that fails, a path that is not there) is a call with no usable
  answer ([Failures](#failures)).
- The changed job is loaded as a job file, so it is checked as one. A problem
  comes back to the submitter under the plugin's name, `Job plugin
  "guardrails" changed the job: Unknown driver in "lint" task "golangci"`,
  whatever the failure policy.
- A changed `name` or `namespace` is refused: `Job plugin "guardrails" moved
  the job`.

## Validate answers

| Field | Description |
|---|---|
| `violations` | One per reason to refuse the job, each a `code` and a `message`. None allows the job |
| `warnings` | As for mutate |

`code` is for scripts and dashboards, and stays the same across the plugin's
releases; `message` is for the submitter. A refusal fails the submission with
`400` and one diagnostic per violation, which the CLI prints as it prints a job
file's problems:

```
Error: Refused by job plugin "guardrails": Task build asks for private networks, which jobs in ci may not reach.

The plugin's code for this refusal is private-network.
```

## Warnings

Warnings from every plugin are returned with the register, dispatch, run and
plan responses, in `Warnings` ([API](api.md)), and the CLI prints each on
stderr before its other output:

```
Warning: Job plugin "guardrails": task golangci sets no timeout, so it is given 30m
```

## Failures

A call gets no usable answer when the plugin:

- cannot be reached, or answers with a gRPC error
- does not answer within its `timeout`, `5s` unless set
- answers `Mutate` with a patch that is not a patch or does not apply

| `failure_policy` | Result |
|---|---|
| `fail`, the default | The submission is refused with `503`: `job plugin "<name>" got no usable answer to its <describe, mutate or validate> call: ...` |
| `ignore` | The plugin is skipped for that call: the job goes on as it was, the server logs `job plugin skipped` at warn, and the submitter is warned `Job plugin "<name>" was skipped: ...` |

A refusal, and a changed job that does not load or was moved, fail the
submission under either policy.

While a plugin stays down under `fail`, nothing is registered, dispatched, run
or planned in the namespaces it covers. To let work through, set
`failure_policy = "ignore"` on it, or add the namespace to its
`skip_namespaces`, and restart the server.

## Transport

A plugin is sent every job submitted to the namespaces it covers, secret
metadata included. A plugin on loopback may be called in plain text; any other
address needs the block's `tls`, and the server calls it over mutual TLS:

- The server presents the `cert` and `key` as its client certificate, and
  verifies the plugin's certificate against `ca`, with the address's host as
  the name.
- The plugin should verify the server's certificate in turn, so only the
  server can send it jobs.

The pair is read again on `SIGHUP`
([Reloading](configuration.md#reloading)).

## What plugins log and count

| Kind | Name | Description |
|---|---|---|
| Span | `job_plugin.describe`, `job_plugin.mutate`, `job_plugin.validate` | One per call, a client span whose `peer.service` is the plugin's name |
| Metric | `vagabond_job_plugin_call_seconds{plugin, call}` | How long calls took |
| Metric | `vagabond_job_plugin_call_errors_total{plugin, call}` | Calls that got no usable answer, whatever the policy |
| Metric | `vagabond_job_plugin_refusals_total{plugin}` | Jobs a plugin refused |
| Log, info | `job plugin described` | With `plugin`, and the plugin's `plugin_name`, `plugin_version`, `hooks` and `operations` |
| Log, warn | `job plugin named a hook this server does not take` | With `plugin` and `hook` |
| Log, info | `job plugin refused the job` | With `plugin`, `operation`, `namespace`, `job` and `violations`, the number of reasons |
| Log, warn | `job plugin skipped` | A call under `ignore` that got no usable answer, with `plugin`, `call` and `error` |

Lines carry `component=submission` ([Logging](logging.md)), and the metrics are
listed with the rest in [Telemetry](telemetry.md#metrics).
