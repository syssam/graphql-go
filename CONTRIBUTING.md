# Contributing

## The gate

```sh
sh scripts/gate.sh          # vet and test every module
sh scripts/gate.sh -short   # skip the slow subprocess and load tests
```

Run it before opening a pull request, and before pushing run what CI runs:

```sh
scripts/ci-local.sh                 # every CI job: Linux in Docker, and this machine's leg
scripts/ci-local.sh test postgres   # only those
scripts/ci-local.sh host            # the test job natively, on a copy of the tree; no Docker
scripts/ci-local.sh flake           # not in CI: every module's race suite ten times, shuffled
FUZZTIME=10m scripts/ci-local.sh fuzz   # the weekly campaign instead of the push's 30 s
```

The Docker jobs are CI's Linux jobs, which is where the tests that need a
case-sensitive filesystem run, and the PostgreSQL job, which otherwise runs
nowhere but CI. The host job is the test job's steps on your own machine, on
a fresh copy of the tree: the macOS leg on a Mac, the Windows leg under Git
Bash on Windows. On one machine that is two of the workflow's three operating
systems; the third, and the CodeQL workflow, run only in CI. It reads its versions from `go.mod` and the workflow, so the
two cannot disagree; a step added to `.github/workflows/ci.yml` belongs in the
script as well.

`go test ./...` reaches one module and this repository has eleven. `codegen/`,
`ext/otel/`, `transport/gqlecho/` and `transport/gqlfiber/` are published beside
the root, so that `x/tools`, OpenTelemetry, Echo and Fiber stay out of the graph
of a project that does not use them; `examples/`, `examples/backoffice/`,
`transport/equivalence/`, `benchmarks/`, `compare/` and `lint/` are not
published. A root-only run reports success while testing none of them. Each
resolves the others through a relative `replace`, so a change to a root package,
`internal/` ones included, is checked against every module that imports it.

`-race` is not optional. The DataLoader N+1 race was caught 4 times in 40 runs
with it and 0 times in 40 without: the detector perturbs scheduling enough to
hit the interleaving. `testing/synctest` makes it worse, not better — its
deterministic scheduling hid the same bug in 20 of 20 runs.

## Tests that can fail

A test that passes against deliberately broken code is agreeing with it rather
than checking it. Break the thing your test is about, confirm the test fails,
then fix it. This has caught, among others, a subscription leak test that
passed against a broken release path because a second redundant path still
freed everything, and a benchmark reporting 45ns per subscriber while timing a
publish that dropped the events it claimed to measure.

For generated code, compile it. Two separate defects shipped through review as
text that read correctly and did not build.

## Performance claims

Compare with `benchstat`, at `-count=10`, with both sides measured in the same
sitting:

```sh
go test -count=10 -run '^$' -bench . -benchmem > old.txt
go test -count=10 -run '^$' -bench . -benchmem > new.txt
benchstat old.txt new.txt
```

Single samples here have been wrong by 20-77% on a warm machine, and a
non-interleaved comparison once reported a 13.8% regression that vanished at
n=18. Allocation counts are deterministic and are the figures to trust when
timings are noisy.

Adding a field to `execState` or `OperationContext` is a performance change:
both are allocated per request and both sit on a size-class boundary. Check
with `unsafe.Sizeof` before growing either.

## Conventions

The full architecture and rules are in [CLAUDE.md](CLAUDE.md), which is written
for both people and coding agents. The short version:

- The root package depends only on `gqlparser/v2` and the standard library.
- No reflection on the request path.
- Request-scoped extension state goes in through `OperationContext.GetOrSet`,
  never `Get` then `Set`. `lint/` ships an analyzer that catches the pair
  when both halves are in one function, closures included; `-race` does not.
  A `Get` in one helper and the `Set` in another is the same race and
  neither tool sees it.
- Comments explain why, not what. English only.
- Commit messages: imperative, lower-case type prefix (`feat:`, `fix:`,
  `test:`, `refactor:`, `docs:`).

## Generated code

`examples/blog` is generated. If you change its SDL, regenerate and commit the
result:

```sh
cd examples/blog && go generate
```

CI fails if the checked-in output differs from what the generator produces,
or if a file the generator writes was never committed.

## Releases

The five published modules are released together, at one version, with
`scripts/release.sh`. It never pushes; each step prints what to push next.

```sh
scripts/release.sh root v1.2.3      # tag the root; push it
scripts/release.sh modules v1.2.3   # the four require the root's tag, with no replace; commit, tag; push
scripts/release.sh dev v1.2.3       # put the replaces back; push
```

A tagged go.mod has no `replace`, as `go install` refuses one that has, so
the `modules` step needs the root's tag pushed first. Run `scripts/ci-local.sh`
before the first step.
