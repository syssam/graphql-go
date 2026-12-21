---
paths:
  - "ext/**"
  - "fed/**"
  - "relay/**"
  - "stats.go"
---

# Extensions: otel, apq, trusted, throttle, fed, relay

`ext/otel` instruments an executor with OpenTelemetry: `graphql.NewExecutor(s, otel.New()...)`.
It is a module of its own, so the OpenTelemetry API and SDK are not in the root's graph
(`docs/module-layout.md`); run its tests with `go -C ext/otel test -race ./...`.
One span per request, started before parsing so a parse failure still produces one and
renamed once the operation is known. **Metrics are recorded at the operation layer and at
the request layer only when the operation chain never ran** — recording at both double-counts
every request, which the metric test caught. Field spans (`WithFieldSpans`) are opt-in and
are wired through a `FieldObserver`, not a `FieldInterceptor`. `BenchmarkFieldPathBare`,
`BenchmarkFieldPathInterceptor` and `BenchmarkFieldPathObserver` (root package) measure 18,
74 and 18 allocs/op (993, 3900 and 993 B/op) over the same query — but the observer benchmark
registers a no-op observer, so what it measures is the engine's observer call sites costing
no allocations when the observer itself does nothing. They are not free in time: two
interface calls and a defer per field, which a reviewer's alternated runs on a loaded machine
put at roughly +16% over bare — small, not zero, and not a settled figure. The interceptor's
74 allocs/op is the cost of the type-erased write path forced on every field so the
interceptor is able to replace a result, whether or not it uses that ability; an observer
cannot change a result, so the engine never routes a field through that path for one, and a
pure field keeps its typed writer regardless of what the observer does. What `ext/otel`'s own
`fieldObserver` then spends per field it actually spans — a `tracer.Start`, one
`SetAttributes` call carrying two attributes and a `span.End()`, plus `RecordError` and
`SetStatus` when the field errors, on every field including pure ones once `WithFieldSpans`
is on — is real cost that these benchmarks do not measure and this file does not have a
number for. One behaviour changed with the switch: the observer's `EndField` runs
after panic recovery sets the field error, so with recovery on (`WithRecover`, the default) a
panicking field's span now gets error status
— the interceptor's plain `defer span.End()` ran during the panic's unwind, before recovery
converted it, so a crashed field used to produce a span that looked clean.

**`WithDeprecatedFieldMetrics` is opt-in for the same reason**: it rides the one `fieldObserver`,
so turning it on alone installs an observer every field pays for in time. It counts on
`FieldInfo.Deprecated`, read once at `NewSchema`, and caches one attribute set per deprecated
coordinate, so a resolution allocates nothing (`TestDeprecatedFieldMetricsAllocateNothingPerField`).
Its only dimensions are parent type and field name: an alias or argument value is client text.

**Runtime metrics follow the OpenTelemetry runtime instrumentation, not grpc's channelz**: no
introspection endpoint, just asynchronous instruments read on collection. `Executor.Stats()` is the
engine's snapshot (plan cache entries, bytes, hits, misses; concurrency slots in use and limit) and
`drain.Drain.Active()` the transport's (long-lived connections on handlers with `WithDrain`);
`otel.ObserveExecutor` and `otel.ObserveDrain` register them after the executor or drain exists,
returning a `metric.Registration` to unregister, and `otel.New`'s request interceptor adds
`graphql.server.active_requests`. **Hits and misses are counted after `planFor`, not in
`document`**: every streaming transport calls `OperationKind` before `Execute`, and counting in
`document` would count each such request twice (`TestStatsIgnoresRejectedAndKindLookups`); a
request rejected by parsing, validation or a depth or complexity limit is neither, one refused by
the cost limit has been planned and counts, and a subscription is one lookup at `Subscribe` though
its per-event spans repeat `cache_hit`. The counters
are two `atomic.Int64`s on `Executor`, not per-request state: interleaved n=12 on
`BenchmarkFieldPathBare` against `main`, 1.698us vs 1.652us (p=0.311) at 18 allocs/op both —
and a reviewer's `RunParallel` at `-cpu 20` put the shared counters at 671.2ns vs 688.2ns
(p=0.102, not significant), allocations equal. Names follow the repository's split:
`graphql.server.*` where the concept is generic, `graphqlgo.*` where it is this engine's. Usage and
limits are observable UpDownCounters, not gauges, as the OpenTelemetry runtime and connection-pool
conventions have them, so backends can add them across instances; hits and misses are one
`graphqlgo.plan_cache.lookups` counter split by `graphqlgo.plan_cache.result`. **The instruments
carry no identity of their own**: two executors on one meter add every value into one series,
and one executor observed twice doubles every value, silently — review measured the first
version's gauges overwriting each other instead — hence `otel.WithAttributes` and "observe each once per meter" in the godoc. No per-operation
dimension, to keep cardinality bounded. `graphql.server.active_requests` wraps `reqChain`, which
only `Execute` runs, so subscriptions never show there; `graphqlgo.transport.active_connections` is
where they do.

**What `otel.New` records beyond a request that returned.** A subscription that fails to open
gets a span with error status and a record on both metrics, through a `SubscriptionInterceptor`;
a successful open adds nothing, because a span for it would have to sit in the context its events
inherit and would parent each to a span already ended. **Only failures inside the subscription
chain are seen** (source, Authorizer, a later interceptor): parse, validation, variable and limit
refusals return from `Executor.Subscribe` before any interceptor, and observing them needs a root
hook on the raw request. A panic outside a resolver is recorded in a deferred function at both
layers and re-panicked, since the executor recovers above every interceptor and `next` never
returns. **Client text on a span is bounded and opt-in**: an operation name is cut to 256 bytes of
valid UTF-8 (over GET an unparsed `operationName` is raw bytes, and protobuf refuses non-UTF-8),
and an error coded parse, validation, bad-input or operation-resolution reaches the span as its
code only unless `WithDocument` — "got invalid value" quotes the variable.

`otel.Batch` / `otel.MappedBatch` wrap a `loader.BatchFunc` so every flush gets a span under
the request that caused it. They live in `ext/otel` rather than as a loader option so
`loader/` keeps depending on nothing but the engine and the standard library.
`graphqlgo.loader.keys` is the attribute to alert on: one key per span means batching has
degraded to N+1. A panicking batch function marks its span failed and re-panics to the loader's
recovery (`endBatch`); the span used to end clean under a failed request.

`ext/apq` is automatic persisted queries, opt-in through `WithPersistedQueries` on the HTTP
transports and, on a subscribe message, on `gqlws` and `gqlfiber`. **A WebSocket miss goes out
as `next` then `complete`, never as `error`**: the whole handshake depends on the client
reading `PersistedQueryNotFound` and retrying with the full text, and graphql-ws treats
`error` as terminal, so sending one silently breaks the protocol this implements. That is why
it does not go through `runOnce`, which routes a response carrying request errors to
`finishWithErrors`. `internal/gqlwsproto` takes it as `Config.ResolvePersisted`, a func rather
than an `apq.Cache`, so the protocol core keeps depending on nothing but the root package
while the transports — which already import `ext/apq` for their HTTP handlers — supply it.
**`apq.IsRetryHandshake` is the HTTP side of the same rule**, and the HTTP side had it wrong
until a differential against Apollo Server 5.5.1: the miss followed the negotiated media type
like any other request error, so a client accepting `application/graphql-response+json` — which
is every Apollo Client — got a 400 it reports as a failed request rather than retrying. The
WebSocket carrier never made that mistake. See `transports.md`.
On both carriers **resolution happens while the request is still being read, not at
execution** — on a WebSocket before the id is registered or a subscription slot is taken, and
over HTTP during parsing. The HTTP ordering is load-bearing: a request carrying
only a hash has no query text, so the "mutations are not allowed over GET" guard would have
nothing to inspect and would wave a persisted mutation through. Registration verifies
`sha256(query) == hash` — storing whatever text arrived would let one client choose what
every later client's hash executes. `httpreq` takes a `queryOptional` flag so that with APQ
off the missing-query errors are byte-identical to before. **`apq.NewCache` is bounded by
query text as well as entry count** (`WithMaxBytes`, 16 MiB by default): registration is open
to any client that can hash, so an entry count alone let 1000 entries of 1 MiB hold a gigabyte.
**Registration checks the hash and nothing else**: `Resolve` has a cache and a request, not an
executor, so unparsed text is stored. Gating on a parse was measured and declined -- 100 valid
documents differing by an alias evict a warm entry exactly as 100 lines of garbage do, and a parse
here would run outside `WithMaxTokens`. The bound is the defence; the cost of churn is one retry
per evicted query.
**A hash is lower-cased before lookup and verification** (hex is case-insensitive and `Hash`
writes lower case), but **not against a `TrustedStore`**, whose ids are opaque build ids as
often as digests (`TestHashCaseIsIgnored`, `TestIDsAreMatchedExactly`).

`ext/trusted` is the same wiring as a safelist: a `Store` is an `apq.Cache`, and `apq.Resolve`
tells the two apart by the `apq.TrustedStore` marker. A safelist must refuse query text
however it hashes — verifying the hash only proves the client can hash — and must refuse a
freeform request carrying no hash at all, which is otherwise the way straight round it.
**That wiring is per transport**: a `gqlws` or `gqlsse` mounted without `WithPersistedQueries`
runs anything. `Store.Enforce()` is the executor-level boundary every transport shares -- a
request interceptor (refuses before parsing) plus a subscription interceptor, because
`Subscribe` runs no request interceptor -- matching on document *text*, so a hash a transport
resolved from the store passes. Its limits, from what an interceptor can reach: a subscription
is refused only after parse/validate/plan, so it can still learn a validation error, and
`OperationKind` parses every document a streaming transport sees into the document cache.
Closing both needs a root hook that runs on the raw request for `Subscribe` and
`OperationKind` as well as `Execute`.

`ext/throttle` spends what `QueryCost` computes: a bucket of points per caller, refilled on
read rather than on a timer, quoted before the query runs and refunded down to the actual
cost after. **It must be the first operation interceptor, and nothing checks that**: an
`ExecutorOption` is an opaque `func(*Executor)` and the chain is unexported, so enforcing it
needs a root API (an ordering hook, or a read-only view of the registered interceptors). **It charges per subscription event**, because each event runs the whole
operation chain; a stream billed once at open is unmetered. A quote is clamped at zero before
it is charged: a negative `FieldWeight` makes a negative quote, and charging one added points.
**A request refused below the limiter is refunded in full** (`resp.HasRequestErrors()`: a cost,
depth or complexity limit, an Authorizer error): it resolved nothing, and keeping the quote
throttled a client's small queries for one oversized one. A request that ran keeps the quote
unless `QueryCost.Actual` measured less. **A panic below it is refunded too** (a deferred refund
that does not recover, so the panic reaches the executor unchanged). Reporting an oversized
refusal does not create a bucket for its key, or a flood of them from made-up keys evicts real
callers; a clock stepping backwards does not move a bucket's last refill back; a negative
`RestoreRate` is zero. `MaxBuckets`, the LRU order and the refund cap each have
a test that fails without them (`bucket_test.go`).

`fed/` makes a schema an Apollo Federation subgraph with one small engine hook (below): `_entities`
is an ordinary root field returning a union, and a union resolves its concrete type from the
dynamic Go type, the same path `Query.node` takes. The prelude adds only protocol
scaffolding no author writes in any implementation, and `_service` returns the author's text
verbatim because that text is what the router composes from. **Only object types with `@key`
are `_Entity` members** — a union's members must be objects, and an interface carrying `@key`
is reached through its implementing types, so a resolver for one is rejected at build time.
**An entity's error is that entity's alone** (`TestAnEntityResolverErrorIsThatEntitysAlone`):
null at its index, the error at `["_entities", i]`, the other entities kept, which is what
Apollo's `@apollo/subgraph` answers; it used to fail the whole non-null field. That is the one
engine hook `fed` has: `resolveEntities` puts an `internal/bindhook.ElementError` at the failed
index, and `objectForGoType` returns its error, checked only in the branch where a value matched
no possible type, so a value that resolves pays nothing. A failing batch fails each of its own
representations and no others.
`fed.BatchResolver` exists because `_entities` is the canonical N+1: the router sends every
representation in one call, `fed.Resolver` resolves them in turn, and a DataLoader inside it
cannot coalesce sequential `Load`s.
**A federation directive has three spellings and `internal/fedlink` reads all of them** from the
schema's `@link` to `https://specs.apollo.dev/federation/`: bare when imported, `@federation__key`
(or `@<as>__key`) when not, and whatever an import object renames it to. The renamed ones are
declared by copying the line `Directives` gives the canonical name, appended to the prelude.
`fed.Subgraph` and `gqlc` both read through that one package, entity test included
(`HasResolvableKey`): `gqlc` used to load with the bare declarations and look for a bare `@key`,
so a schema the runtime served did not generate
(`TestFederationReadsEverySpellingTheRuntimeDoes`). **A `@key` field set is refused at build for what composition
refuses**: an alias, an argument, a directive, or a composite field with no sub-selection, and
a field that is a list, an interface or a union, or that declares arguments
(`KEY_FIELDS_SELECT_INVALID_TYPE`, `KEY_FIELDS_HAS_ARGS`). A
block-string `fields` is accepted. **`@requires` and `@provides` go through the same walker**
(`fieldSetUse` in `fed/fieldset.go`), against the field's own type and its return type, without the
key-only rules: they may select lists, interfaces and unions, use inline fragments and
`__typename`, and `@requires` may pass arguments. `@provides` on a leaf field is refused. Whether
their fields are `@external` is left to composition, whose rule differs between versions
(`TestSubgraphChecksRequiresAndProvidesFieldSets`). **The protocol fields extend the query root the schema
declaration names** (`schema { query: RootQuery }`, or `extend schema`), and are exempted from
coverage under that name; the prelude used to hard-code `extend type Query`.

`relay/` binds the Relay contract: global ids (`base64("Type:id")`, byte for byte what
graphql-relay-js and graphql-java produce, and **`FromGlobalID` accepts only that**: standard
decoding skips line breaks and ignores a final character's unused bits, so it re-encodes and
compares), `Node`, and cursor connections. `relay.Args` names all four pagination arguments and
a binding naming one the schema lacks is a build error, so a forward-only connection takes
`relay.ForwardArgs`. It emits no
types — the SDL still declares `Node`, the connection and the edge, as in every reference
implementation. `Query.node` needed no engine change: it binds through the existing
`any`-returning resolver on an unbound interface.

**`WithResolverSpans` spans the fields that can do I/O, and it is what tracing an API should
use.** `WithFieldSpans` spans every field, pure ones included -- a page of fifty rows is a span
per column per row -- so the useful setting was "no field spans", under which every SQL span
hangs off the operation and nothing says which field ran it. `FieldInfo.Resolver` (set from the
binding: `Resolve`/`ResolveArgs`, not `Field`) lets the observer span only resolvers; a
database or RPC client instrumented at its own layer then lands under the resolver that asked,
because the observer's context is the one the resolver runs under. **The skip has to happen in
`EndField` too**: `BeginField` returns its context unchanged for a pure field, so the span in
that context is the parent's, and ending it closed the operation span before its resolvers
(`TestResolverSpansSkipPureFields`, which fails with either half broken).
`examples/backoffice` wires it with velox's `contrib/veloxotel` and `TestScenarioTracesReachFromFieldToSQL` checks
every statement of a page lands under a resolver span, on SQLite and PostgreSQL.

**Review fixes, 2026-10-02.** `ext/otel`: an operation's name is client text, so it is a metric
attribute only with `WithOperationNameMetrics(true)` and the `operationName` of a request that
never parsed is never one -- 3 000 distinct names filled the SDK's 2 000-series limit and pushed
real operations into the overflow series. A subscription event is recognised by its operation type, or by the absence of
the request layer's flag (a subscription opened from a resolver inherits the request's flag, and
its events renamed the request's span), not by `!span.IsRecording()`, which is false under any instrumented
caller: events then got no span and renamed the caller's
(`TestSubscriptionEventsGetTheirOwnSpansUnderACallersSpan`). `ext/throttle`: the refund clamps
a negative actual cost as the charge already clamped a negative quote. `ext/apq`: an entry is
charged its text plus 256 bytes, since an unbounded-count cache admitted millions of five-byte
queries under 16 MiB of "text". `relay.FromSlice` holds cursor offsets inside the list before
adding to them. `fed`: a type whose every `@key` is `resolvable: false` is not an entity here.

**`fed.Resolver[E]` is checked against the entity's bound Go type at `NewSchema`**, through
`internal/bindhook`: the builder is the only thing that knows what an object is bound to, a
schema option is a closed type only the root package can make, and the root package leaves the
constructor in the internal package at init for `fed` to call. `_Entity` resolves by Go type, so
a `User` resolver returning `*product` was not an error anywhere -- a `User` representation was
answered as a `Product`. A resolver over `struct{}` is exempt, because that is the stand-in
gqlc's generated `ValidateSchema` passes for every `@key` type.

