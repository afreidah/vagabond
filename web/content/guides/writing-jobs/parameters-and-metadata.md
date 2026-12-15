---
title: "Parameters and Metadata"
description: "Declare the metadata every run of a job must supply, pass it to the task as environment variables, and see what validate, plan and dispatch refuse."
weight: 20
---

`hello` runs the same command every time. A parameterized job takes values at
each run, so one registered job serves every repository, commit or target.
This page writes the first part of `static-analysis`: the values a CI workflow
supplies, and the command that uses them.

## Step 1: Declare the Parameters

```hcl
job "static-analysis" {
  parameterized {
    meta "repo" {}
    meta "commit" {}
    meta "targets" {}
  }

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
  }
}
```

| Setting | Effect |
|---|---|
| `meta "repo" {}` | Every run must supply this key, with `-meta repo=<value>` |
| `$VAGABOND_META_REPO` | Each key reaches the task as an environment variable: `VAGABOND_META_` and the key upper-cased |

The command fetches the one commit, then runs the make targets. The shell
reads the variables when the task runs, so the job file needs no value for
them. A key may also be marked `optional` or `secret`; see the
[`parameterized` block](../../docs/job-specification.md#parameterized-block).

## Step 2: Validate With and Without Values

`job validate` needs every required key, as a run does:

```shell
$ vagabond job validate static-analysis.vagabond.hcl
Error: Unset metadata for job "static-analysis"

  on static-analysis.vagabond.hcl line 17, in job "static-analysis":
  17:     meta "repo" {}

This job requires metadata that was not supplied: repo, commit, targets. Pass
each one with -meta <key>=<value>.

$ vagabond job validate -meta repo=afreidah/vagabond -meta commit=5fbb16230b8b \
    -meta targets="vet lint" static-analysis.vagabond.hcl
Job specification static-analysis.vagabond.hcl is valid.
```

## Step 3: Register It

A parameterized job is registered once and run by name:

```shell
$ vagabond job register static-analysis.vagabond.hcl
```

Registering takes no values: the job is stored as written, and each dispatch
brings its own.

## Step 4: Plan and Dispatch by Name

`job plan` and `job dispatch` take the registered job's name and exactly the
declared keys. A key the job does not declare is refused, and so is a missing
one:

```shell
$ vagabond job plan -meta repo=a/b -meta commit=c -meta targets=lint -meta branch=main static-analysis
Error: job "static-analysis" does not declare metadata branch; declare each in a meta block in parameterized

$ vagabond job plan -meta repo=a/b static-analysis
Error: job "static-analysis" requires metadata that was not supplied: commit, targets
```

With all three keys, a dispatch runs:

```shell
$ vagabond job dispatch -meta repo=afreidah/vagabond -meta commit=5fbb16230b8b \
    -meta targets="vet lint fmt-check govulncheck" static-analysis
```

[Resources and Timeouts](resources-and-timeouts.md) sizes the task next.
[Running CI on Free Cloud Quota](../ci-on-free-quota.md) dispatches the job
from a CI workflow, and [Following and Finding Runs](../following-runs.md)
shows its output.
