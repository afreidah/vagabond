---
title: "Command Line Interface"
linkTitle: "CLI"
seoTitle: "CLI Reference: Commands and Flags"
description: "Every vagabond command and flag: job, execution, dispatch, event, node, provider and system commands, the server and the agent, environment variables and exit codes."
weight: 220
---

One binary, `vagabond`, runs the server, the agent, and the commands that talk
to a server. Commands are grouped by noun (`job`, `execution`, `dispatch`,
`node`, `provider`) and take single-dash flags.

## Usage

```text
vagabond [-version] [-help] <command> [<args>]
```

```shell
$ vagabond -help
Usage: vagabond [-version] [-help] <command> [<args>]

Available commands are:
    agent            Run the agent that executes workloads on this node
    dispatch         Interact with dispatches
    event            Follow events
    execution        Interact with executions
    job              Interact with jobs
    node             Interact with agent nodes
    provider         Interact with providers
    server           Run the Vagabond server
    system           Interact with the server as a whole
```

| Command | Synopsis | Talks to a server |
|---|---|---|
| [`job validate`](#job-validate) | Check a job specification for errors | no |
| [`job plan`](#job-plan) | Show where a job would run, and why not elsewhere | yes |
| [`job run`](#job-run) | Run a job on the best available provider | yes |
| [`job register`](#job-register) | Store a job so it can be dispatched by name | yes |
| [`job dispatch`](#job-dispatch) | Run a registered job by name | yes |
| [`job status`](#job-status) | List registered jobs, or show one | yes |
| [`job stop`](#job-stop) | Deregister a job so it can no longer be dispatched | yes |
| [`job inspect`](#job-inspect) | Print the source of a registered job version | yes |
| [`job revert`](#job-revert) | Register an earlier version of a job again | yes |
| [`execution list`](#execution-list) | List recent executions | yes |
| [`execution status`](#execution-status) | Show one execution | yes |
| [`execution logs`](#execution-logs) | Print an execution's output | yes |
| [`dispatch list`](#dispatch-list) | List recent dispatches | yes |
| [`dispatch status`](#dispatch-status) | Show one dispatch and its executions | yes |
| [`dispatch cancel`](#dispatch-cancel) | Cancel a running dispatch | yes |
| [`event stream`](#event-stream) | Print events as they happen | yes |
| [`node status`](#node-status) | List the connected agent nodes | yes |
| [`node disable`](#node-disable-and-node-enable) | Stop new work going to a node | yes |
| [`node enable`](#node-disable-and-node-enable) | Let new work go to a disabled node | yes |
| [`node drain`](#node-drain) | Take a node out of service, stopping its workloads after a deadline | yes |
| [`provider status`](#provider-status) | List the providers and what each has left | yes |
| [`provider disable`](#provider-disable-and-provider-enable) | Stop new work going to a provider | yes |
| [`provider enable`](#provider-disable-and-provider-enable) | Let new work go to a disabled provider | yes |
| [`system gc`](#system-gc) | Delete old executions and caches now | yes |
| [`server`](#server) | Run the Vagabond server | runs one |
| [`agent`](#agent) | Run the agent that executes workloads on this node | dials one |

### Global flags

Given before the command.

| Flag | Description |
|---|---|
| `-help`, `-h`, `--help` | Print the command list. After a command, print that command's help |
| `-version`, `-v`, `--version` | Print the version and exit 0 |
| `-autocomplete-install` | Install shell completion for `vagabond` (bash, zsh, fish) |
| `-autocomplete-uninstall` | Remove shell completion |

```shell
$ vagabond -version
dev (2cbfbc9514fd)
```

The version is the release version, `dev` for a build without one, followed
by the first 12 characters of the commit when it is known.

### Flag and argument rules

- Flags use one dash: `-meta`, not `--meta`. Go's `flag` package also accepts
  two, but help and docs use one.
- Flags go after the command and before positional arguments. Parsing stops
  at the first positional argument, so
  `vagabond job run job.hcl -meta version=1` treats `-meta` as a second
  argument and fails with `This command takes one argument: <path>`.
- A flag given before the command prints, across two lines,
  `Invalid flags before the subcommand. If these flags are for` /
  `the subcommand, please put them after the subcommand.`, followed by the
  command's help.
- A namespace on its own (`vagabond job`) prints its help and exits 1.
- An unknown command prints the command list to stderr and exits 1.
- A path argument of `-` reads the job file from standard input.

### Shell completion

`vagabond -autocomplete-install` adds completion to bash, zsh and fish, from
the next shell on. It completes commands, every flag a command takes, and
these values:

| Where | Completes |
|---|---|
| `job validate`, `job run`, `job register` argument | `*.hcl` files, and directories on the way to them |
| `job plan` argument | `*.hcl` files and registered job names |
| `job dispatch`, `job status`, `job stop`, `job inspect`, `job revert` argument | Registered job names |
| `provider status`, `provider disable`, `provider enable` argument | Provider names |
| `node disable`, `node enable`, `node drain` argument | Connected node names |
| `execution status`, `execution logs` argument | The namespace's 20 most recent execution IDs |
| `dispatch status`, `dispatch cancel` argument | The namespace's 20 most recent dispatch IDs |
| `execution list -job`, `-provider`; `dispatch list -job`; `event stream -job` | Registered job names, provider names |
| `execution list -state`, `dispatch list -state` | The execution states, the dispatch states |
| `event stream -topic` | `job`, `dispatch`, `execution`, `deployment` |
| `-log-level` | `debug`, `info`, `warn`, `error` |
| `-config`, `-containerd`, `-tls-ca`, `-tls-cert`, `-tls-key` | Files |
| `-data-dir`, `-cni-path` | Directories |

```shell
$ vagabond job status <TAB>
docker-make  github-runner  go-make  static-analysis
$ vagabond execution list -state s<TAB>
submitted  succeeded
```

- Names and IDs come from the server the line names. The `-address`,
  `-token`, `-tls-*` and `-namespace` flags typed before the cursor apply,
  then their environment variables, as when the command runs. A command
  without `-namespace` lists in `$VAGABOND_NAMESPACE`, then `default`.
- A lookup waits at most 2 seconds. An unreachable server, a refused token or
  a TLS failure completes nothing, and nothing is printed at the prompt.

## Connecting to the server

Every command except `job validate`, `server` and `agent` calls the server's
[HTTP API](api.md). They share these flags, listed under "Client Options" in
each command's `-help` and left out of the flag tables below:

| Flag | Default | Description |
|---|---|---|
| `-address <addr>` | `$VAGABOND_ADDR`, then `http://127.0.0.1:4747` | Server API address |
| `-token <secret>` | `$VAGABOND_TOKEN` | API token, for a server that declares [`token` blocks](configuration.md#token-block) |
| `-tls-ca <path>` | `$VAGABOND_TLS_CA`, then the system's roots | CA file, or directory of them, the server's certificate must chain to |
| `-tls-cert <path>` | `$VAGABOND_TLS_CERT` | Client certificate, for a server whose `tls` block names a `ca` |
| `-tls-key <path>` | `$VAGABOND_TLS_KEY` | The client certificate's key |
| `-tls-server-name <name>` | `$VAGABOND_TLS_SERVER_NAME`, then the address's host | Name the server's certificate must carry |

The `job` commands and `execution list` also take `-namespace <name>`,
defaulting to `$VAGABOND_NAMESPACE`, then `default`; the other execution
commands and the dispatch, node and provider commands refuse it: execution and
dispatch IDs are global, nodes belong to pools, and provider usage is totalled
across namespaces.

- An address without a scheme is taken as `http://`: `-address 10.0.0.5:4747`
  is `http://10.0.0.5:4747`. Use `https://` for a server with a `tls` block.
- A flag wins over its environment variable; an empty value falls through to
  the default.
- Any `-tls-*` flag needs an `https://` address:
  `server address "http://10.0.0.5:4747": TLS options need an https:// address`.
- `-tls-cert` and `-tls-key` are both set or neither:
  `-tls-cert and -tls-key go together: set both or neither`.
- TLS 1.3 is the minimum. There is no option to skip verifying the server.
- Prefer `$VAGABOND_TOKEN` to `-token`: a flag's value shows in the process
  list. The token is sent on every request, as `X-Vagabond-Token`.
- `-namespace` is sent as `?namespace=` on job requests. A job file that names
  its own `namespace` and a different `-namespace` is an error; see
  [namespace resolution](job-specification.md#job-block).

```shell
export VAGABOND_ADDR=https://vagabond.internal:4747
export VAGABOND_TLS_CA=/etc/vagabond/ca.pem
export VAGABOND_TLS_CERT=$HOME/.vagabond/ci.pem
export VAGABOND_TLS_KEY=$HOME/.vagabond/ci-key.pem

vagabond job status
```

A server that requires a client certificate answers a command without one with
`Error: this server requires a client certificate`. A certificate from another
CA fails the handshake, reported as `Error: contacting the server at ...` with
the TLS alert the server sent.

A server that declares tokens answers a command without one with
`Error: this server requires an API token`, and one with a secret it does not
know with `Error: this server does not accept the API token sent`. A token
without the access a command needs is refused naming it, for example
`Error: token "ci" has no write access to namespace "default"`. What each
route needs: [API: Authentication](api.md#authentication).

Server failures are printed as `Error: <message>` on stderr with exit code 1.
Local failures (an unreadable job file, a wrong number of arguments) print
their message alone, also with exit code 1:

```shell
$ vagabond job status
Error: contacting the server at http://127.0.0.1:4747: Get "http://127.0.0.1:4747/v1/jobs": dial tcp 127.0.0.1:4747: connect: connection refused
```

A job the server finds invalid is reported one diagnostic at a time, in the
same layout as a local one, but without the source line, which only the
server holds. The file is `job` for a job file sent by `job plan`, `job run`
or `job register`, and `<name> (version <n>)` for a registered job:

```text
Error: Unsupported attribute

  on go-test (version 3) line 9:
  (source code not available)

This object does not have an attribute named "race".
```

Job files are validated locally before `job plan`, `job run` and
`job register` send them, so server-side diagnostics mostly come from
registered jobs.

## Environment variables

| Variable | Used by | Description |
|---|---|---|
| `VAGABOND_ADDR` | client commands | Default for `-address` |
| `VAGABOND_NAMESPACE` | `job` commands | Default for `-namespace` |
| `VAGABOND_TOKEN` | client commands | Default for `-token` |
| `VAGABOND_TLS_CA` | client commands | Default for `-tls-ca` |
| `VAGABOND_TLS_CERT` | client commands | Default for `-tls-cert` |
| `VAGABOND_TLS_KEY` | client commands | Default for `-tls-key` |
| `VAGABOND_TLS_SERVER_NAME` | client commands | Default for `-tls-server-name` |
| `VAGABOND_CONFIG` | `server` | Configuration file or directory, when `-config` is not given |
| `NO_COLOR` | `job validate` and every command rendering job diagnostics | Set to any value to disable colour in diagnostics |

Credentials a provider block reads from the environment are named in the
[configuration](configuration.md), not fixed by the CLI.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | The command did what was asked |
| `1` | It ran and the answer was no: invalid job, failed task, nowhere to run in a plan, server error, usage error, unknown command |
| `2` | The work never ran: nothing was eligible, every provider failed, an attempt failed `internal`, or the run was interrupted. Returned by `job run` and `job dispatch` only |

No other code is returned. `1` versus `2` separates a failing build (the
job's problem) from no capacity (an infrastructure problem).

## Output

- Results go to stdout. Errors, warnings and run progress go to stderr, so
  `vagabond job run job.hcl > build.log` captures the task output alone.
- Times are printed in UTC as `2006-01-02 15:04:05Z`.
- Job diagnostics are coloured when stderr is a terminal and `NO_COLOR` is
  unset. Detail text of diagnostics with a source position wraps at 78
  columns.

## Job commands

### `job validate`

```text
vagabond job validate [options] <path>
```

Parses and validates a job file locally. No server or provider is contacted.
Decode errors are all reported in one run, with file, line and source excerpt.
Validation rules run once the file decodes cleanly, and name the job and task.
See
[diagnostics](job-specification.md#diagnostics).

| Flag | Default | Description |
|---|---|---|
| `-meta <key>=<value>` | none | Job metadata, repeatable. Substituted before checking, so `${meta.version}` is validated as it would be submitted. A required key left out is an error |
| `-json` | `false` | Print a valid job as JSON instead of confirming it, in the [JSON form](job-specification.md#json-form). Secret metadata is included |

| Exit | Meaning |
|---|---|
| `0` | Valid |
| `1` | Invalid, unreadable, or wrong number of arguments |

```shell
$ vagabond job validate -meta version=v1.4.2 go-test.vagabond.hcl
Job specification go-test.vagabond.hcl is valid.

$ vagabond job validate -json -meta version=v1.4.2 go-test.vagabond.hcl | jq -c '.meta'
{"project":"example","purpose":"ci","version":"v1.4.2"}

$ cat go-test.vagabond.hcl | vagabond job validate -meta version=v1.4.2 -
The specification is valid.

$ vagabond job validate build.vagabond.hcl
Unknown driver in "build" task "test"
  Driver "docker" is not an execution contract Vagabond implements. Valid drivers are container, function, worker.
Invalid timeout in "build" task "test"
  Timeout "15 minutes" is not a duration. Write one as 15m, 90s, or 1h30m.

$ vagabond job validate missing.hcl
reading missing.hcl: open missing.hcl: no such file or directory
```

### `job plan`

```text
vagabond job plan [options] <path or name>
```

Admits a job against the server's providers and shows, per task, which
providers could run it, how each scored, and why every other one was
rejected. Nothing is dispatched or reserved; planning is free and repeatable.

No provider is contacted. The server plans from capability and quota snapshots
gathered earlier, and each admitted provider's observation time is printed.

**Argument:** read as a job file when it is `-`, contains a path separator,
ends in `.hcl`, or exists on disk. Anything else names a registered job, whose
current version is planned with its metadata checked as `job dispatch` checks
it. A file is validated locally before it is sent, so its errors are reported
as `job validate` reports them.

| Flag | Default | Description |
|---|---|---|
| `-meta <key>=<value>` | none | Job metadata, repeatable |
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace, for a job file that names none; for a registered job, the namespace it is registered in |
| `-verbose` | `false` | Print each scorer's contribution under a candidate, and every further reason a rejected provider failed |

| Exit | Meaning |
|---|---|
| `0` | At least one provider can run every task |
| `1` | Some task has nowhere to run, or the plan could not be produced |

**Output:** one section per task, separated by a blank line.

```text
<job>.<task> (<driver>)
<provider>  admitted  tier <n>  score <0-100>  observed <time>
<provider>  rejected  <reason>  <detail>
Tiers: <strict|weighted>
Selected: <provider>
Estimated cost: free
```

Admitted providers come first, in ranked order: by tier then score under
`strict` tiers, by score under `weighted` (see [tiers](scheduling.md#tiers)).
`Tiers:` names the mode used. Rejected providers follow in provider-name order
with their first failed [reason code](scheduling.md#reason-codes).
`never observed` in place of `observed <time>` means the provider has no
snapshot yet. A non-zero estimated
cost is printed as a bare integer.

```shell
$ vagabond job plan -meta version=v1.4.2 go-test.vagabond.hcl
go-test.test (container)
gcp-cloud-run  admitted  tier 0           score 91  observed 2026-09-28 14:02:11Z
homelab        admitted  tier 0           score 88  observed 2026-09-28 14:02:09Z
lambda         rejected  not-allowlisted  The job routes only to gcp-cloud-run, homelab.
Tiers: strict
Selected: gcp-cloud-run
Estimated cost: free
```

With `-verbose`, scorer values in [0, 1] and additional rejection reasons are
indented under each row. Under `weighted` tiers the scorers include `tier`:

```shell
$ vagabond job plan -verbose -meta version=v1.4.2 go-test.vagabond.hcl
go-test.test (container)
gcp-cloud-run  admitted  tier 0  score 91  observed 2026-09-28 14:02:11Z
                           headroom 0.82
                           affinity 1.00
homelab        admitted  tier 0  score 88  observed 2026-09-28 14:02:09Z
                           headroom 0.75
                           affinity 1.00
lambda         rejected  not-allowlisted  The job routes only to gcp-cloud-run, homelab.
                           driver-unsupported
                           image-unsupported
Tiers: strict
Selected: gcp-cloud-run
Estimated cost: free
```

When nothing can run a task:

```shell
$ vagabond job plan -meta version=v1.4.2 arm.vagabond.hcl
go-test.test (container)
gcp-cloud-run  rejected  constraint-unmet    The job requires provider.architecture set_contains "arm64" and this provider publishes "amd64".
homelab        rejected  constraint-unmet    The job requires provider.architecture set_contains "arm64" and this provider publishes "amd64".
lambda         rejected  driver-unsupported  The task uses the container driver and this provider offers function.
No provider can run this task.
```

If some provider was rejected only for transient reasons (`quota-exhausted`,
`provider-disabled`, `node-disabled` or `provider-unhealthy`), its first reason
and every one behind it, the plan adds
`At least one provider was rejected only for reasons that may clear, so this may be admitted later.`

A job file with a [`periodic`](job-specification.md#periodic-block) block
ends with when it would first launch if it were registered now:

```text
If registered now, the next launch would be at 2026-11-23 03:00:00Z (in 14h12m5s).
```

A [service](services.md) is deployed to every provider that can host it, not
run on one, so its plan names those providers in place of `Selected` and
`Estimated cost`: every admitted provider, best first, then each one rejected
only for reasons that may clear, which takes requests once they do. Requests
go first to the best-ranked one. A provider that cannot host a service is
rejected with `service-unsupported`. Quota and headroom are judged for one
block of the service's usage, a minute of instance time for each of its
`max_instances` and `concurrency` x `max_instances` requests, so a provider
whose pools cannot hold one more block is rejected `quota-exhausted`
([Metering](services.md#metering)).

```text
<job>.<task> (container)
<provider>  admitted  tier <n>  score <0-100>  observed <time>
<provider>  rejected  <reason>  <detail>
Tiers: <strict|weighted>
Deploys to: <provider>, <provider>
Requests go first to: <provider>
```

When every provider it deploys to was rejected only for reasons that may
clear, such as `quota-exhausted`, the plan still lists them under `Deploys to`
and ends `No provider can take requests now; the proxy answers 503 until a
rejection clears.` It exits 0, since the service is deployed. With nothing to
deploy to, the plan ends `No provider can run this task.` and exits 1.

### `job run`

```text
vagabond job run [options] <path>
```

Validates the job file locally, sends it to the server, and waits for the run
to finish. The job is not registered. The server makes the same selection
`job plan` shows.

- A job file with a [`periodic`](job-specification.md#periodic-block) block
  is refused: `Error: job "<job>" is periodic; register it with vagabond job register`.
  Only its schedule launches it, once registered.
- A [service](services.md) is refused:
  `Error: job "<job>" is a service; deploy it with vagabond job register`.
  It is deployed once registered, and has no runs.
- Tasks run in declaration order; the run stops at the first task that fails.
- A provider that gives no answer is abandoned for the next eligible one, as
  far as the task's [`retry`](job-specification.md#retry-block) block allows.
  A task that ran and exited non-zero is never retried.
- The CLI opens the [event stream](#event-stream) for the run's job and reads
  the run again each time an event names it. When the stream can't be opened
  or breaks, it reads the run every second instead. Progress lines
  (`==> ...`) go to stderr and each task's output to stdout, so redirecting
  stdout captures the build alone.
- Output is printed as the server stores it, from the moment the task's
  execution leaves `pending`. The server copies it from the provider while the
  task runs and stores what arrives at least once a second; the CLI follows
  that copy, the same bytes every later read gets. A response that ends before
  the task does is asked for again from the bytes already printed: at once
  when the task has just ended, otherwise a second later. Once the task has a
  result, the CLI waits for the last of the output, then prints the verdict
  line. A provider that hands the output over with its answer, as Lambda
  and OCI Functions do, has all of it printed when the task finishes.
- Every byte is printed once, in the order the server stored it. On Cloud Run
  and Cloud Build, a line Cloud Logging delivers late is printed where it
  arrived, after lines the task printed later; see
  [Cloud Run](providers/cloud-run.md#output).
- Output dropped past the server's ceiling before it was printed is warned of
  where it is skipped: `<n> bytes of output were not kept: only the end of
  long output is kept.`
- A read of the run the server does not answer, from a refused or dropped
  connection, a name that does not resolve, or a `429`, `502`, `503` or `504`,
  is retried, waiting 1s doubling to 15s, up to 10 more tries: about two
  minutes, enough for a server to be redeployed. The first retry of a read
  prints `The server at <address> is not answering or is busy, retrying.`;
  the run itself goes on regardless. A `404`, `400` or `500` is not retried.
- The run itself is sent again only when the server refuses it with a `503`
  and `Retry-After`, as one running `max_dispatches` dispatches does
  ([Retries](api.md#retries)): every 5 seconds, up to 10 more tries, with
  the same warning. A run that got no answer at all may have started, so it
  is not sent again; the command ends with the error and exit 1.
- A server still unreachable after the retries ends the command with the
  error and exit 1, and says the run may still be going:
  `Dispatch <id> may still be running. Check it with vagabond dispatch status <id>.`
- Interrupting the command (SIGINT or SIGTERM) cancels the unfinished
  execution on the server, waiting up to 30 seconds for the cancel, then exits
  2.

| Flag | Default | Description |
|---|---|---|
| `-meta <key>=<value>` | none | Job metadata, repeatable. Each task receives `VAGABOND_META_<KEY>` |
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace, for a job that names none |
| `-no-logs` | `false` | Do not fetch or print task output. Progress and the exit status are still reported |
| `-payload <path>` | none | A file the run's templates read with `payload`, `-` for standard input; not with a job file read from `-` ([Payload](job-specification.md#payload)) |

| Exit | Meaning |
|---|---|
| `0` | Every task ran and exited zero |
| `1` | A task ran and failed, the job was invalid or could not be sent, or the server stayed unreachable past the retries |
| `2` | The work never ran: nothing was eligible, every provider failed, an attempt failed `internal` (such as a template that did not render), or the run was interrupted |

**Progress lines:**

| Line | When |
|---|---|
| `==> dispatch <dispatch-id> of "<job>"` | The server accepted the run |
| `==> <task> <state> on <provider>` | An execution changed state: `pending`, `submitted`, `accepted`, `running`, `lost`, or `failed` or `cancelled` when it ended without a result |
| `... (attempt <n>)` | Appended from the second attempt on |
| `... (<class> failure)` | Appended when the execution failed without a result (`infrastructure`, `internal`) |
| `... (execution <execution-id>)` | Appended to the first line that reports an execution, so each attempt's ID is printed once |
| `==> <task> succeeded on <provider> in <duration>` | The task exited 0 |
| `==> <task> failed (exit <n>) on <provider> in <duration>` | The task exited non-zero |
| `...: <reason>` | Appended to either when the platform ended the task and said why: `Evicted: Pod ephemeral local storage usage exceeds ...`, `OOMKilled` |
| `<n> bytes of output were not kept: only the end of long output is kept.` | Output past the server's `max_log_mib`, or past the node's `-max-log-mib` on an agent node, was dropped from the front before it was printed; what follows starts after the gap |
| `The provider gave only part of the output.` | The provider's output could not all be captured, or arrived cut, as a function's tail does |
| `Could not read the output of <id>: <error>` | The rest of the stored output could not be fetched after the task finished, three reads in a row; the verdict line still follows |
| `The server at <address> is not answering or is busy, retrying.` | A read of the run got no answer, or the run was refused as busy, and is being retried |
| `Dispatch <id> may still be running. Check it with vagabond dispatch status <id>.` | After `Error: ...`, once the server stayed unreachable past the retries |
| `Job "<job>" did not run: <error>` | The run ended with no answer; followed by `Run vagabond job plan to see where it can run.`, unless an attempt failed `internal`, such as a template that did not render or a Vault that refused, which no other provider would run differently |
| `Job "<job>" was interrupted. Its run was stopped.` | Interrupted, and the server took the cancel |
| `Job "<job>" was interrupted, and stopping its run failed: <error>` | Interrupted, and the cancel request failed; followed by `Dispatch <id> may still be running. ...` |

```shell
$ vagabond job run -meta version=v1.4.2 go-test.vagabond.hcl
==> dispatch 01926f3a-7c40-7a55-8c11-2d4e7d03e612 of "go-test"
==> test running on gcp-cloud-run (execution 01926f3a-7c4e-7b1a-9d2e-5b8f4c1e9a2f)
ok  	example.com/service/api	0.412s
ok  	example.com/service/store	1.087s
==> test succeeded on gcp-cloud-run in 1m42.318s
```

A reroute after an infrastructure failure:

```shell
$ vagabond job run -meta version=v1.4.2 go-test.vagabond.hcl
==> dispatch 01926f3a-9e12-7c03-b5a0-6f1d4a8e2c77 of "go-test"
==> test submitted on gcp-cloud-run (execution 01926f3a-9e1c-7d40-8b52-0a3c6e9f1d24)
==> test failed on gcp-cloud-run (infrastructure failure)
==> test running on homelab (attempt 2) (execution 01926f3b-03d1-7a96-a4e8-7c2b5f0d9e31)
ok  	example.com/service/api	0.405s
==> test succeeded on homelab in 2m03.551s
```

No eligible provider:

```shell
$ vagabond job run -meta version=v1.4.2 arm.vagabond.hcl
==> dispatch 01926f3b-0417-7e8d-a2c9-1b5f0e6d3a90 of "go-test"
Job "go-test" did not run: task "test": no provider can run this task: gcp-cloud-run (arch-unsupported): The task requires arm64 and this provider offers amd64. homelab (arch-unsupported): The task requires arm64 and this provider offers amd64.
Run vagabond job plan to see where it can run.
$ echo $?
2
```

A template Vault refused to render ([Render failures](dispatch.md#render-failures)):

```shell
$ vagabond job run build.vagabond.hcl
==> dispatch 01926f3d-1a20-7b44-9c81-5e2d7f0a3c19 of "build"
==> build failed on homelab (internal failure) (execution 01926f3d-1a2b-7e05-a3d4-8b6c1e9f2a70)
Job "build" did not run: task "build": internal failure: template 1, line 1: reading secret/data/vagabond-jobs/ci/build/registry: Vault answered 403: permission denied
$ echo $?
2
```

### `job register`

```text
vagabond job register [options] <path>
```

Stores the job on the server so it can be run with `job dispatch`. Nothing
runs now.

- A job with a [`periodic`](job-specification.md#periodic-block) block
  launches on its schedule from then on, and the output ends with its next
  launch. The first launch is the first match after registering, never one
  that has already passed.
- A [service](services.md) is deployed to every provider
  [`job plan`](#job-plan) lists for it, and each newer version replaces the
  last, provider by provider, once it is ready there. The command does not
  wait for the deployments; [`job status`](#job-status) shows them. The
  service answers at its hostnames once a deployment is `ready`.
- A new version is created only when the job changed. The comparison is on
  the HCL-formatted source and the [job plugins](job-plugins.md)' changes, so
  whitespace and alignment changes do not make a new version, and a plugin's
  new change does.
- Warnings from job plugins are printed on stderr, each as `Warning: Job
  plugin "<name>": ...`, before the result. `job dispatch`, `job run` and
  `job plan` print them the same way.
- Registering a stopped job creates a new version and makes it dispatchable
  again.
- The job is validated in full with each declared metadata key standing as
  its own literal text (`${meta.version}`). A reference to an undeclared key
  fails here. See [supplying values](job-specification.md#supplying-values).

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace, for a job that names none |

| Exit | Meaning |
|---|---|
| `0` | Registered, or unchanged |
| `1` | Invalid job or server error |

```shell
$ vagabond job register go-test.vagabond.hcl
Job "go-test" registered as version 3 in namespace "default".

$ vagabond job register go-test.vagabond.hcl
Job "go-test" is unchanged at version 3 in namespace "default".

$ vagabond job register nightly-lint.vagabond.hcl
Job "nightly-lint" registered as version 1 in namespace "default".
Next launch: 2026-11-23 03:00:00Z (in 14h12m5s).

$ vagabond job register web-service.vagabond.hcl
Job "thumbnailer" registered as version 1 in namespace "default".
```

### `job dispatch`

```text
vagabond job dispatch [options] <name>
```

Runs the current version of a registered job and waits for it, with the same
progress, output, retries through a server outage, interrupt handling and exit
codes as [`job run`](#job-run). Every execution records the job version and a dispatch
ID shared by the run's tasks. A [service](services.md) is refused, since it
has no runs, only its deployments:
`Error: job "<job>" is a service, deployed while it is registered; it has no runs to dispatch`.

Metadata is checked against the job's `parameterized` block: a job without one
takes no `-meta`; otherwise every key must be declared and every required key
supplied. A key marked [secret](job-specification.md#secret-metadata) reads
`[redacted]` in the dispatch's record.

A [payload](job-specification.md#payload) is sent with `-payload` and never
stored. A job forbidding one, or with no `parameterized` block, refuses it; a
job requiring one refuses a dispatch without it.

| Flag | Default | Description |
|---|---|---|
| `-meta <key>=<value>` | none | Job metadata, repeatable |
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace the job is registered in |
| `-no-logs` | `false` | Do not fetch or print task output |
| `-payload <path>` | none | A file the run's templates read with `payload`, `-` for standard input |

```shell
$ vagabond job dispatch -meta version=v1.4.2 go-test
==> dispatch 01926f3c-2b88-7f10-9e47-3c6a5d1e8b02 of "go-test"
==> test running on homelab (execution 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55)
ok  	example.com/service/api	0.398s
==> test succeeded on homelab in 58.204s

$ vagabond job dispatch go-test
Error: job "go-test" requires metadata that was not supplied: version

$ vagabond job dispatch -meta version=v1.4.2 -meta colour=blue go-test
Error: job "go-test" does not declare metadata colour; declare each in a meta block in parameterized

$ git diff | vagabond job dispatch -payload - apply-patch
==> dispatch 01926f3c-4d10-7a22-8f31-6b2e9c0d4a17 of "apply-patch"
==> apply succeeded on homelab in 4.118s

$ vagabond job dispatch apply-patch
Error: job "apply-patch" requires a payload, and none was sent

$ vagabond job dispatch nightly-lint
Error: job is stopped: "nightly-lint"; register it again to dispatch it
```

### `job status`

```text
vagabond job status [options] [name]
```

With no name, lists every job registered in the namespace, stopped ones
included. With a name, shows that job's versions and its 20 most recent
dispatches and 20 most recent executions, or for a
[service](services.md), its deployments in their place.

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace |

| Exit | Meaning |
|---|---|
| `0` | Listed or shown, including an empty namespace |
| `1` | Job not registered, server error, or more than one argument |

```shell
$ vagabond job status
NAME          VERSION  STATUS      UPDATED
go-test       3        registered  2026-09-28 13:40:02Z
nightly-lint  1        stopped     2026-09-21 09:12:44Z

$ vagabond job status -namespace ci
No jobs are registered in namespace "ci".
```

`STATUS` is `registered` (dispatchable) or `stopped`.

```shell
$ vagabond job status go-test
Name      = go-test
Namespace = default
Version   = 3
Status    = registered

Versions
VERSION  REGISTERED
3        2026-09-28 13:40:02Z
2        2026-09-26 18:03:51Z
1        2026-09-25 11:20:09Z

Recent dispatches
ID                                    VERSION  STATE      CREATED               ENDED
01926f3a-7b90-7c11-8e3f-1a2b3c4d5e6f  3        succeeded  2026-09-28 13:41:09Z  2026-09-28 13:42:10Z
01926f37-59f1-7a20-9b8c-7d6e5f4a3b2c  3        failed     2026-09-28 13:35:46Z  2026-09-28 13:36:30Z

Recent executions
ID                                    TASK  PROVIDER       NODE    ATTEMPT  STATE      CREATED
01926f3a-7c4e-7b1a-9d2e-5b8f4c1e9a2f  test  gcp-cloud-run  -       1        succeeded  2026-09-28 13:41:10Z
01926f37-5a02-7e61-8c4d-2b9f6e0a7d13  test  homelab        nuc-01  1        failed     2026-09-28 13:35:47Z
```

`ENDED` is `-` for a dispatch still running. Each dispatch's metadata and
executions are in [`dispatch status`](#dispatch-status). The two tables are
the ones [`dispatch list`](#dispatch-list) and
[`execution list`](#execution-list) print, without their `JOB` column. `NODE` is `-` for a provider not made of nodes. With no dispatches or
no executions the section reads `None.`

A [periodic](job-specification.md#periodic-block) job that is not stopped
also shows its schedule, with its time zone and overlap rule filled in when
the job file leaves them out:

```shell
$ vagabond job status nightly-lint
Name             = nightly-lint
Namespace        = default
Version          = 1
Status           = registered
Crons            = 0 3 * * *
Time zone        = UTC
Prohibit overlap = true
Next launch      = 2026-11-23 03:00:00Z (in 14h12m5s)
```

A [service](services.md) shows a `Deployments` section in place of
`Recent dispatches` and `Recent executions`: one row per version on each
provider, by version, oldest first, then by provider name.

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
| `STATE` | `deploying`, `ready`, `failed` or `removing`. Only `ready` takes requests. An older version stays `ready` on a provider until the newer one is `ready` there, then shows `removing` until it is gone |
| `INSTANCES` | Instances running for the deployment on the agent nodes connected to the server that answered. `0` on a provider not made of nodes, and on a pool until a request starts one or once its agent has stopped every instance as idle |
| `DETAIL` | Why a `failed` deployment failed, such as `not ready after 10m0s`; empty otherwise. A failed deployment is tried again 5 minutes after it failed |

A service with no deployment, because it is stopped, the server has not run
its next deploy pass, or no provider can host it, reads `No deployments.`
under `Deployments`.

```shell
$ vagabond job status unknown
Error: job not registered: "unknown" in namespace "default"
```

### `job stop`

```text
vagabond job stop [options] <name>
```

Deregisters a job. It can no longer be dispatched, and a periodic job stops
launching; its versions and executions are kept, and `job register` makes it
dispatchable again. A periodic job registered again starts from the first
match after that. Executions already running are not affected.

A [service](services.md)'s deployments are removed, each shown as `removing`
in [`job status`](#job-status) until it is gone, and its hostnames stop
answering within 2 seconds, with `404`. `job register` deploys it again.

`-purge` deletes the job and every version of it instead, registered or
already stopped. It leaves `job status`, and `job register` starts it again at
version 1. Its dispatches and executions are kept until
[garbage collection](background-services.md#garbage-collection) removes them,
and a run in progress finishes as usual. A service's deployments are removed
as for a stop.

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace the job is registered in |
| `-purge` | `false` | Delete the job and every version of it |

| Exit | Meaning |
|---|---|
| `0` | Stopped, or purged |
| `1` | Job not registered, or server error |

```shell
$ vagabond job stop nightly-lint
Job "nightly-lint" stopped in namespace "default".

$ vagabond job stop -purge nightly-lint
Job "nightly-lint" purged from namespace "default".
```

### `job inspect`

```text
vagabond job inspect [options] <name>
```

Prints the source of one version of a registered job to standard output,
byte for byte as it was registered, with nothing added. Without `-version` it
prints the current version. [`job status`](#job-status) lists the versions.
A stopped job's versions can still be read; a purged job's cannot. The
changes [job plugins](job-plugins.md) made are kept beside the source, not in
it, so they are not printed; they were shown as warnings when the job was
registered.

| Flag | Default | Description |
|---|---|---|
| `-version <n>` | the current version | Version to print |
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace the job is registered in |

| Exit | Meaning |
|---|---|
| `0` | Printed |
| `1` | Job or version not registered, or server error |

Two versions compare with `diff`:

```shell
$ diff <(vagabond job inspect -version 2 go-test) <(vagabond job inspect go-test)
14c14
<     image = "golang:1.26"
---
>     image = "golang:1.27"
```

### `job revert`

```text
vagabond job revert [options] -version <n> <name>
```

Registers the source of an earlier version again, as
[`job register`](#job-register) would the same file. It becomes a new
version, so the history only moves forward, and the output is `job
register`'s. When that source is already the current version the job is
unchanged.

What follows is what any register does: a stopped job is dispatchable
again, a [service](services.md) is deployed at the new version, and a
periodic job launches on that version's schedule. The source is validated
again, so a version written for rules that have since changed is refused
with its diagnostics, and nothing is registered.

| Flag | Default | Description |
|---|---|---|
| `-version <n>` | none, required | Version to register again |
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace the job is registered in |

| Exit | Meaning |
|---|---|
| `0` | Registered, or unchanged |
| `1` | No `-version`, job or version not registered, invalid job, or server error |

```shell
$ vagabond job revert -version 2 go-test
Job "go-test" registered as version 4 in namespace "default".

$ vagabond job revert -version 4 go-test
Job "go-test" is unchanged at version 4 in namespace "default".
```

## Execution commands

An execution is one attempt of one task on one provider. `job run` and
`job dispatch` print each execution's ID as they first report it;
[`execution list`](#execution-list) finds one afterwards, and
[`dispatch status`](#dispatch-status) lists a run's.

### `execution list`

```text
vagabond execution list [options]
```

Lists the namespace's most recent executions, newest first, across every job,
registered or run from a file.

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace |
| `-job <name>` | all jobs | Only the job's executions |
| `-state <state>` | all states | Only executions in the state: `pending`, `submitted`, `accepted`, `running`, `succeeded`, `failed`, `cancelled` or `lost` |
| `-provider <name>` | all providers | Only executions on the provider. A name no execution ran on matches nothing |
| `-limit <n>` | `20` | How many to list, at least 1; the server lists at most 1000 |

| Exit | Meaning |
|---|---|
| `0` | Listed, including none matching |
| `1` | Unknown state, `-limit` below 1, an argument, or server error |

```shell
$ vagabond execution list -job go-test
ID                                    JOB      TASK  PROVIDER       NODE    ATTEMPT  STATE      CREATED
01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55  go-test  test  homelab        nuc-01  1        succeeded  2026-09-28 14:02:31Z
01926f3a-7c4e-7b1a-9d2e-5b8f4c1e9a2f  go-test  test  gcp-cloud-run  -       1        succeeded  2026-09-28 13:41:10Z

$ vagabond execution list -state running
No executions match.

$ vagabond execution list -state done
Error: unknown execution state "done": valid states are pending, submitted, accepted, running, succeeded, failed, cancelled, lost
```

### `execution status`

```text
vagabond execution status [options] <id>
```

Prints one execution's record. Fields with no value yet are left out. Takes
only the [client flags](#connecting-to-the-server).

| Field | Description |
|---|---|
| `ID` | Execution ID |
| `Namespace` | Namespace of the job |
| `Job` | Job name and version (version 0 for a `job run` of an unregistered file) |
| `Dispatch` | Dispatch ID shared by the run's executions |
| `Task` | Task name |
| `Provider` | Provider it was sent to |
| `Node` | Agent node it ran on, for a provider made of nodes |
| `Attempt` | Attempt number within the task, from 1 |
| `Previous` | Execution ID of the previous attempt |
| `State` | `pending`, `submitted`, `accepted`, `running`, `succeeded`, `failed`, `cancelled` or `lost` |
| `Provider ID` | The provider's own identifier: Cloud Run execution name, Lambda function, OCI Functions request ID, or for an agent pool the execution ID, which names the workload on its node |
| `Failure` | Failure class when it failed without a result: `infrastructure` or `internal` |
| `Created`, `Started`, `Ended` | Timestamps |
| `Duration` | Run time, once there is a result |
| `Exit Code` | Task exit code, once there is a result |
| `Reason` | Why the platform ended the task, when it said |
| `Billed` | What the provider reported billing: millicores, MiB and duration |

```shell
$ vagabond execution status 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55
ID          = 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55
Namespace   = default
Job         = go-test (version 3)
Dispatch    = 01926f3c-2b88-7f10-9e47-3c6a5d1e8b02
Task        = test
Provider    = homelab
Node        = nuc-01
Attempt     = 1
State       = succeeded
Provider ID = 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55
Created     = 2026-09-28 14:02:31Z
Started     = 2026-09-28 14:02:32Z
Ended       = 2026-09-28 14:03:30Z
Duration    = 58.204s
Exit Code   = 0
```

| Exit | Meaning |
|---|---|
| `0` | Printed |
| `1` | Not found, server error, or wrong number of arguments |

### `execution logs`

```text
vagabond execution logs [options] <id>
```

Prints the output stored for an execution so far, which the server stores
while the execution runs: up to the server's `max_log_mib` (16 MiB by
default), the end of it, kept for `log_retention` (7 days by default) after
the execution ends. Nothing is printed for an execution with no stored output.
The warnings are those of [`job run`](#job-run): output dropped past the
ceiling, and output the provider did not give.

With `-f`, follows the output as it is stored, the same way
[`job run`](#job-run) does: from the first line once the execution leaves
`pending`, wherever the task has got to, asked for again from the bytes
already printed when a response ends early, until the execution ends and the
last of it is printed, when the command exits. An execution that has already
ended prints its stored output. An interrupt stops following and leaves the execution
running; [`DELETE /v1/execution/{id}`](api.md#cancel-an-execution) stops it. A
server that stops answering is retried as `job run` retries it; past the
retries the command exits 1 with
`Execution <id> may still be running. Check it with vagabond execution status <id>.`

| Flag | Default | Description |
|---|---|---|
| `-f` | `false` | Follow the output until the execution ends |

```shell
$ vagabond execution logs 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55
ok  	example.com/service/api	0.398s

$ vagabond execution logs -f 01926f3c-2b93-7c18-b0d6-4e8a1f7c3b55
=== RUN   TestStore
--- PASS: TestStore (1.04s)
ok  	example.com/service/store	1.087s
```

| Exit | Meaning |
|---|---|
| `0` | Printed, or nothing stored; with `-f`, the execution ended or the follow was interrupted |
| `1` | Not found, server error, wrong number of arguments, or with `-f` the server unreachable past the retries |

## Dispatch commands

A dispatch is one run of a job, started by `job run` or `job dispatch`, which
print its ID first, or by a periodic job's schedule. It holds every execution
the run created: each task's attempts. [`dispatch list`](#dispatch-list) finds
one afterwards, and [`dispatch cancel`](#dispatch-cancel) stops one.

### `dispatch list`

```text
vagabond dispatch list [options]
```

Lists the namespace's most recent dispatches, newest first, across every job,
registered or run from a file. The table is the one
[`job status`](#job-status) prints under `Recent dispatches`, with a `JOB`
column. Each run's metadata is in [`dispatch status`](#dispatch-status), or in
the list from [`GET /v1/dispatches?meta=true`](api.md#list-dispatches).
[`dispatch cancel`](#dispatch-cancel) stops one that is running.

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace |
| `-job <name>` | all jobs | Only the job's dispatches |
| `-state <state>` | all states | Only dispatches in the state: `running`, `succeeded`, `failed` or `unanswered` |
| `-limit <n>` | `20` | How many to list, at least 1; the server lists at most 1000 |

| Exit | Meaning |
|---|---|
| `0` | Listed, including none matching |
| `1` | Unknown state, `-limit` below 1, an argument, or server error |

```shell
$ vagabond dispatch list -limit 3
ID                                    JOB            VERSION  STATE      CREATED               ENDED
01a27659-a1e5-715e-bfc5-c60fa1ceda0f  github-runner  5        succeeded  2026-12-14 20:58:35Z  2026-12-14 20:58:50Z
01a27655-5563-7d19-b285-3f7d2666cc12  docker-make    4        succeeded  2026-12-14 20:53:53Z  2026-12-14 20:57:54Z
01a27654-236c-7e17-b84b-06dcdb1a8692  runner-large   1        succeeded  2026-12-14 20:52:35Z  2026-12-14 20:55:53Z

$ vagabond dispatch list -state failed -limit 3
ID                                    JOB            VERSION  STATE   CREATED               ENDED
01a26771-6a31-7ddc-bedc-a5f199cefb28  docker-make    4        failed  2026-12-11 23:30:15Z  2026-12-11 23:35:01Z
01a261f8-7c9a-79e2-a010-70a27d7d4573  github-runner  5        failed  2026-12-10 22:00:04Z  2026-12-10 22:00:34Z
01a261f7-916f-7b71-ade1-e4478f481ab1  github-runner  5        failed  2026-12-10 21:59:04Z  2026-12-10 21:59:33Z

$ vagabond dispatch list -state running
No dispatches match.

$ vagabond dispatch list -state done
Error: unknown dispatch state "done": valid states are running, succeeded, failed, unanswered
```

### `dispatch status`

```text
vagabond dispatch status [options] <id>
```

Prints one dispatch's record, then the metadata it was given, sorted by key,
then its executions oldest first in the table
[`execution list`](#execution-list) prints, without its `JOB` column. Fields
with no value yet are left out, and the `Metadata` section with them when
the run was given none. A key the job marks
[secret](job-specification.md#secret-metadata) reads `[redacted]`. Takes only the
[client flags](#connecting-to-the-server).

| Field | Description |
|---|---|
| `ID` | Dispatch ID |
| `Namespace` | Namespace of the job |
| `Job` | Job name and version (version 0 for a `job run` of an unregistered file) |
| `State` | `running`, `succeeded`, `failed` or `unanswered` |
| `Error` | Why an `unanswered` run got no answer |
| `Created`, `Ended` | Timestamps |

```shell
$ vagabond dispatch status 01926f3a-9e12-7c03-b5a0-6f1d4a8e2c77
ID        = 01926f3a-9e12-7c03-b5a0-6f1d4a8e2c77
Namespace = default
Job       = go-test (version 3)
State     = succeeded
Created   = 2026-09-28 13:44:02Z
Ended     = 2026-09-28 13:46:31Z

Metadata
commit = 4f1c2ab
race   = true

Executions
ID                                    TASK  PROVIDER       NODE    ATTEMPT  STATE      CREATED
01926f3a-9e1c-7d40-8b52-0a3c6e9f1d24  test  gcp-cloud-run  -       1        failed     2026-09-28 13:44:02Z
01926f3b-03d1-7a96-a4e8-7c2b5f0d9e31  test  homelab        nuc-01  2        succeeded  2026-09-28 13:44:28Z
```

| Exit | Meaning |
|---|---|
| `0` | Printed |
| `1` | Not found, server error, or wrong number of arguments |

### `dispatch cancel`

```text
vagabond dispatch cancel [options] <id>
```

Cancels a dispatch found with [`dispatch list`](#dispatch-list), as Ctrl-C on
[`job run`](#job-run) does: its tasks are stopped at their providers and it
ends `unanswered`. Only the server holding the run stops it: at once when that
is the server asked or one it has
[joined](deployment.md#multiple-servers), otherwise at its next lease renewal,
within 20 seconds ([Cancel a dispatch](api.md#cancel-a-dispatch)). A dispatch that already ended
is left as it is, and the command says how it ended. Takes only the
[client flags](#connecting-to-the-server).

| Output | When |
|---|---|
| `Dispatch <id> ended <state>.` | The dispatch has ended: stopped by this request, or already finished |
| `Cancel of dispatch <id> requested; the server holding it stops it within 20 seconds. Follow it with vagabond dispatch status <id>.` | Another server holds the run, or none does yet |

| Exit | Meaning |
|---|---|
| `0` | Cancelled, requested, or already ended |
| `1` | Not found, server error, or wrong number of arguments |

```shell
$ vagabond dispatch cancel 01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70
Dispatch 01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70 ended unanswered.
```

## Event commands

### `event stream`

```text
vagabond event stream [options]
```

Prints the namespace's events as they happen, one line each, until
interrupted or the server shuts down: jobs registered, stopped and purged,
runs started and ended, executions and deployments changing state. Events
from every server sharing the store arrive in one order. What each topic
writes, and how long events are kept, is in
[Stream events](api.md#stream-events).

| Flag | Default | Description |
|---|---|---|
| `-namespace <name>` | `$VAGABOND_NAMESPACE`, then `default` | Namespace |
| `-topic <topics>` | every topic | Only these topics, comma-separated: `job`, `dispatch`, `execution`, `deployment` |
| `-job <name>` | all jobs | Only the job's events |
| `-index <n>` | from now on | Start after index `n`; `0` prints every event still kept |
| `-json` | off | Print each event as a JSON object, as the API sends it |

Each line is the index, time, topic, job, key, state and, for a failure, why.
The key is the dispatch, execution or deployment ID, or the job's name. The
state reads differently by topic:

| Topic | State reads |
|---|---|
| `job` | `<state>` |
| `dispatch` | `<state>`; the `running` line is followed by the run's metadata as `key=value` pairs, ordered by key, a secret key's value reading `[redacted]` |
| `execution` | `<task> <state> on <provider>`, or `on <provider>/<node>` on an agent pool |
| `deployment` | `<state> on <provider>` |

An execution's dispatch ID is in `-json` only. Indexes count every event in
the store, so a filtered stream skips some.

| Exit | Meaning |
|---|---|
| `0` | Interrupted, or the server shut down |
| `1` | Unknown topic, an `-index` whose next events were collected, an argument, or server error |

```shell
$ vagabond event stream -topic dispatch,execution -job build
4182  2026-12-17 14:02:41Z  dispatch  build  01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70  running  ref=main repo=https://github.com/afreidah/vagabond
4183  2026-12-17 14:02:41Z  execution  build  01a27c5e-03b2-7e14-9c3a-5d8f1b2e4a60  compile pending on homelab/box-1
4185  2026-12-17 14:02:42Z  execution  build  01a27c5e-03b2-7e14-9c3a-5d8f1b2e4a60  compile accepted on homelab/box-1
4186  2026-12-17 14:03:09Z  execution  build  01a27c5e-03b2-7e14-9c3a-5d8f1b2e4a60  compile succeeded on homelab/box-1
4187  2026-12-17 14:03:09Z  dispatch  build  01a27c5e-03ac-7b8d-a4ef-d60e49cc4d70  succeeded
```

A stream that was cut off resumes from the last index it printed:

```shell
$ vagabond event stream -index 4187
```

An index older than the server's `event_retention` is refused:

```shell
$ vagabond event stream -index 12
Error: events after index 12 were collected; the oldest kept is 3071
```

## Node commands

### `node status`

```text
vagabond node status [options]
```

Lists the [agent](agent.md) nodes connected now to the server, or to a server
it has [joined](deployment.md#multiple-servers). A node that loses its
connection leaves the list until it reconnects. Takes no arguments, and only
the [client flags](#connecting-to-the-server).

| Column | Description |
|---|---|
| `NAME` | Node name (`-name` on the agent) |
| `POOL` | Pool the node joined (`-pool`) |
| `STATUS` | `enabled`; `disabled` when an operator turned it off with [`node disable`](#node-disable-and-node-enable) or [`node drain`](#node-drain); `draining` while a drained node still runs workloads |
| `SERVER` | The server the agent is connected to, `server:<hostname>:<pid>` |
| `ADDRESS` | Address the agent connected from |
| `ARCH` | Node architecture |
| `EXECUTORS` | What the node runs workloads with: `containerd`, and `firecracker` with `-firecracker`. One the agent cannot reach reads `<name>(unavailable)` and takes no new work ([Executor health](agent.md#executor-health)) |
| `CPU USED` | Millicores used by running workloads / capacity |
| `MEMORY USED` | MiB used by running workloads / capacity |
| `WORKLOADS` | Running workloads |
| `CONNECTED` | When the current connection was made |

```shell
$ vagabond node status
NAME    POOL     STATUS    SERVER                 ADDRESS          ARCH   EXECUTORS               CPU USED    MEMORY USED    WORKLOADS  CONNECTED
nuc-01  homelab  draining  server:vagabond-1:812  10.0.4.21:51432  amd64  containerd,firecracker  1000/4000m  1024/15872MiB  1          2026-09-28 09:14:03Z
pi-02   homelab  enabled   server:vagabond-2:790  10.0.4.35:40118  arm64  containerd              0/4000m     0/7680MiB      0          2026-09-28 09:14:07Z

$ vagabond node status
No agent nodes are connected.
```

Under the table, one line per unavailable executor gives the error its last
check failed with:

```shell
$ vagabond node status
NAME    POOL     STATUS   SERVER                 ADDRESS          ARCH   EXECUTORS                            CPU USED    MEMORY USED    WORKLOADS  CONNECTED
nuc-01  homelab  enabled  server:vagabond-1:812  10.0.4.21:51432  amd64  containerd,firecracker(unavailable)  1000/4000m  1024/15872MiB  1          2026-09-28 09:14:03Z

nuc-01: firecracker is unavailable: asking containerd at /run/containerd/containerd.sock for its plugins: ... timeout
```

| Exit | Meaning |
|---|---|
| `0` | Printed, including no connected nodes |
| `1` | Server error, or arguments given |

### `node disable` and `node enable`

```text
vagabond node disable [options] <name>
vagabond node enable [options] <name>
```

`disable` stops new work going to an agent node. Plans and dispatches reject
the node as `node-disabled`, saying when and by whom; the rest of its pool
still takes work. Workloads already running on it are left to finish. `enable`
lets new work go there again, and ends a [drain](#node-drain). Both take only
the [client flags](#connecting-to-the-server).

The node must be connected to the server the command talks to, or to one it
has [joined](deployment.md#multiple-servers); a name it does not know fails
with `no node named "<name>" is connected to this server or one it has
joined`. The
change is kept in the store under the node's name, so it survives the agent
reconnecting and the server restarting, and applies to every server sharing
the store: the one asked at once, the others within 5 seconds. "By whom", the
token needed and a repeated disable keeping the first time and name are as for
[`provider disable`](#provider-disable-and-provider-enable). A repeated disable
also keeps a drain's deadline.

```shell
$ vagabond node disable nuc-01
Node "nuc-01" is now disabled.

$ vagabond node enable nuc-01
Node "nuc-01" is now enabled.
```

| Exit | Meaning |
|---|---|
| `0` | Changed, or already as asked |
| `1` | Server error, a node not connected to the server, or not exactly one argument |

### `node drain`

```text
vagabond node drain [options] <name>
```

Takes an agent node out of service, for maintenance or to remove it. The node
is disabled as `node disable` does it, and the workloads still running on it
once the deadline passes are cancelled. A cancelled workload's job takes its
next attempt on another node or provider when its
[`retry`](job-specification.md#retry-block) block sets `reroute = true` and
attempts remain; otherwise its dispatch ends `unanswered`. A workload that
ends before the deadline keeps its outcome.

The server tells the node what to cancel in the answer to the node's next
report, so cancelling starts up to 10 seconds after the deadline. The node
stays disabled once its workloads are gone, until `node enable`. Draining it
again replaces the deadline.

| Flag | Default | Description |
|---|---|---|
| `-deadline <duration>` | `1h` | How long the node's workloads have to finish, such as `30m`. `0` cancels them at the next report |

Flags go before the name. The node must be connected to the server asked, and
the token needed is as for `node disable`.

```shell
$ vagabond node drain -deadline 30m nuc-01
Node "nuc-01" is draining: workloads still running at 2026-09-28 10:00:00Z (in 30m0s) will be stopped.
```

| Exit | Meaning |
|---|---|
| `0` | Drained |
| `1` | Server error, a node not connected to the server, a negative `-deadline`, or not exactly one argument |

## Provider commands

### `provider status`

```text
vagabond provider status [options] [name]
```

Lists the providers the server is configured with, one row each: whether each
can take work, and the share of each [quota pool](quotas.md) it has left this
period. Given a provider's name, shows its pools in full.

Figures are provider totals across every namespace. No provider is contacted:
usage comes from the server's last [snapshot](quotas.md#usage-snapshot), whose
time and age are printed under the output.

Usage counts settled charges plus what running jobs have reserved, at their
declared resources for their full timeout. It falls when those jobs settle at
what they actually took. Takes only the
[client flags](#connecting-to-the-server).

**List.** One row per provider, by tier and then name, which is the order work
goes to them.

| Column | Description |
|---|---|
| `PROVIDER` | Provider label |
| `TIER` | Operator's preference, lower first |
| `STATUS` | `healthy`; `unhealthy` when its last health check failed; `disabled` when its configuration or an operator turns it off |
| `QUOTA LEFT` | Each pool's name and whole percent left, rounded down and `0%` once a pool is spent; `no quota` for a provider with no pools |

```shell
$ vagabond provider status
PROVIDER         TIER  STATUS   QUOTA LEFT
gcp-cloud-run    0     healthy  cpu 95%, memory 94%
ibm-code-engine  0     healthy  cpu 100%, memory 100%
homelab          1     healthy  no quota

Usage as of 2026-11-10 09:43:17Z (4s ago).
```

**One provider.** Its fields, then its [`meta`](configuration.md#meta-block)
sorted by key when it has any, then one row per pool.

| Column | Description |
|---|---|
| `POOL` | Pool name |
| `USED` | Charged this period, rounded to a whole number |
| `LIMIT` | The pool's limit |
| `UNIT` | The unit both figures are in: `executions`, `GB-seconds`, `vCPU-seconds` or `seconds` |
| `LEFT` | Whole percent left, as in the list |
| `PERIOD` | When the pool resets: `daily` or `monthly` |

```shell
$ vagabond provider status gcp-cloud-run
Name   = gcp-cloud-run
Tier   = 0
Status = healthy

Meta
groups = free,us
region = us-central1

POOL    USED    LIMIT    UNIT          LEFT  PERIOD
cpu     9,431   192,000  vCPU-seconds  95%   monthly
memory  18,843  360,000  GB-seconds    94%   monthly

Usage as of 2026-11-10 09:43:17Z (4s ago).
```

A disabled provider has a `Disabled` field under `Status`: `in configuration`,
or `at <time> by <name>` when an operator disabled it, without `by` when they
presented neither a token nor a client certificate. A provider with no pools prints
`No quota pools.` under its fields. A name no provider has fails with
`Error: no provider is named "<name>". Configured: ...`, listing the configured
names.

```shell
$ vagabond provider status gcp-cloud-run
Name     = gcp-cloud-run
Tier     = 0
Status   = disabled
Disabled = at 2026-11-21 10:00:00Z by alice
...
```

| Exit | Meaning |
|---|---|
| `0` | Printed |
| `1` | Server error, a name no provider has, or more than one argument |

### `provider disable` and `provider enable`

```text
vagabond provider disable [options] <name>
vagabond provider enable [options] <name>
```

`disable` stops new work going to a provider without editing the
configuration or restarting. Plans and dispatches reject it as
`provider-disabled`, saying when and by whom. Executions already running on it
are left to finish. `enable` lets new work go there again. Both take only the
[client flags](#connecting-to-the-server).

The change is kept in the store, so it survives a restart and applies to every
server sharing the store. The server the command talks to applies it at once,
and the others within 5 seconds. "By whom" is the name of the token given with
`-token` or, on a server without tokens, the common name on the client
certificate given with `-tls-cert`, and empty with neither. On a server that
declares tokens both commands need a management token. Disabling a provider
again keeps the first time and name.

`enable` refuses a provider the configuration turns off with
`enabled = false`, since only the configuration can turn that one on.

```shell
$ vagabond provider disable gcp-cloud-run
Provider "gcp-cloud-run" is now disabled.

$ vagabond provider enable gcp-cloud-run
Provider "gcp-cloud-run" is now healthy.
```

`enable` prints the state the provider is in afterwards: `healthy`, or
`unhealthy` when its last health check failed.

| Exit | Meaning |
|---|---|
| `0` | Changed, or already as asked |
| `1` | Server error, a name no provider has, `enable` on a provider the configuration turns off, or not exactly one argument |

## System commands

### `system gc`

```text
vagabond system gc [options]
```

Has the server run its hourly garbage collection at once, in every
namespace, under its configured retention. It deletes the output of
executions that ended more than `log_retention` ago (7 days by default),
then every dispatch done more than `execution_retention` ago (30 days by
default), with its executions, then every event written more than
`event_retention` ago (7 days by default), and on a server with a
[`cache` block](configuration.md#cache-block) every cache saved more than its
`max_age` ago (7 days by default). A dispatch still running, or with an
execution still releasing, is never deleted. Takes only the
[client flags](#connecting-to-the-server); on a server that declares tokens
it needs a management token. See
[Background services](background-services.md#garbage-collection).

It prints how many executions lost their output, and how many dispatches,
executions, events and caches were deleted. `Caches deleted` is `0` on a
server without a `cache` block.

```shell
$ vagabond system gc
Output deleted     = 12
Dispatches deleted = 3
Executions deleted = 4
Events deleted     = 5120
Caches deleted     = 2
```

| Exit | Meaning |
|---|---|
| `0` | Collected, including when nothing was old enough |
| `1` | Server error, among them a cache bucket that could not be pruned, a token that is not a management token, or any argument |

## `server`

```text
vagabond server [options]
```

Runs the server until SIGINT or SIGTERM: the HTTP API under `/v1`, backed by
the configured providers and store, on the `server` block's `bind` address
(`127.0.0.1:4747` by default), the agent listener on `agent_bind`
(`127.0.0.1:4748` by default), with a `proxy` block the
[service proxy](api.md#service-proxy) on its `bind` (`0.0.0.0:4750` by
default), and with `peer_bind` the listener other servers dial. Requires a
`store` block unless `-dev` is given. See [configuration](configuration.md)
and [deployment](deployment.md).

- The API is served over TLS when the `tls` block names a certificate and key.
  When it also names a `ca`, every route but `/v1/health`, `/v1/health/live`
  and the `/.well-known` routes requires a client certificate. `token` blocks
  require an API token on every route but those.
- An `agent_bind` beyond loopback requires an `agent_tls` block, so every
  agent presents a certificate, and a `peer_bind` beyond loopback requires a
  `peer_tls` block.
- With `join`, the server joins the servers listed and shares its agent nodes
  with them ([Multiple servers](deployment.md#multiple-servers)).
- With a [`vault` block](configuration.md#vault-block), tasks with a `vault`
  block log in to Vault at submit with an identity the server signs, and read
  secrets into their environment through their templates.
- Every server signs identities, for Vault logins and for tasks'
  [`identity` blocks](job-specification.md#identity-block). The signing keys
  are kept in the store, rotated every 30 days, and published at
  `/.well-known/jwks.json`; with `oidc_issuer`, discovery is answered at
  `/.well-known/openid-configuration`.
- With a `proxy` block, requests for [services](services.md) are taken on
  their own listener, over TLS when its `tls` block names a certificate and
  key. Without one, services are still deployed but nothing answers at their
  hostnames.
- Any listener that stops on its own stops the server, so the API never
  answers while agents or the proxy cannot.
- Stopping the server drains requests and leaves running dispatches to the
  next server, which resumes them once their leases lapse.

| Flag | Default | Description |
|---|---|---|
| `-config <path>` | `$VAGABOND_CONFIG`, then the search path | Configuration file, or a directory whose `.hcl` files are all loaded |
| `-dev` | `false` | Keep jobs, executions, deployments, quota usage, disabled providers and signing keys in memory, lost on exit. A `store` block is ignored with a warning |
| `-log-level <level>` | `info` | `debug`, `info`, `warn` or `error`. Requests log at `debug`, dispatches at `info` |
| `-log-json` | off | Write each log line as JSON in place of text ([logging](logging.md)) |
| `-telemetry-bind <addr>` | off | Serve Prometheus metrics at `/metrics` on this address ([telemetry](telemetry.md)) |
| `-pprof` | off | Serve Go's profiles under `/debug/pprof/` on the `-telemetry-bind` address too |
| `-trace-endpoint <url>` | off | Send traces to this OTLP gRPC collector: `http://` for plain text, `https://` for TLS |
| `-trace-sample-rate <rate>` | `1` | The share of traces kept, from 0 to 1 |

**Configuration discovery:** `-config`, else `$VAGABOND_CONFIG`, else the first
that exists of:

1. `./vagabond.hcl`
2. `<user config dir>/vagabond/config.hcl` (`$XDG_CONFIG_HOME` or
   `~/.config` on Linux, `~/Library/Application Support` on macOS)
3. `/etc/vagabond.d`

A path named by the flag or the variable that does not exist is an error; it
does not fall through to the search path.

**Startup sequence:**

1. Load configuration and build the providers.
2. Refresh every provider's capabilities. A provider that does not answer is
   marked unhealthy and rejected with `provider-unhealthy` until a later
   refresh succeeds; the server still starts, warning
   `Some providers did not answer: <error>`.
3. Read every `token` block's secret, and build the Vault client from the
   `vault` block. Nothing is sent to Vault.
4. Without `-dev`: connect to the store, apply migrations and verify the
   schema (see [database](database.md)).
5. Load the `tls` files, warning when `bind` is beyond loopback and the API
   checks neither tokens nor client certificates. Listen for agents, with a
   `proxy` block for services' requests, and on `bind`.
6. Read which providers are disabled and read the signing keys, making the
   first when the store has none; claim dispatches
   whose lease lapsed and reap stale reservations. Then serve the API. The
   proxy serves once it has built its routes, and the first deploy pass runs
   at once, beside serving.

**Shutdown:** in-flight requests drain, on the proxy as on the API, and the
proxy then settles the quota it still holds for services. Running dispatches
are left to the next server, which resumes them once their leases lapse (see
[background services](background-services.md)).

**Logs:** one line per event on stderr, `key=value` text or JSON with
`-log-json`, each naming its `component`; see [logging](logging.md).

**Startup errors (exit 1):**

| Message | Cause |
|---|---|
| `no configuration found. Looked in vagabond.hcl, <user dir>/vagabond/config.hcl, /etc/vagabond.d. Pass -config or set VAGABOND_CONFIG` | Nothing on the search path |
| `configuration not found: <-config\|VAGABOND_CONFIG> names <path>, which cannot be read: ...` | `-config` or `$VAGABOND_CONFIG` names a missing path; the message names the source |
| Configuration diagnostics | Invalid configuration, rendered like job diagnostics |
| `No providers are configured, so there is nothing to run on.` | No `provider` blocks |
| `token "<name>": ...` | A token's secret cannot be read, or is under 16 bytes |
| `tokens "<a>" and "<b>" have the same secret` | Two `token` blocks resolve to one secret |
| `vault ca: loading the CA from <path>: ...` | The `vault` block's `ca` missing or not PEM |
| `vault client for <address>: ...` | A malformed `VAULT_*` variable in the server's environment ([`vault` block](configuration.md#vault-block)) |
| `The server needs a store block, or -dev to keep everything in memory.` | No `store` block and no `-dev` |
| `could not open the store: ...` / `could not prepare the store: ...` | Store unreachable, migration or schema check failed |
| `loading the certificate <cert>: ...` | `tls`, `agent_tls`, `peer_tls` or the `proxy` block's `tls` certificate or key unreadable or mismatched |
| `loading the CA from <path>: ...` | `tls`, `agent_tls` or `peer_tls` `ca` missing or not PEM |
| `agent_bind <addr> is reachable beyond this machine: add agent_tls ...` | Non-loopback `agent_bind` with no `agent_tls` |
| `peer_bind <addr> is reachable beyond this machine: add peer_tls ...` | Non-loopback `peer_bind` with no `peer_tls` |
| `listening for agents on <addr>: ...` | Agent address in use or not bindable |
| `listening for other servers on <addr>: ...` | `peer_bind` in use or not bindable |
| `listening for services' requests on <addr>: ...` | The `proxy` block's `bind` in use or not bindable |
| `could not read quota usage: ...` | The store opened but the quota ledger could not be loaded |
| `listening for API requests on <addr>: ...` | API `bind` address in use or not bindable |
| `invalid value "<value>" for flag -log-level: use debug, info, warn or error` | Bad log level |
| `invalid value "<value>" for flag -trace-sample-rate: use a number from 0 to 1` | Bad sample rate |
| `-pprof needs -telemetry-bind, the address pprof is served on` | `-pprof` without `-telemetry-bind` |
| `-trace-endpoint "<value>" is not a URL with http:// for plain text or https:// for TLS, ...` | A collector without its scheme |
| `listening for telemetry on <addr>: ...` | `-telemetry-bind` address in use or not bindable |

With `-dev` and a `store` block present, the server warns
`Running with -dev: the store block is ignored and everything is kept in memory.`
With a `bind` beyond loopback, no `tls` `ca` and no `token` block, it warns
`The API on <addr> is reachable beyond this machine and accepts any client. ...`.

```bash
vagabond server -config /etc/vagabond.d -log-level debug
vagabond server -dev -config ./vagabond.hcl
```

Exit `0` on a clean shutdown.

## `agent`

```text
vagabond agent [options]
```

Runs the agent on a node: dials the server's agent address, registers the node
into a pool, and runs the workloads the server sends on the node's containerd,
and in Firecracker microVMs through vagabond-firecracker with `-firecracker`,
until SIGINT or SIGTERM. A [service](services.md)'s instances run the same
way, reached through tunnels on the agent's connection, and the agent stops
one that has gone its pool's `idle` without a request. Workloads keep running
when the agent stops, and it finds them again when it starts. See
[agent](agent.md) for requirements,
cgroup setup and pools, and [containerd](containerd.md) and
[Firecracker](firecracker.md) for each executor's workloads.

**Requirements** (checked before the node registers): cgroup v2, access to
containerd's socket, and permission to create cgroups under the agent's own
(`Delegate=yes` under systemd, or `--cgroupns=host` with `/sys/fs/cgroup`
writable in a container). With `-firecracker`, containerd's devmapper
snapshotter and a vagabond-firecracker answering on the socket too.

| Flag | Default | Description |
|---|---|---|
| `-server <addr>[,<addr>...]` | `127.0.0.1:4748` | Servers' agent addresses (`agent_bind`), not their API addresses. The agent connects to one, starting with the last that answered, and moves to the next when it goes away |
| `-pool <name>` | `default` | Pool the node joins. Jobs reach it through a `containerd` or `firecracker` provider whose `pool` is this name |
| `-name <name>` | certificate's common name with TLS, else hostname | Node name, shown in `node status` and as the execution's provider ID. With TLS it must match the certificate |
| `-tls-ca <path>` | none | CA file or directory the server's certificate chains to. With `-tls-cert` and `-tls-key`: all three or none. Not read from `$VAGABOND_TLS_CA`, which is the client commands' |
| `-tls-cert <path>` | none | This agent's certificate; its common name is the node's name |
| `-tls-key <path>` | none | This agent's private key |
| `-tls-server-name <name>` | host part of each `-server` address | Name every server's certificate must carry |
| `-label <key>=<value>` | none | Node label, repeatable. Published as `node.label.<key>` for [constraints](job-specification.md#attributes). Same rules as `-meta`: a key twice is an error |
| `-cpu <millicores>` | `0` (no cap) | Cap on CPU the agent offers |
| `-memory <MiB>` | `0` (no cap) | Cap on memory the agent offers |
| `-containerd <path>` | `/run/containerd/containerd.sock` | containerd socket |
| `-firecracker` | off | Run workloads in microVMs as well, through a vagabond-firecracker the agent starts |
| `-firecracker-uid <uid>`, `-firecracker-gid <gid>` | `990` | User and group Firecracker runs as |
| `-firecracker-uplink <interface>` | the default route's | Interface microVM traffic leaves through |
| `-data-dir <path>` | `/var/lib/vagabond` | Where workload output, files and cache copies are kept. In a container, must be the same path inside and out |
| `-max-log-mib <MiB>` | `16` | How much of each workload's output the node keeps, its front dropped past it. At least the server's `max_log_mib`, or the server keeps less |
| `-cache-max-mib <MiB>` | `5120` | How much of the caches it restores and saves the node keeps under `<data-dir>/caches`, least recently used going first; `0` keeps only the copy last used ([cache copies](agent.md#cache-copies)) |
| `-image-retention <duration>` | `168h` | How long an image no workload has used is kept before it is removed; `0` keeps every image ([agent workloads](agent.md#workloads)) |
| `-cgroup-parent <path>` | agent's own cgroup | Operator-prepared cgroup to create workloads under, instead of delegating from the agent's own |
| `-host-network` | off | Run containers on the node's own network. Off, each container gets its own network, which reaches the internet but not the node or its private networks unless the task sets `network.private` ([containerd networking](containerd.md#networking)). On, the node's containers host no [services](services.md), since instances would contend for one port |
| `-container-pool <cidr>` | `172.30.0.0/16` | Range container addresses come from. Must not overlap a network the node routes to |
| `-dns <address>` | `1.1.1.1` | Name server microVMs, and containers whose task does not set `network.private`, resolve through |
| `-cni-path <dir>` | `/opt/cni/bin` | Directory holding the CNI plugins `ptp`, `host-local` and `loopback`; the image has them there |
| `-cap-add <capability>` | none | A capability containers get beyond the eight they keep, repeatable ([containerd hardening](containerd.md#hardening)) |
| `-no-userns` | off | Run containers without a user namespace of their own, so root in a container is root on the node |
| `-read-only-root` | off | Make each container's root filesystem read-only, with `/tmp` writable |
| `-log-level <level>` | `info` | `debug`, `info`, `warn` or `error`. vagabond-firecracker logs at the same level |
| `-log-json` | off | Write each log line as JSON in place of text; vagabond-firecracker's own lines stay text ([logging](logging.md)) |
| `-telemetry-bind <addr>`, `-pprof`, `-trace-endpoint <url>`, `-trace-sample-rate <rate>` | off, off, off, `1` | Metrics, profiles and traces, as on the server ([telemetry](telemetry.md)) |

**Capacity** is the smallest of the host's CPU and memory, the limits on the
agent's cgroup, and `-cpu` / `-memory`. Workloads run in the containerd
namespace `vagabond`.

**Startup errors (exit 1):**

| Message | Cause |
|---|---|
| `Reading the node: ...` | Host CPU, memory or cgroup could not be read |
| cgroup delegation error | No `-cgroup-parent` and the agent's cgroup cannot be delegated |
| containerd error | Socket missing or not reachable |
| `... devmapper snapshotter ...` | `-firecracker` given, and containerd has no working devmapper snapshotter |
| `vagabond-firecracker at <socket> does not answer: ...` | `-firecracker` given, and the daemon is not serving |
| `Finding workloads from before: ...` | Recovering existing workloads failed, or writing the containers' firewall rules |
| `the CNI plugin <name>: ...` | A CNI plugin missing from `-cni-path`, without `-host-network` |
| `unknown capability "CAP_<name>"` | A `-cap-add` name the kernel does not know |
| `containerd's <snapshotter> snapshotter cannot mount images ID-mapped, ...` | containerd older than 2.0, or Linux older than 5.19, without `-no-userns` |
| `-tls-ca, -tls-cert and -tls-key go together: set all three or none` | Some TLS flags without the others |
| `-name "<name>" does not match the certificate's common name "<cn>"` | `-name` disagrees with the certificate |
| `loading the certificate <cert>: ...` / `loading the CA from <path>: ...` | TLS files unreadable or not PEM |
| `-tls-server-name needs -tls-ca, -tls-cert and -tls-key` | `-tls-server-name` given with no TLS files |
| `the agent's certificate has no common name` | TLS certificate has an empty CN |
| `Invalid -max-log-mib <n>: a node keeps at least 1 MiB of each workload's output.` | `-max-log-mib` below 1 |
| `Invalid -image-retention <duration>: use a duration of 0 or more.` | `-image-retention` below 0 |
| `Invalid -cache-max-mib <n>: use 0 or more; 0 keeps only the copy last used.` | `-cache-max-mib` below 0 |
| `emptying the cache staging directory: ...` / `creating the cache <dir> directory: ...` | `<data-dir>/caches` cannot be written |
| `Invalid -server address "<addr>": use host:port, such as 10.0.0.5:4748.` | A `-server` address without a port |
| `invalid value "<value>" for flag -log-level: use debug, info, warn or error` | Bad log level |
| Telemetry flag errors | As on the server |

```bash
vagabond agent \
  -server 10.0.4.2:4748 \
  -pool homelab \
  -label disk=ssd \
  -cpu 4000 -memory 15872 \
  -tls-ca /etc/vagabond/ca.pem \
  -tls-cert /etc/vagabond/box1.pem \
  -tls-key /etc/vagabond/box1-key.pem
```

On start the agent logs one `msg=node` line on stderr with the node's name,
pool, capacity and workload cgroup.
