# Contributing to Vagabond

## Prerequisites

- **Go 1.27+** (version pinned in `go.mod`, resolved automatically through
  `GOTOOLCHAIN=auto`, so no manual install is required)
- **Rust** through rustup (`rust/vagabond-firecracker/rust-toolchain.toml` pins
  the compiler, rustfmt, clippy and the musl target, installed on first use)
- **Make** (all common tasks have Makefile targets)
- **Docker** (integration tests only; not needed for unit tests)
- **jj** (optional; the repository is colocated, so plain git works too)

## Getting Started

```bash
# Clone the repository
git clone https://github.com/afreidah/vagabond.git
cd vagabond

# Install lint and codegen dependencies
make tools

# See every available target
make help

# Run the gate CI runs
make check
```

`make check` is formatting, vet, lint, tests, and a vulnerability scan, for the
Go code and for the Rust crate. CI runs the same targets with the same pinned
tool versions.

## Testing

### Unit tests

```bash
make test                  # with the race detector
make test-fast             # without, for quick iteration
make coverage              # race detector plus coverage.out, as CI runs it
make integration-coverage  # the integration suite into integration-coverage.out
make executor-coverage     # both executors' tests, with sudo, into executor-coverage.out, then the agent in a container
```

The contract packages perform no I/O, so their tests need no fixtures beyond
literals and no containers.

### Integration tests

```bash
make integration-test
```

Integration tests are gated behind the `integration` build tag and use
`testcontainers-go`, so the test process manages container lifecycle itself.
Docker must be running, but nothing needs starting by hand.

- `internal/state/postgres`: every store query against Postgres and CockroachDB.
- `internal/integration`: a real server on Postgres with fake providers, driven
  through the API client and the CLI.
- `pgtest` starts each database once per test binary and empties every table
  before each test, so these tests must not call `t.Parallel`.
- Use `-v` to watch progress; without it a package prints nothing until it
  finishes.

### Rust

```bash
make rust-test              # vagabond-firecracker's unit tests
make rust-coverage          # the same, into rust-coverage.lcov, as CI runs it
make firecracker-test       # real microVMs: root, /dev/kvm and the internet, through sudo
make firecracker-coverage   # the same, into firecracker-coverage.lcov, as CI runs it
```

The microVM tests fetch Firecracker, a kernel and a root filesystem on first
run and need `cpio` and `mkfs.ext4`. What they do to the host, and undo, is in
[`docs/firecracker.md`](docs/firecracker.md#testing).

### Vulnerability scanning

```bash
make govulncheck
make rust-audit
```

`govulncheck` is declared as a tool directive in `go.mod`, so the module graph
pins its version. The analysis is call-graph based: a vulnerable dependency is
reported only when a path to the affected symbol exists. `rust-audit` checks
the crate's `Cargo.lock` against the RustSec advisory database with the
`cargo-audit` that `make tools` installs.

## Code Style

Follow the conventions in [`docs/style-guide.md`](docs/style-guide.md). Key
points:

- All source files start with a 79-character box comment header
- Section dividers use 73-character dashes
- ASCII-only characters, no Unicode dashes or box drawing
- Every package carries a `doc.go` explaining *why the package exists*, not
  what its name already says
- Context propagation through all function chains

## Architectural Boundaries

`depguard` enforces three import rules; breaking one fails lint:

- **The scheduler does not import provider code.** `internal/scheduler`,
  `internal/job`, and `internal/quota` cannot import `internal/providers/`.
- **Cloud SDKs live only in `internal/providers/`.** An SDK import elsewhere
  means a provider-specific type escaped the plugin boundary.
- **Database access lives only in `internal/state/`.** Everything else takes a
  narrow interface.

A fourth rule is not enforced by a linter: **admission performs no I/O.**
Shared admission rules are a pure function over a capability snapshot and a
quota snapshot, so `vagabond job plan` calls no provider and reserves nothing.

## Version Control

The repository is a colocated jj/git repository. Both tools work against the
same underlying git repository, so use whichever you prefer.

Using jj:

```bash
jj new main -m "feat: add the thing"   # start a change on top of main
jj bookmark create GH_ISSUE_12-the-thing
jj describe                            # edit the message
jj split                               # split unrelated work apart
jj git push --bookmark GH_ISSUE_12-the-thing
```

Note that `jj describe --reset-author` does not exist; the current spelling for
correcting authorship on an existing change is `jj metaedit --update-author`.

## Commit Messages

Use [Conventional Commits](https://www.conventionalcommits.org/) format:

```
feat: add new feature description
fix: correct bug in component
docs: update the provider landscape section
chore: bump golangci-lint
refactor: extract the rejection vocabulary
test: cover illegal execution transitions
```

## Branch Naming

When a branch corresponds to a GitHub issue:

```
GH_ISSUE_<issue number>-<description of topic>
```

Examples:

- `GH_ISSUE_1-repository-conventions`
- `GH_ISSUE_5-provider-interface`

For branches without a linked issue, use a short kebab-case description of the
topic.

## Pull Requests

The PR template includes a boundaries checklist. It repeats the `depguard` rules
and asks the reviewer whether the change needs a new boundary, which `depguard`
cannot check.
