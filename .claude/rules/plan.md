---
paths:
  - "plan.go"
  - "plan_*.go"
  - "limits.go"
  - "interceptor.go"
  - "validate.go"
  - "request.go"
---

# Plan compile, limits and cost

**Parsing and validation are bounded before they run** (`parseDocument`, `document_limits.go`,
`overlap.go`): a token limit, a nesting limit, a fragment-lookup budget, and gqlparser's
OverlappingFieldsCanBeMerged swapped for a linear FieldsInSetCanMerge above 256 selections.
They exist because validation runs before every depth, complexity and cost limit, and
gqlparser's default rules made a 10-60 KB request cost seconds and gigabytes (numbers in
`docs/operations.md`, "Document limits"). **The replacement rule must agree with gqlparser's on
validity**, not wording: `TestFieldsCanMergeAgreesWithGqlparserSpec` runs graphql-js's cases from
gqlparser's module, `TestFieldsCanMergeAgreesWithGqlparserRandom` 20 000 generated documents, and
`FuzzFieldsCanMerge` the same differential. gqlparser compares untyped fields by name and
treats a composite type as conflicting with nothing, so its relation is not transitive --
`shapeConflict` compares leaf types with the first leaf, not the first field, for that reason.
**The replacement never writes a union out.** Its first version flattened every selection set
into one list, fragments included, so one fragment of 7 500 fields under 1 070 fields was 8
million visits and 2.2 s for 37 KB -- quadratic in exactly the shape a client that shares a
fragment writes. A selection set is now its own fields plus one shared set per fragment
(`fieldSet`, one per strongly connected group of fragments), a union is checked part by part
and pair by pair by looking the smaller's response names up in the larger, and a union of more
than `maxSetProbes` indexed sets has part of it indexed as one (`settle`: the part is whatever
is shared, so the index is paid once). The same document is 6 ms. `overlap_oracle_test.go`
keeps the flat rule as the readable one; `TestFieldsCanMergeAgreesWithTheFlatRule` runs 12 000
documents that reuse fragments through gqlparser's rule, the flat one, and this one at probe
limits 64, 3 and 1 (788 000 were run once), and `TestMergeRuleWorkGrowsWithTheDocument` counts
steps rather than time. Between two sets nothing may be assumed about either being consistent
within itself -- a union of subselections of fields on different object types need not be --
so each side is reduced to one field and the first that differs from it (`alike`).
The fragment budget was written as a stopgap for the walker's linear `Fragments.ForName`, to be
dropped when gqlparser indexed fragments. v2.5.59 does, and **the budget is still needed**:
measured with it removed, the largest fragment DAG the token limit admits (1 362 fragments,
58 KB) validates in 2.3 s under the large-document rules, because the rules still walk a
fragment once per spread that reaches it. The count measures that too, so it stays. The
linear merge rule is still needed as well: on the same release, 1 249 fragments spread once
validate in 1.47 s under gqlparser's rule and 5 ms under the replacement. **Agreement includes list nullability**: gqlparser steps into a
list without comparing the list's own non-null, the replacement compared it, and `[Int]!` against
`[Int]` under one response name was valid until a document grew past 256 selections
(`TestMergeValidityDoesNotDependOnDocumentSize`). The differential's schema had no `[T]!` field.

**Plan compile (`plan.go`).** A document is parsed and validated once and
cached in an LRU (`docEntry`), bounded by entry count and by bytes
(`WithPlanCacheBytes`, 64 MiB by default). The byte budget matters more than it looks: a
parsed and validated document retained roughly 26 times its query text, measured linear from
64 KiB to 1 MiB on an alias-heavy query (other shapes will differ), so without it 1024 distinct
valid 1 MiB queries of that shape would hold tens of gigabytes. The
document is cached before the depth and complexity guard runs, so that guard does not bound
this. **A document is charged what it holds: its text, the document parsed from it, and each
kept plan** (`plan.size`, summed by the compiler: 176 bytes a `planField` plus its key, each
selection set once). The budget used to count text alone, and a plan is not a function of the
text: it holds a field per possible type of everything selected on an interface, so 990
aliases on an interface with 1 000 implementers -- 8.8 KB, complexity 991 -- was a 190 MB plan
the cache reported as 8.8 KB, and eight of them 1.5 GB. The estimate is within 1% of the heap
on that shape (`TestAPlansSizeIsNearWhatItHolds`). **Then it counted text and plans and not the
parsed document**, which is kept exactly as long and is the larger: 1 100 distinct 54 KB
documents each running a small operation held 265 MB under 16 MiB. `documentBytes` walks the
document once, in `planCache.put`, and adds a constant per node -- the node rounded as the
allocator rounds it, 64 bytes for the lexer token its `Position` points into (gqlparser takes
`&token.Pos`, which keeps the token), and its slot in the list holding it: 232 bytes a field,
284 an argument with its value. **Comments are nodes**: gqlparser attaches them, the token
limit counts each as one token, and `#` on a line of its own is 2 bytes of text and about 100
held, 47 times the text of the comment-heavy shape. A list literal is 70 times its text.
Block strings and escaped strings are copies and are charged their length. Fourteen shapes are
held to within a third of the measured heap (`TestADocumentsChargeIsNearWhatItHolds`; measured
0.90 to 1.06), each dominated by one kind of node so that dropping that kind's term fails its
shape -- the first version of the test had mixed shapes, and three terms could be deleted with
it green. The one term inside the tolerance is the position of an input object's field
(a list element has none): 9% of the input-object shape. `TestThePlanCacheBoundsWhatLargeDocumentsHold`
is the adversarial case against the heap. **The default moved from 16 to 64 MiB with it**: an
ordinary 1.2 KB document is 53 KB to keep (28 parsed, 25 planned;
`TestTheDefaultPlanCacheHoldsEveryOrdinaryDocument`), so 64 MiB is the 1 024 the entry count
allows with a fifth to spare, where 16 MiB counted honestly is a third of them and counted the
old way was 650 documents holding twice what it said. A plan that would take its document past the whole budget
is not kept (`docEntry.unkept`) and is compiled per request, outside the document's lock after
the first refusal. **That is the cost of not expanding lazily, and `WithMaxPlanFields` is the
answer to it**: such a plan takes 1 s (1 000 types) to 4.6 s and 952 MB (5 000) to compile, on
every request rather than the first, and the complexity limit counts 991. Lazy per-type
expansion was investigated and rejected: authorization site numbering (`buildAuthShape`),
`Selection.Fields`, the cost walk and schedulability all read every possible type at compile,
so a type compiled on first use would change what each of them has already answered. The
limit refuses instead, on the product: `metricWalker.fields` counts one per response key of
each selection the walk visits, and the walk's memo is the compiler's, so for an operation
that compiles the count **is** `len(fields)` summed over the plan's selection sets
(`TestThePlanFieldCountIsThePlans` over twenty shapes, `planFieldsOf` in the oracle, and the
fuzz target). Off by default like depth and complexity, deliberately: the largest known
consumer has an interface with about 5 500 implementers, and a default that refused a
legitimate query there would be worse than the finding. **Refusing costs the limit, not the
plan**: `settled` returns true for every open selection once the count is past the limit, so
990 aliases on 5 000 implementers at a limit of 100 000 is 103 selections, 100 981 fields
collected and 206 000 allocations, the same on 1 000 implementers, where planning it is
4.95 million fields and 30 million allocations (`TestRefusingAPlanCostsTheLimitNotThePlan`
counts steps and allocations, not time). **Introspection is counted here though it is free to
depth and complexity**, because its fields are in the plan (the GraphiQL query is 64): the
walk goes into `__schema` and `__type` for the count alone, and `uncharged` keeps the
complexity and depth limits from stopping it in there, which would leave the count short for
an operation that is then accepted. It is not part of `RequestsUnbounded`. **Concurrent misses for one query text share a single parse** (`Executor.document`,
`docCall`): a 100 KB query measured about 8 ms and 6.8 MB to parse and validate, and 64 identical
requests on a cold cache took 19 times the wall time of one. Plan compilation already had this
property through `docEntry.mu`; parsing did not. Only a success is cached — a failure is shared
with requests already waiting and no further, so distinct invalid queries cannot evict valid
documents, which is why caching validation failures was declined. **The leader keeps its errors
and stores clones for the waiters**, who clone again: the first version handed waiters the
leader's own `*Error`s to clone while the leader's presenter was annotating them, a race only a
presenter that mutates its argument hits (`DefaultErrorPresenter` copies first) and only `-race`
shows (`TestDocumentFlightPresenterMayMutate`). `Error.clone` copies `Path` and `Locations` as
well, since an append on a shallow copy writes into the other's array. A waiter gets an internal
error rather than a nil entry if the parse panicked. `docMu` is one lock for
the executor, and a miss hashes the query text under it -- which this file called "known and
accepted" for a long time without measuring. Measured now (`BenchmarkDocumentMiss`, every
iteration a distinct query so every one misses): 841.8us/op at `-cpu 1`, 326.0 at 2, 116.8 at
4, 71.3 at 8, 60.8 at 16 -- 13.8x on 16 cores, still climbing, with allocations constant at
2 578/op. **Misses scale; the lock is not the bottleneck**, because it covers only the hash
and the map lookup while parse, validate and compile happen outside it. The pessimistic note
was wrong and the number replaces it; re-measure before believing either. The tests hold the parse open with `testHookParseDocument` inside `testing/synctest`,
so "concurrent" is exact. Each `(operation, @skip/@include variant)` compiles to an
immutable `plan` with fragments flattened, directives constant-folded per variant (up to
`maxCondVars` boolean variables), arguments pre-decoded and response keys pre-serialized.
**Variants are bounded twice, because a client chooses them**: sixteen conditional variables
are 65 536 plans of one query text, every one used to be kept while its document stayed
cached, and the budget counted the text once -- 2 048 variants of a 17.8 KB query held 1.1 GB
under an entry the cache reported as 17.8 KB. A document keeps at most `maxPlanVariants` (64)
and each plan is charged what it retains (`planCache.charge`), evicting
other documents to make room; past either bound the variant is compiled for its request and
not kept (`plan_variants_test.go`). **A request's arguments are its own, by the cheapest of three ways**
(`argsCopier.sharing`, asked of the decoded value at plan compile, so an optional argument left
out costs nothing). A resolver is handed its argument struct by value, and a copy still points
wherever the original did. *Shared*: the value holds no non-nil pointer, map, interface or
slice with capacity, and the plan's serves every request. *Copied* (`planField.freshArgs`): all
it holds is top-level pointers to a scalar's or enum's Go type that is plain data, and the
struct and its pointees are copied into one block -- **one allocation, whatever the number of
pointers**. *Decoded again*: everything else -- a slice, a map, an `Omittable` around a
pointer, a pointer to an input object, a value behind an interface -- and **one pointer found
in two fields**, which a setter written by hand may have done and a copy would split. A
hand-written setter is otherwise copied like a derived one and runs once, at plan compile
(`TestASetterWrittenByHandRunsOnceForAPlannedLiteral`); decoding every such binding again
measured 422 ns and 6 allocations going to 738 ns and 15 on `BenchmarkExecuteConstantArgs`. The
first version of this rule looked at the literal's kind -- lists and input objects -- and
missed that a nullable scalar binds as a pointer: `clamp(first: 500)` with a resolver clamping
`*a.First` answered 500 and then 100, and `-race` reported it. The second decoded every such
argument again, five allocations for `conn(first: 5)` -- the argument map, the number, the
struct, the int -- on the commonest argument there is; the copy is one
(`BenchmarkQueryCostDisabled` 15 -> 20 -> 16, `TestCopyingLiteralArgumentsIsOneAllocation`).
`time.Time` is the one struct not looked into. The decoded value stays on the plan for
`SelectedField.Args` either way. `freshArgs` sits in `dynamicArgs`'s padding: `planField` is
still 176 bytes.
The variant store also changed shape after a review of this change: a variant that will not be
kept is compiled outside `docEntry.mu` (`TestAnUncachedVariantIsNotCompiledUnderTheDocumentLock`,
which looks at the lock from inside a compile), since it is compiled again on every request for
it and under the lock held up every other request for the document.
`selectionSet` carries `byType` for abstract parents plus the scheduling counts the
executor needs. Abstract parents expand through a memo keyed on `(parent type, selection
set)`, so the expansion is a DAG rather than a tree — without it, 8 implementers selected 6
deep built 2,696,338 selection sets; with it, 64. The memo key is a fingerprint of AST node
identities, not of the selection slice: `buildField` allocates a fresh slice when a response
key has more than one AST node, so a pointer key is defeated by `{ a { b } a { b } }`. **A spread is
fingerprinted by the fragment it names** (unless this variant excludes it), so one fragment
under a thousand fields is one selection set, where numbering the spread node made it a
thousand collects and a thousand copies in the plan: 900 fields spreading 2 500 aliases went
from 3.8 s and 433 MB to 1.8 ms and 0.5 MB. Fields that add something of their own beside the
spread are still distinct selections and still collect the fragment each
(`TestOperationMetricsStopsCollectingOnceTheOperationIsRefused` bounds the refusal, nothing
bounds the compile: 700 x 7 900 same-name fields is 240 ms, once per document text). Every
walk over a plan must memoize on `*selectionSet` for the same reason, `queryCostOf` included,
because it runs per request. Depth, complexity and the plan's field count are computed by `operationMetrics` from the
document before `compilePlan`, so the limits refuse a query rather than reporting on one
already expanded; `plan_metrics_oracle_test.go` holds the plan-tree walk it replaced, and the
two are checked against each other by `TestOperationMetricsMatchesPlan` and fuzzed by
`FuzzOperationMetrics`. The guard's value is structural, not latency: with memoization already
in place, a rejected query and a compiled one finish in the same sub-millisecond range on the
fan-out fixture, since
the memo bounds compilation whether or not the guard runs first — what the guard actually
buys is that no plan is built or cached for a rejected query, and that compilation stays
bounded by document size times type count, which memoization alone does not bound. The guard
rejects from `execute`/`Subscribe` directly, before an `OperationContext` exists, so a
rejected query never reaches `opChain` or any `OperationInterceptor` — `ext/otel` never
renames its span or sets the operation attributes, and `ext/throttle` never sees the request
to meter it. That is one `operationMetrics` walk over the AST, not a plan compile, and **the
refusal is kept** per (operation, variant) in `docEntry.refused`, as a plan would have been:
a repeat is a map lookup (`TestARefusedOperationIsNotWalkedAgain`). It used to walk again on
every request, under the document's lock. The walk still runs per request where nothing is
kept: `docEntry.planUncacheable()`, and variants past `maxPlanVariants`. **Once over a limit
the walk stops** as soon as it has collected `metricExactWork` fields (`settled`): possible
types are taken in schema order so the figure reported is stable, and a small walk is finished
so an ordinary refusal still says by exactly how much. Complexity and depth are a selection's
own, so being over them settles that selection; the plan field count is the walk's, so being
over it settles all of them. A subscription
over the limit is rejected once at `Subscribe`, before the stream opens, instead of emitting
an error `next` on every event as it did before this guard existed. Cost depends on the
variables, so `Subscribe` refuses it separately (`rejectIfOverCost`) after coercing them and
still before the source opens (`TestSubscribeRefusesAnOverCostOperationBeforeTheSourceOpens`);
each event's `OperationContext` inherits the base's computed cost, or `oc.Cost()` in an event
interceptor is the no-model fallback (`TestSubscriptionEventCostUsesTheConfiguredModel`).
**The page size is read in every spelling `Int` accepts**: `asCostInt` falls back to
`Float64` for `5e2` and `500.0`, which `rawInt64` coerces, or such a page is priced as
`DefaultListSize` while the resolver receives the real one
(`TestAFloatSpelledPageSizeCostsTheSameAsAnInteger`). **And it is read where the resolver
gets it from**: an omitted argument, or one given a variable the request did not set, is priced
at its declared default (`pageValue`); `items(first: Int = 100)` three deep cost 1 111 omitted
and 1 010 101 written out (`TestAnOmittedPageSizeIsPricedAtItsDeclaredDefault`).

**A null for `@skip`/`@include` is a request error** (`nullCondition`). A variable with a
default may be declared nullable in that `Boolean!` position, so validation cannot refuse it;
folded into the variant as "not true" it ran the request as though the client had chosen.
`variantKey` notices the null for free and the walk that finds the directive runs only then,
over the one operation (`TestANullConditionVariableIsARequestError`). **A literal argument is
decoded in every variant** (`checkSkipped`): compile decodes the ones it keeps, and whatever a
directive excluded is walked by concrete type and decoded too, so an out-of-range `Int` or a
custom scalar's refusal is the same validation error whatever the variables say
(`TestALiteralArgumentIsValidatedInEveryVariant`). Not covered: a bad literal beside a
variable argument on one field is still a field error at execution.

**A variable's default is validated once per document** (`variableDefaultErrors`, in
`parseDocument`). gqlparser checks a default's kind and not its value, so `$l: Int = 99999999999`
ran the operation, sibling resolvers included, and failed whichever field used it, where the same
literal as an argument is a validation error. **A list under a paid connection field is priced by
its own page size when it names one** (`fieldCost`): it is then a second page rather than the
connection's edges, and `items(first: 500)` used to cost what `items(first: 5)` did.

**Operation interceptors wrap the engine's own limit check; they do not follow it.**
`rejectIfOverCost` and `attachCost` are the innermost layer of `opChain`
(`buildChains`), installed only when a cost model is configured; depth and complexity are
refused before a plan exists and have no second check, and an interceptor registered earlier sits further out. So an
extension reading `OperationContext.Cost` runs before the engine would compute it, which is
why `execute` computes it eagerly whenever a cost model is configured, and why a limiter must
be registered before any interceptor that should not run for a request it rejects.

**Actual query cost (`limits.go`).** `QueryCost.Actual` sums the weight of every field
really resolved, alongside the requested cost computed from assumed list sizes; the two
together say whether `DefaultListSize` is near reality. Weights are resolved onto
`planField.costWeight` at plan compile, so the write path adds an integer rather than
looking up a coordinate, and the weight is zero unless the feature is on.

`QueryCost.Connections` prices a Relay connection by its `first`/`last`, which sit on the
connection field one level above the `edges` list they bound and are otherwise invisible:
without it `conn(first: 2)` and `conn(first: 200)` both cost `DefaultListSize`. The page size
pays for the list directly inside it and nothing deeper, or the two multiply and a page of
200 prices as one of 2000. Off by default: it changes the number an existing deployment set
`Max` against. **Cost arithmetic saturates** (`costAdd`, `costMul`): the client picks the
page sizes, and three nested `first: 2147483647` lists wrapped to a negative cost that passed
any `Max` and credited `ext/throttle`. **Complexity saturates too** (`plan_metrics.go`): the walk is linear in the
document but measures a tree that can double per level, and 64 fragments each selecting a
self-referencing field under two aliases wrapped it to -1 -- a 5 KB request under any
`WithMaxComplexity` that held gigabytes (`TestComplexitySaturatesInsteadOfWrapping`). Any new
sum over the walk goes through `costAdd`. The walk carries its state on `costWalk`, and **a memo over it must key on
`paid` as well as the selection set** — the same `*selectionSet` costs differently paid and
unpaid.

**`@cost` and `@listSize` are read once, at `NewSchema`** (`cost_directive.go`), onto
`fieldDef.cost`; the walk reads that pointer, never a directive, and only when `costWalk.sdl`
is set -- `ensureCost` sets it, `OperationContext.Cost`'s no-model fallback does not. A
directive counts only when declared in the specification's argument shape, bare or under a
federation `@link` spelling (`fedlink.ReadLinks`), so a schema's own `@cost(complexity:)`
neither prices nor fails. A `FieldWeight` entry wins over `@cost`; a type's `@cost` weighs the
fields returning it (an abstract type, its costliest member); an implementing field inherits the
interface field's `@listSize`. `sizedFields` is priced by `setCost` over the field's
sub-selection with the page size handed to the named lists, without memoizing that one set:
each plan field is visited at most once per memo key of its parent, so it stays linear.
Malformed literals are build errors (gqlparser does not type-check directive arguments).
Not implemented, by choice: `@cost` on arguments and input fields (checked, not priced -- it
would need a per-request walk of argument values), dotted `slicingArguments` paths and
list-length slicing (Apollo extensions; refused at build), enforcing
`requireOneSlicingArgument` (the IBM text says "may"), and per-element weight multiplication
(this model charges a field's weight once). `limits_costdirective_test.go`; breaking the
`FieldWeight` precedence, the per-field `slicing`, `sized`, interface inheritance, the abstract
maximum or the `sdl` gate each fails a named test there.

## Field arguments are read off the AST, never through `ArgumentMap`

`fieldArguments` walks `f.Definition.Arguments` itself and evaluates each one with `astJSON`.
It used to call `ast.Field.ArgumentMap(vars)` and normalise the result with `asJSON`, which
routes every literal through gqlparser's `Value`, and that has two properties a request path
cannot have.

**It panics on an integer literal wider than int64** -- `strconv.ParseInt: value out of
range`, raised inside `arg2map`. Validation does not save you: `Int` and `Float` reject an
oversized literal, but **a custom scalar accepts anything by definition**, so
`{ f(v: 123456789012345678901234567890) }` against any schema declaring a custom scalar
argument is a client-supplied panic. It escapes `Execute` -- `WithRecover` guards resolvers,
not argument coercion -- and it is reachable from plan compile (`plan.go`) as well as from
execution and both subscription paths. Any schema with a `Decimal`, `JSON`, `Any` or `Cursor`
scalar taking an argument had it; the real consumer schema declares ten.

**And it rounds a float literal through float64**, so `9007199254740993.0` reached a custom
scalar as `9.007199254740992e+15` when inlined and exactly as written when sent as a variable,
as did `1e3` (`"1000"` against `"1e3"`) and `1.0` (`"1"` against `"1.0"`). `astJSON`'s own doc
says literals and variables must produce the same representation so custom scalars see one
form; they did not, and a `Decimal` decoded a different number depending on whether the client
parameterised the query. `astJSON` keeps `json.Number(v.Raw)`, so the text survives and both
failures are unreachable.

The replacement is `arg2map`'s logic verbatim except for that substitution and returning the
error instead of panicking: a supplied argument wins, a variable absent from `vars` leaves the
argument unset so its default applies, everything else falls back to the definition's default.
All four call sites already handled a decode error, so the error joins that path.

It costs nothing. Interleaved n=12 over `ExecuteConstantArgs`, `ExecuteVariableArgs` and
`PlanCompileWithConstantArgs` -- benchmarks added with this change, because **every engine
benchmark uses argument-free fields, so measuring one against them measures nothing**:
allocations identical sample for sample on all three, constant-argument and plan-compile time
not distinguishable, and the variable path **-5.11% (p=0.003)**, since it no longer builds a
Go value only for `asJSON` to rewrite it.

`TestACustomScalarSeesLiteralsAndVariablesAlike` drives both failures across eleven shapes.
Reverting `fieldArguments` to `ArgumentMap` fails it on the exponent, trailing-zero and
precision cases and panics the binary on the wide-integer one.

**Introspection is not charged against depth, complexity or cost, and gqlparser's
`MaxIntrospectionDepth` runs as shipped (replaced here until v2.5.59).** `examples/backoffice`, configured the way the docs
recommend (`WithMaxDepth(10)`), refused the introspection query GraphiQL and every client
generator send with `MAX_DEPTH_EXCEEDED`: its `TypeRef` fragment nests `ofType` seven deep. On a
300-entity schema that query is also 4.3 MB and, priced by list sizes, costlier than any
budget an API would set for its own queries. So `__schema` and `__type` count as one field in
`metricWalker` (and the plan oracle, which must agree), are free in `fieldCost`, and carry no
`costWeight` -- nor does any field of a `__` meta type, which only introspection reaches.
What bounds introspection instead is graphql-js's rule: a path may pass through at most two of
`fields`, `interfaces`, `possibleTypes`, `inputFields`. **gqlparser ships that rule in its
default set, and until v2.5.59 without a memo**: it re-walked every path through fragment
spreads, so 24 fragments each spreading the next twice -- 1.1 KB -- cost 2.0 s of validation,
doubling per fragment, with introspection disabled too. This repository replaced it with a
memoized copy for as long as that was true. v2.5.59 memoizes it upstream, every introspection
test passes on gqlparser's own rule, and the copy is gone; with introspection disabled the rule
is still removed, since `NoIntrospection` refuses anyway.
`TestMaxIntrospectionDepthIsLinearInFragments` (41 fragments, 10 s budget) now guards the
dependency rather than a copy of it.
