---
title: "Writing Jobs"
description: "Writing Vagabond job files, one block at a time: a first task, parameters and metadata, resources and timeouts, routing, constraints and affinities, and a service that answers HTTP, each checked with job validate and job plan."
weight: 35
---

A job file names a job and the tasks it runs. Each task has a `driver`, which
says what kind of work it is, and a `config` block, which says what to run.
Every other block is optional: it sizes a task, takes values at each run, or
limits where the job may run. The job says what it needs, and the server
chooses where each task runs.

These pages start from a job with one task and add one block per page, using
a CI job, `static-analysis`, as the running example. Each step is checked with
`job validate`, which needs no server, and `job plan`, which shows where the
job would run without running it.

![A job file holds one job. Its parameterized block is checked when a run is submitted, against the metadata the run supplies. Its routing block, with the providers list, constraints and affinities, and each task's resources and timeout are read by admission and ranking to choose a provider for the task. Each task's config and env are handed to the chosen provider, which runs the image sized by resources and stops it at timeout.](../../docs/assets/job-anatomy.svg)

## The Finished Job

`static-analysis` runs make targets against a commit of a public GitHub
repository, on Cloud Run, Code Engine or a homelab pool, within their free
quota:

```hcl
job "static-analysis" {
  parameterized {
    meta "repo" {}
    meta "commit" {}
    meta "targets" {}
  }

  routing {
    providers    = ["gcp-cloud-run", "ibm-code-engine", "homelab"]
    max_cost_usd = 0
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

    resources {
      cpu    = 2000
      memory = 3814
    }

    timeout = "20m"
  }
}
```

| Block | What it does | Page |
|---|---|---|
| `task`, `driver`, `config` | The image and the command the task runs | [Your First Job](first-job.md) |
| `parameterized` | The values every run must supply, which reach the task as environment variables | [Parameters and Metadata](parameters-and-metadata.md) |
| `resources`, `timeout` | The CPU, memory and time the task needs, checked against each provider and charged to its quota | [Resources and Timeouts](resources-and-timeouts.md) |
| `routing` | Which providers may run the job, and whether it may cost money | [Routing](routing.md) |

[Constraints and Affinities](constraints-and-affinities.md) adds requirements
and preferences on what a provider publishes about itself, which
`static-analysis` does not need.

A job that answers HTTP requests instead of running to completion is a
service, a job of `type = "service"`: [Writing a Service](services.md) builds
one. Every block and attribute is in the
[job specification](../../docs/job-specification.md).

{{< cards >}}
  {{< card link="first-job/" title="Your First Job" icon="document-text" subtitle="One container task: validated, planned, run, and its output read back." >}}
  {{< card link="parameters-and-metadata/" title="Parameters and Metadata" icon="variable" subtitle="Values each run must supply, how they reach the task, and what dispatch refuses." >}}
  {{< card link="resources-and-timeouts/" title="Resources and Timeouts" icon="chip" subtitle="What a task asks for, how a plan checks it against each provider, and what it charges against quota." >}}
  {{< card link="routing/" title="Routing" icon="switch-horizontal" subtitle="Which providers a job may use, how tiers order them, and staying within free quota." >}}
  {{< card link="constraints-and-affinities/" title="Constraints and Affinities" icon="adjustments" subtitle="Requirements that reject providers, and preferences that rank them." >}}
  {{< card link="services/" title="Writing a Service" icon="globe-alt" subtitle="A job that answers HTTP: deployed with job register, reached through the server's proxy, and stopped." >}}
{{< /cards >}}
