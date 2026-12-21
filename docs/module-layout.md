# Module layout: the root and four published modules

Decided 2026-09-15 ("one module now, five at publication"), executed
2026-12-21, before the first tag, so no published version ever had the old
layout. The numbers below are measured.

**The question was** whether `codegen`, `ext/otel`, and the Echo and Fiber
transports should be Go modules of their own. Everything a module's `go.mod`
requires is resolved, downloaded and audited by every consumer, whether or not
they import the package that needed it. Nothing of it links into a binary that
does not import it: the cost was resolution and audit surface, not runtime.

## The layout

| Module | Directory | What it requires that the root does not |
|---|---|---|
| `github.com/syssam/graphql-go` | `.` | (gqlparser and `coder/websocket` only) |
| `.../codegen` | `codegen/`, with `codegen/cmd/gqlc` | `golang.org/x/tools`, `gopkg.in/yaml.v3` |
| `.../ext/otel` | `ext/otel/` | the OpenTelemetry API, and its SDK for tests |
| `.../transport/gqlecho` | `transport/gqlecho/` | Echo v5 |
| `.../transport/gqlfiber` | `transport/gqlfiber/` | Fiber v3, its websocket module, fasthttp |

Import paths did not change. A consumer of one of the four adds a second
`go get`; the README lists them. `gqlc` moved from `cmd/gqlc` to
`codegen/cmd/gqlc`, because a module is a directory tree and the root would
otherwise keep `x/tools` through it: install it with
`go get -tool github.com/syssam/graphql-go/codegen/cmd/gqlc`.

Six more modules are never published. Each exists to keep something out of a
published module's graph:

| Module | Why it is a module |
|---|---|
| `examples/` | the examples import all four and generate through `go tool gqlc`; it is what an application's `go.mod` looks like |
| `examples/backoffice/` | velox, SQLite and PostgreSQL drivers, uber/fx |
| `transport/equivalence/` | the tests that hold all six HTTP handlers to one behaviour import Echo and Fiber; it has no package to import |
| `benchmarks/`, `compare/` | gqlgen, for comparison |
| `lint/` | the `gqlvet` analyzer and its `x/tools` |

`module_layout_test.go` holds this list and the root's `go.mod`: a new
`go.mod`, or the root requiring `x/tools`, OpenTelemetry, Echo, Fiber, fasthttp
or yaml again, or a `tool` directive in the root, fails it.
`TestPublicAPISurface` pins the four published modules' API with the root's.

## What it measured

| | Before | After |
|---|---:|---:|
| Root `go list -m all` | 62 | **8** |
| Root `go mod graph` edges | 249 | **14** |
| Root `go.mod` require lines | 38 | **4** |
| A consumer importing only the root package, `go list -m all` | 44 | **9** |
| `codegen` / `ext/otel` / `gqlecho` / `gqlfiber`, `go list -m all` | — | 25 / 30 / 19 / 39 |
| `gqlc` binary (darwin/arm64, go1.27.5) | 10.1 MB | 10.1 MB |

`gqlc` is the same size because it links the same packages: `codegen` imports
`x/tools/go/packages` for `AutoBind`, and `gqlc` offers `AutoBind`. Its peak
memory on a 200-entity schema, measured at 82 MB after auto-bind landed against
44 MB before, was not re-measured; nothing it runs changed.

## What the split costs

- **The gate reaches more modules.** `go test ./...` from the root tests one
  module of eleven. `scripts/gate.sh`, and CI's lint, tidy, gqlvet, govulncheck
  and fuzz steps, find every `go.mod` rather than listing them, so the new
  modules needed no edit to be covered. The fuzz step did need one: it listed
  packages from the root only, and would have dropped `codegen`'s `FuzzRender`.
- **Coverage of an `internal/` package needs merging.** `internal/httpreq` is
  driven from four modules (the root's transports, `gqlecho`, `gqlfiber` and
  `transport/equivalence`); `go test -coverpkg` from the root reaches one. `.claude/rules/verification.md` has the `go tool covdata` recipe.
- **The published modules import the root's `internal/` packages.**
  `gqlecho` and `gqlfiber` use `internal/httpreq` and `internal/gqlwsproto`,
  and `codegen` uses `internal/fedlink` and others. Go's internal rule is by
  import path, so this builds, but it makes those packages an API between
  modules: a published module works with the root version it was tested
  against, and the five are released together, at one version.
- **During development each module resolves the others through `replace`
  directives to relative paths**, as `benchmarks/` and `compare/` already did,
  and requires them at `v0.0.0-00010101000000-000000000000`. A consumer ignores
  a dependency's `replace`, but not its `require`: **at each tag, each
  published module's requirement of the root must become the tagged version**
  (tags `vX.Y.Z`, `codegen/vX.Y.Z`, `ext/otel/vX.Y.Z`,
  `transport/gqlecho/vX.Y.Z`, `transport/gqlfiber/vX.Y.Z`). The tagged go.mod
  also has no `replace`: `go install` refuses a module that has one, so
  `go install .../codegen/cmd/gqlc@vX.Y.Z` would fail. `scripts/release.sh`
  does this in three steps (tag the root; push; commit the four's requires
  and tag them; put the replaces back), and `TestReleaseScriptTagsEveryPublishedModule`
  keeps its list of modules in step with `publishedModules`.

## What was not split

**A separate auto-bind module**, which an earlier revision of this file
proposed so that `codegen` itself would not require `x/tools`. It would not
achieve that: `x/tools/go/ast/astutil` is also imported by
`codegen/scaffold_imports.go` and `codegen/wire_deps.go`. And `autoBind` is not
a thin seam: it takes the generator's internal `*builder` and reads or writes
thirteen of its fields and methods (`goType`, `marshalers`, `modelQualifier`,
`setModels`, ...), all of which would become public API of `codegen`. `gqlc`
offers `AutoBind`, so it would link `x/tools` either way; the only gain would
be for a program that imports `codegen` as a library and never auto-binds.

**The OpenTelemetry API** stays a requirement of `ext/otel` and nothing else; it
is small and it is what instrumentation needs.
