# Pre-v1 breaking batch

**Status:** approved and built 2026-12-10 on branch `review-2026-12`. Two deviations: `WithDrain` applies to SSE and WS only (the plain handler never read it), and generated names also turn an initialism plural into `IDs`/`URLs`, which plain ST1003 does not. The `WithMaxConcurrency` alias in item 3 was then removed the same day, since nothing is released.

**Why one batch.** Each item changes what callers compile against. There is no tag, and
consumers pin commits (the nextapp consumer among them), so each break costs every consumer
one migration. Four separate breaks cost four; one batch costs one, with one migration note.

**Out of scope, decided:** the Go floor stays 1.27 (owner, 2026-12-10), so `Selection.Collect[T]`
stays. The module split (R1) happens at publication, per `docs/module-layout.md`.

Source: `docs/review-checklist.md` items R6, G2, M16.5, G5.

---

## 1. `gqlfiber.Option` per transport (R6, M16.4)

**Today.** `New`, `SSE` and `WS` all take `...gqlfiber.Option`, and the package has 18 options.
A WebSocket-only option such as `WithPingInterval`, passed to `New`, is accepted and ignored.
`gqlhttp`, `gqlsse` and `gqlws` each have their own `Option` type, so the compiler refuses that
mistake for them. gqlfiber has no such check, so it is the one transport where it compiles.

**Proposal.** Three option types, `HTTPOption`, `SSEOption` and `WSOption`. Options that apply to
several transports (`WithLogger`, `WithDrain`, `WithCSRFPrevention`, `WithPersistedQueries`,
`WithMaxBodyBytes`) return a type that satisfies each interface it applies to. Each interface
has one unexported method, the way `grpc.ServerOption` is closed:
`type HTTPOption interface{ applyHTTP(*config) }`, and a shared option implements `applyHTTP`,
`applySSE` and so on.

**Migration.** Call sites with a single option list keep compiling only if every option fits
that transport. A shared `[]gqlfiber.Option` slice passed to all three stops compiling; that
refusal is the purpose of the change.

**Verify.** One compile-fail test per transport, via `go vet` on a generated snippet, the same
way codegen tests compile output. `TestEquivalence` passes unchanged.

## 2. Go-style generated identifiers (G2)

**Today.** `goIdent` (`codegen/ident.go`) does not split on `_`, so enum value `CREATED_AT`
becomes `...Created_at`. It only normalizes an exact `id` or a trailing `Id`, so `idIn`
becomes `IdIn` and `userUrl` becomes `UserUrl`.

**Proposal.** Split on `_` and on camel-case boundaries, then apply Go's initialisms per token
(`ID`, `URL`, `HTTP`, `UUID`, `JSON`, `API`, ...), using the same list golint/staticcheck use.
Keep every existing collision check: two SDL names that now map to one Go name must remain a
generation error, not a silent overwrite.

**Migration.** Every user reference to a renamed generated identifier breaks, at compile time,
never at runtime: the GraphQL names on the wire are unchanged. `gqlc -check` reports the stale
output. Optional: a one-release `Config.LegacyIdents` flag. I'd recommend against it, since a
pre-v1 flag tends to become permanent.

**Verify.** A table test over the names the review cited, the backoffice and blog examples
regenerated and building, and `compare/` regenerated (`go run gen.go -n 25`) and building.

## 3. `WithMaxConcurrency` (M16.5)

**Today, and the trap.** It is named as a bound but never blocks. A task waiting for a slot
would stall its DataLoader wave (`executor.md`). **It is also the switch for concurrent
lists**: with no budget, `st.e.sem` is nil, and `writeList`/`writeListGuarded` never take the
concurrent path (`authz.md`). So it is not purely telemetry, and a rename has to keep that.

**Proposal.** Rename it to `WithConcurrentResolvers(n int)`. `n > 0` turns on concurrent list
writing and sets the slot budget `Stats` reports, and the doc says plainly that no field ever
waits. Keep `WithMaxConcurrency` for one release as a deprecated alias with a `// Deprecated:`
line, then remove it before v1.0. That is the only item here with a cheap alias, so take it.

**Verify.** The existing concurrency tests switch to the new name. A test proves the alias
behaves identically (same `Stats().ConcurrencyLimit`, same concurrent path). Update
`ext/otel/runtime.go`, `stats.go`, `doc.go`, `docs/operations.md` and `README.md`.

## 4. Generated `Wire()` returns one option (G5)

**Today.** `func Wire(d service.Services) []graphql.SchemaOption`, so callers write
`graph.NewSchema(append(graph.Wire(svcs), extra...)...)`.

**Proposal.** Emit `func Wire(d ...) graphql.SchemaOption { return graphql.Options(...) }`.
`graphql.Options` already exists (`schema.go:27`). Callers then write
`graph.NewSchema(entities, graph.Wire(svcs), extra...)`.

**Migration.** Any caller that appends to or indexes the slice breaks at compile time.
`examples/backoffice/graph/wire.go` and its callers are regenerated and updated in the same
commit.

**Verify.** Codegen compile tests, and backoffice `go test -short ./...`.

---

## Order and cost

1. Item 3 first: it is root-only, it has an alias, and it breaks no one yet.
2. Items 2 and 4 together: both regenerate every example, so one regeneration covers both.
3. Item 1 last: transport-only, independent of the rest.

One migration note goes in `docs/api-stability.md`, listing every rename. `TestPublicAPISurface`
is updated once per item, each with `-update-api` stated in its commit message.
