---
title: "Writing a Job Plugin"
linkTitle: "Writing a Job Plugin"
description: "Build a job plugin in Ruby that pulls Docker Hub images through a mirror, gives tasks a default timeout, refuses foreign checkouts, credentials, unpinned images and private networks, and serves each namespace's secrets, then run it against a dev server."
weight: 60
---

This guide builds `guardrails`, a job plugin in Ruby that keeps the jobs in a
namespace to a policy. Every job submitted to the server passes through it
before the server accepts it, and it:

- **changes** a job: Docker Hub images are pulled through a mirror instead,
  and a task with no timeout gets the namespace's default
- **refuses** a job that checks out a repository outside the allowed ones,
  carries a credential in its environment or arguments, runs an image with no
  version, or asks for private networks where they are forbidden
- **serves secrets**: a task's `secret` block naming the plugin reads the
  values its namespace is given

The finished plugin is
[`examples/job-plugins/guardrails`](https://github.com/afreidah/vagabond/tree/main/examples/job-plugins/guardrails).

## Overview

A job plugin is a gRPC server. Vagabond's server is its client, and calls it
while a job is registered, dispatched, run or planned, and for a task's
secrets at each run:

| Call | What the plugin answers |
|---|---|
| `Describe` | Its name, and which hooks it takes: any of `mutate`, `validate` and `fetch` |
| `Mutate` | Its change to the job, as an RFC 6902 JSON patch, and warnings for the submitter |
| `Validate` | The reasons it refuses the job, none to allow it, and warnings |
| `Fetch` | One secret's keys and values |

Each hook is sent the job in its JSON form, the one `vagabond job validate
-json` prints. Mutate runs first, so validate sees the job with every plugin's
changes applied. When each hook is called, how changes are kept with a
registered version, and what a plugin that is down does to submissions are in
[Job Plugins](../docs/job-plugins.md).

The plugin's files:

| File | Contents |
|---|---|
| `guardrails.rb` | The gRPC service, its command line, and the server it runs |
| `policy.rb` | The rules: what to change, what to refuse, and which secrets each namespace reads. Plain Ruby, no gRPC |
| `guardrails.yml` | The policy the rules read |
| `lib/` | The protocol's Ruby stubs, generated |
| `test/` | Tests of the rules alone, and of the plugin over gRPC |
| `server.hcl`, `lint.vagabond.hcl`, `unruly.vagabond.hcl` | A dev server that calls the plugin, a job it changes and allows, and a job it refuses |

## Prerequisites

- Ruby 3.4 and Bundler
- The `vagabond` binary, for a dev server and the CLI
- A checkout of the repository, for the protocol and the example

## Step 1: Generate the Stubs

The protocol is
[`jobplugin/v1/jobplugin.proto`](https://github.com/afreidah/vagabond/blob/main/jobplugin/v1/jobplugin.proto).
The repository's `buf.gen.yaml` writes its Ruby stubs into the plugin's `lib/`
with buf's hosted Ruby plugins, limited to the job plugin service:

```yaml
  - remote: buf.build/protocolbuffers/ruby:v37.0
    out: examples/job-plugins/guardrails/lib
    types:
      - vagabond.jobplugin.v1.JobPlugin
  - remote: buf.build/grpc/ruby:v1.86.1
    out: examples/job-plugins/guardrails/lib
    types:
      - vagabond.jobplugin.v1.JobPlugin
```

`make generate` runs it:

```shell
$ make generate
go tool buf generate
$ ls examples/job-plugins/guardrails/lib/jobplugin/v1/
jobplugin_pb.rb  jobplugin_services_pb.rb
```

`jobplugin_pb.rb` holds the messages and `jobplugin_services_pb.rb` the
service. The `Gemfile` pins the gems those plugin versions generate for:

```ruby
gem 'google-protobuf', '~> 4.37'
gem 'grpc', '~> 1.86'
gem 'logger', '~> 1.7'
```

Install them from the plugin's directory:

```shell
$ cd examples/job-plugins/guardrails
$ bundle install
```

A plugin outside this repository generates the same stubs from the proto with
`protoc` or buf, in whatever language it is written in.

## Step 2: Describe the Plugin

The service class subclasses the generated `Service` and defines one method
per call. `describe` names all three hooks and no operations, so the server
calls it for every operation:

```ruby
class Plugin < V1::JobPlugin::Service
  # --- a plugin judging by policy and logging what it decided to logger ---
  def initialize(policy, logger)
    super()
    @policy = policy
    @logger = logger
  end

  # --- every hook, for every operation, so no operations are listed ---
  def describe(_request, _call)
    V1::DescribeResponse.new(name: 'guardrails', version: VERSION, hooks: %i(HOOK_MUTATE HOOK_VALIDATE HOOK_FETCH))
  end
```

A plugin that only validates would list `HOOK_VALIDATE` alone, and one that
only cares about registrations would add `operations: %i(OPERATION_REGISTER)`.
Operations limit mutate and validate only; a plugin that lists `HOOK_FETCH`
is asked for every secret that names it.

## Step 3: Read the Job

`mutate` and `validate` are sent a `HookRequest`: the operation, the
namespace, the caller's token name, and the job as JSON bytes. What a plugin
reads is exactly what `job validate -json` prints, so that is the way to see
the paths a rule needs:

```shell
$ vagabond job validate -json lint.vagabond.hcl | jq .task[0].config
{
  "args": [
    "run",
    "./..."
  ],
  "image": "golangci/golangci-lint:v2.1"
}
```

A field the job file leaves unset is absent, not `null`, so the rules use
`dig` and `key?` rather than expecting every field.

## Step 4: Change the Job

The rules are in `policy.rb`. Each change is a JSON patch operation with a
note for the submitter. `mirrored` rewrites a Docker Hub image to the mirror,
leaving an image on any other registry alone:

```ruby
# --- task's Docker Hub image, pulled through the mirror instead ---
def mirrored(task, index)
  image = task.dig('config', 'image')
  return unless @mirror && image.is_a?(String) && docker_hub?(image)

  path = image.split('/', 2).then { |first, rest| DOCKER_HUB.include?(first) ? rest : image }
  path = "library/#{path}" unless path.include?('/')

  Change.new({ 'op' => 'replace', 'path' => "/task/#{index}/config/image", 'value' => "#{@mirror}/#{path}" },
             "task #{task['name']} pulls #{image} through #{@mirror}")
end
```

`timed` adds the namespace's default to a task that sets no timeout. The path
does not exist yet, so the operation is `add`; a service runs until stopped
and takes no timeout, so `changes` skips this rule for one:

```ruby
# --- task's timeout, the namespace's default when the task sets none ---
def timed(task, index, timeout)
  return if timeout.nil? || task.key?('timeout')

  Change.new({ 'op' => 'add', 'path' => "/task/#{index}/timeout", 'value' => timeout },
             "task #{task['name']} sets no timeout, so it is given #{timeout}")
end
```

The service's `mutate` answers with every change as one patch, and the notes
as warnings:

```ruby
# --- the policy's changes as one patch, with a note on each for the submitter ---
def mutate(request, _call)
  job = JSON.parse(request.job)
  changes = @policy.changes(request.namespace, job)
  return V1::MutateResponse.new if changes.empty?

  log(request, job, "changed: #{changes.map(&:note).join('; ')}")
  V1::MutateResponse.new(patch: JSON.generate(changes.map(&:op)).b, warnings: changes.map(&:note))
end
```

- An empty answer is no change.
- `patch` is a `bytes` field, which protobuf only accepts as a binary string,
  hence `.b`.
- The patch must apply to the job as sent. One that does not, or a path the
  JSON form does not have, is a call with no usable answer, and the server
  applies the plugin's failure policy.

## Step 5: Refuse the Job

Each refusal is a violation: a `code` that stays the same across releases,
for scripts, and a `message` for the submitter. `repository` refuses a
checkout from outside the namespace's allowed prefixes:

```ruby
# --- task's checkout, refused from outside the allowed repositories ---
def repository(task, allowed)
  repo = task.dig('source', 'repository')
  return if allowed.nil? || repo.nil? || allowed.any? { |prefix| repo.start_with?(prefix) }

  Violation.new('source-repository',
                "Task #{task['name']} checks out #{repo}, which is not under #{allowed.join(' or ')}.")
end
```

`credentials` looks for the shapes of AWS keys, GitHub and GitLab tokens, and
private keys in every string of a task's `env` and `config`. A credential
passed as secret dispatch metadata is meant to reach the task, and the JSON
form carries those values in `meta`, with the `parameterized` block marking
which keys are secret, so the rule removes them before it looks:

```ruby
# --- each env value and config string of task that holds a credential ---
def credentials(task, secrets)
  leaves(task.slice('env', 'config')).filter_map do |where, value|
    text = secrets.reduce(value) { |rest, secret| rest.gsub(secret, '') }
    kind, = CREDENTIALS.find { |_, pattern| text.match?(pattern) }
    next unless kind

    Violation.new('secret-in-job', "Task #{task['name']}'s #{where} holds what looks like #{kind}. " \
                                   'Pass it as secret dispatch metadata or render it from Vault.')
  end
end

# --- the values of the job's secret metadata, which are meant to be there ---
def secret_values(job)
  declared = job.dig('parameterized', 'meta') || []

  declared.select { |key| key['secret'] }.filter_map { |key| job.dig('meta', key['name']) }.reject(&:empty?)
end
```

`unpinned` refuses an image tagged `latest` or with no tag, and
`private_network` a task asking for private networks in a namespace that
forbids them. The service's `validate` answers with every violation found:

```ruby
# --- every violation the policy finds, none to allow the job ---
def validate(request, _call)
  job = JSON.parse(request.job)
  violations = @policy.violations(request.namespace, job)
  log(request, job, "refused: #{violations.map(&:code).uniq.join(', ')}") unless violations.empty?

  V1::ValidateResponse.new(violations: violations.map { |v| V1::Violation.new(code: v.code, message: v.message) })
end
```

The request carries every metadata value, secrets included, so the plugin
logs only the job's name and what it decided, never the job.

## Step 6: Serve Secrets

`lint.vagabond.hcl` reads its registry token through the plugin. The secret
names the plugin as its provider, and the task reads its keys as
`${secret.registry.<key>}`:

```hcl
secret "registry" {
  provider = "guardrails"
  path     = "ci/registry"
}

env {
  REGISTRY_TOKEN = "${secret.registry.token}"
}
```

At each run the server sends `Fetch` a `FetchRequest`: the namespace, job,
task and execution, the secret's path, and its `env` block if it has one.
`secret` in `policy.rb` looks the path up among the secrets the namespace is
given, and turns each value into a string, since the answer is a map of
strings:

```ruby
# --- the values of the secret at path as strings, nil when namespace may not read one there ---
def secret(namespace, path)
  rules(namespace).fetch('secrets', {})[path]&.transform_values(&:to_s)
end
```

The service's `fetch` answers with them, or refuses with a gRPC status error:

```ruby
# --- the secret at the request's path, refused when its namespace may not read one there ---
def fetch(request, _call)
  values = @policy.secret(request.namespace, request.path)
  raise GRPC::PermissionDenied, "#{request.namespace} may not read #{request.path}" if values.nil?

  @logger.info("fetch #{request.namespace}/#{request.job}/#{request.task} read #{request.path}")
  V1::FetchResponse.new(values: values)
end
```

- Which namespace reads which path is the plugin's decision; the server only
  asks.
- A refusal, or any other failure, fails the run without rerouting it, under
  either failure policy.
- The plugin logs the path, never the values.

## Step 7: Write the Policy

`guardrails.yml` sets the mirror for every job, and each namespace's own
rules and secrets. The credential and pinned-image rules apply everywhere. The
values here are for the demo; a real plugin reads them from its own store:

```yaml
mirror: registry.internal:5000

namespaces:
  ci:
    # --- given to each task of a batch job that sets no timeout ---
    timeout: 30m
    # --- a task's source block may only check out these ---
    repositories:
      - https://github.com/afreidah/
    # --- tasks may not ask for the nodes' private networks ---
    deny_private_network: true
    # --- what a secret block naming guardrails reads, by its path ---
    secrets:
      ci/registry:
        username: ci-bot
        token: demo-registry-token
```

## Step 8: Serve It

`run` serves the plugin with `GRPC::RpcServer` until it gets `INT` or `TERM`.
Without TLS flags it listens in plain text, which the server accepts only on
loopback. `--policy` defaults to the `guardrails.yml` beside the script:

```shell
$ bundle exec ruby guardrails.rb --policy guardrails.yml
I, [2026-12-19T09:06:48.408720 #1371524]  INFO -- guardrails: listening on 127.0.0.1:9000 with policy guardrails.yml
```

## Step 9: Try It Against a Dev Server

`server.hcl` declares the `ci` namespace, a fake provider, and the plugin:

```hcl
namespace "ci" {}

provider "homelab" {
  type = "fake-container"
}

job_plugin "guardrails" {
  address = "127.0.0.1:9000"
}
```

Start a dev server with it from the plugin's directory:

```shell
$ vagabond server -dev -config server.hcl
```

`lint.vagabond.hcl` runs golangci-lint from Docker Hub on this repository and
sets no timeout. The plugin changes both, and the CLI prints its warnings:

```shell
$ vagabond job register lint.vagabond.hcl
Warning: Job plugin "guardrails": task golangci pulls golangci/golangci-lint:v2.1 through registry.internal:5000
Warning: Job plugin "guardrails": task golangci sets no timeout, so it is given 30m
Job "lint" registered as version 1 in namespace "ci".
$ vagabond job register lint.vagabond.hcl
Warning: Job plugin "guardrails": task golangci pulls golangci/golangci-lint:v2.1 through registry.internal:5000
Warning: Job plugin "guardrails": task golangci sets no timeout, so it is given 30m
Job "lint" is unchanged at version 1 in namespace "ci".
```

The second register gets the same patch for the same file, so nothing new is
stored. The version keeps the file as sent and the patch beside it, so
`job inspect` prints the file without the changes, and every launch applies
them.

A dispatch fetches the registry secret before the task is handed to the
provider:

```shell
$ vagabond job dispatch -namespace ci lint
==> dispatch 01a2b6c8-6de9-75f2-96f2-76716a996c26 of "lint"
==> golangci pending on homelab (execution 01a2b6c8-6de9-7ad1-a8d2-f6875adda102)
==> golangci accepted on homelab
fake execution output
```

`unruly.vagabond.hcl` breaks every rule. All of its violations come back at
once, and nothing is registered:

```shell
$ vagabond job register unruly.vagabond.hcl
Error: Refused by job plugin "guardrails": Task build checks out https://github.com/someone/else.git, which is not under https://github.com/afreidah/.

The plugin's code for this refusal is source-repository.
Error: Refused by job plugin "guardrails": Task build's env.AWS_ACCESS_KEY_ID holds what looks like an AWS access key. Pass it as secret dispatch metadata or render it from Vault.

The plugin's code for this refusal is secret-in-job.
Error: Refused by job plugin "guardrails": Task build runs registry.internal:5000/library/golang:latest, which changes whenever it is pushed. Name a version tag or a digest.

The plugin's code for this refusal is image-unpinned.
Error: Refused by job plugin "guardrails": Task build asks for private networks, which jobs in ci may not reach.

The plugin's code for this refusal is private-network.
```

The image in the third refusal is the mirrored one: validate runs on the job
as mutate left it.

The plugin logs each decision:

```
I, [2026-12-19T08:58:41.060622 #1361630]  INFO -- guardrails: register ci/lint by anyone changed: task golangci pulls golangci/golangci-lint:v2.1 through registry.internal:5000; task golangci sets no timeout, so it is given 30m
I, [2026-12-19T08:58:41.076076 #1361630]  INFO -- guardrails: register ci/unruly by anyone changed: task build pulls golang:latest through registry.internal:5000
I, [2026-12-19T08:58:41.077122 #1361630]  INFO -- guardrails: register ci/unruly by anyone refused: source-repository, secret-in-job, image-unpinned, private-network
I, [2026-12-27T01:15:18.378074 #464035]  INFO -- guardrails: fetch ci/lint/golangci read ci/registry
```

`anyone` is an empty caller: a dev server declares no tokens. The server logs
what the plugin described, and each refusal:

```
time=2026-12-19T08:58:41.059-08:00 level=INFO msg="job plugin described" component=submission plugin=guardrails plugin_name=guardrails plugin_version=1.0.0 hooks="[HOOK_MUTATE HOOK_VALIDATE HOOK_FETCH]" operations=[]
time=2026-12-19T08:58:41.077-08:00 level=INFO msg="job plugin refused the job" component=submission plugin=guardrails operation=OPERATION_REGISTER namespace=ci job=unruly violations=4
```

With the plugin stopped, the default failure policy refuses every submission
it covers:

```shell
$ vagabond job register lint.vagabond.hcl
Error: job plugin "guardrails" got no usable answer to its describe call: rpc error: code = Unavailable desc = connection error: desc = "transport: Error while dialing: dial tcp 127.0.0.1:9000: connect: connection refused"
```

`failure_policy = "ignore"` lets submissions through without it instead
([Failures](../docs/job-plugins.md#failures)).

## Step 10: Test It

`test/policy_test.rb` tests the rules against the shipped `guardrails.yml`
with nothing but minitest. `test/guardrails_test.rb` serves the plugin on a
free loopback port and calls it through the generated stub, as the server
does:

```ruby
# --- the plugin on a free loopback port, and a stub calling it ---
def setup
  @log = StringIO.new
  policy = Guardrails::Policy.load(File.join(__dir__, '..', 'guardrails.yml'))

  @server = GRPC::RpcServer.new
  port = @server.add_http2_port('127.0.0.1:0', :this_port_is_insecure)
  @server.handle(Guardrails::Plugin.new(policy, Logger.new(@log)))
  @thread = Thread.new { @server.run }
  @server.wait_till_running

  @stub = V1::JobPlugin::Stub.new("127.0.0.1:#{port}", :this_channel_is_insecure)
end
```

`bundle exec rake` runs both, then rubocop:

```shell
$ bundle exec rake
...................

19 runs, 63 assertions, 0 failures, 0 errors, 0 skips
Running RuboCop...
Inspecting 6 files
......

6 files inspected, no offenses detected
```

## Step 11: Run It Beyond Loopback

A plugin on another machine is called over mutual TLS. Give the plugin its
certificate, and the CA the server's client certificate must chain to:

```shell
$ bundle exec ruby guardrails.rb --listen 0.0.0.0:9443 \
    --tls-cert /etc/guardrails/tls/plugin.pem \
    --tls-key /etc/guardrails/tls/plugin-key.pem \
    --tls-ca /etc/guardrails/tls/ca.pem
```

`credentials` builds the server credentials, the final `true` requiring a
client certificate, so a client the CA did not sign is turned away:

```ruby
cert, key, ca = files.map { |path| File.read(path) }
GRPC::Core::ServerCredentials.new(ca, [{ private_key: key, cert_chain: cert }], true)
```

The server's `job_plugin` block gets a `tls` block with its own certificate
and the CA the plugin's certificate chains to. The plugin's certificate must
name the host in `address`:

```hcl
job_plugin "guardrails" {
  address = "guardrails.internal:9443"

  tls {
    cert = "/etc/vagabond/tls/plugins.pem"
    key  = "/etc/vagabond/tls/plugins-key.pem"
    ca   = "/etc/vagabond/tls/plugins-ca.pem"
  }
}
```

The server refuses to start with a plugin beyond loopback and no `tls` block.
Its certificate is read again on `SIGHUP`; the other options are in the
[`job_plugin` block](../docs/configuration.md#job_plugin-block).
