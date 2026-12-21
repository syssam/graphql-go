# Code Review & Claude Code Verification Checklist

- **Date:** 2026-12-10
- **Commit Reviewed:** `d3d7555` (`main`)
- **Go Toolchain Observed:** `go1.27.4 darwin/arm64`
- **Overall Mark:** **90 / 100 (Grade: A)**

## Verified Automated Baseline (`d3d7555`)

| Check | Scope | Result |
|---|---|---|
| `GATE_REQUIRE_ALL=1 sh scripts/gate.sh -short` | All 5 modules (`root`, `benchmarks`, `compare`, `examples/backoffice`, `lint`) | PASS (`go vet` + `go test -race -count=1 -short`) |
| `go test -count=1 -run '^TestAllocationBaseline$' -v .` | Root package allocation contracts | PASS |
| `go test -count=1 -run '^TestPublicAPISurface$' -v .` | 478 exported declarations across 16 packages | PASS |
| `golangci-lint run ./...` | All 5 modules (generated code included) | 0 issues |
| `govulncheck ./...` | All 5 modules | 0 vulnerabilities |
| `go mod tidy -diff` | All 5 modules | 0 diffs |
| `gqlvet ./...` | All 5 modules | 0 issues |

## Instructions for Claude Code

Work through each unchecked item below in priority order (`P0` → `P1` → `P2` → `P3`), following `CLAUDE.md` and `docs/external-review.md`:

1. **Verify against `HEAD`:** Inspect the cited file paths, line numbers, and symbols to confirm the issue still exists.
2. **Reproduce first:** Write a minimal failing regression test (or compilation check for `codegen`) before editing production code (`/break-it`).
3. **Fix or decline explicitly:** Implement the fix, or mark `[~] Declined` with a short rationale if the trade-off is intentional.
4. **Guard invariants:**
   - Run `TestStructSizes` if modifying `execState`, `OperationContext`, or `planField`.
   - Run `go test -count=1 -run '^TestAllocationBaseline$' -v .` (without `-race`) if touching the execution hot path.
   - Run `go test -run TestPublicAPISurface .` (and update `docs/public-api.txt` via `-update-api` only for deliberate API changes).
5. **Run the full gate before marking `[x]`:** Run `GATE_REQUIRE_ALL=1 sh scripts/gate.sh`, `golangci-lint run ./...` in all 5 modules, and `gqlvet ./...` in all 5 modules.

---

## Scorecard (90 / 100)

| Dimension | Score | Notes |
|---|---:|---|
| Architecture & Core Engine Design | 9.5 / 10 | Compiled DAG plan, pooled zero-reflect write path, clean `WaveCoordinator` |
| Specification Conformance & Correctness | 9.0 / 10 | Strong differential testing vs `graphql-js` & HTTP audit; minor edges in `rawInt64`, `TypeResolver`, `fed` |
| Security, DoS Hardening & Authorization | 8.8 / 10 | Fail-closed authz & linear validation; Fiber `StreamRequestBody`, subscription error masking, and `__schema` cost gaps |
| Concurrency, Lifecycle & Resource Safety | 8.9 / 10 | Solid WS/SSE drain & singleflight parse; concurrent `WithMaxResponseBytes` early-abort & WS ping join gaps |
| Codegen & Developer Experience (`codegen/`, `cmd/gqlc/`) | 8.6 / 10 | Atomic writes, header checks, case-safe pruning; `Convert` on `Resolve`, empty-`@key` federation, and keyword collisions |
| Public API Ergonomics & Dependency Hygiene | 8.4 / 10 | Clean typed constructors; 62-module root `go.mod`, non-blocking `WithMaxConcurrency`, `DefaultCSRFHeaders` mutability |
| Testing, CI & Verification Rigor | 9.8 / 10 | Multi-module gate, `-race`, fuzzing, alloc baseline, API golden, Postgres CI, `gqlvet` |
| Documentation & Operational Honesty | 9.2 / 10 | Unusually candid trade-offs and measurements; some numeric/status drift across docs |

---

## P0 — High-Severity Checklist (Security, Correctness, Concurrency, Broken Codegen)

- [x] **[H1] `MaskingErrorPresenter` bypass & error-chain/extension stripping on subscription open and interceptors** — **2026-12-10:** Fixed: subscribeRawError presents the raw error, then adds Path/Locations (TestSubscribeOpenErrorReachesThePresenterRaw).
  - **Files:** `subscription.go:244-247` (`Executor.subscribe`), `subscription.go:272-281` (`Executor.interceptorRefusal`), `errors.go:319-331` (`MaskingErrorPresenter`), `exec.go:561-583` (`Executor.requestError`)
  - **Trigger:** When `WithErrorPresenter(graphql.MaskingErrorPresenter)` is configured and either a `Subscribe`/`SubscribeArgs` opener or a `SubscriptionInterceptor` returns a raw non-`*Error` (e.g., DB/Redis error), `subscribe` (`Errorf("%v", serr)`) and `interceptorRefusal` (`&Error{Message: err.Error(), Err: err}`) wrap it into a `*graphql.Error` *before* calling `e.presenter`. `MaskingErrorPresenter` (`errors.go:323`) sees `errors.As(err, &gerr)` and passes internal error messages verbatim to the client. In `subscribe` (`line 246`), `Errorf("%v", serr)` also strips custom `*Error` codes/extensions, omits `Locations` (`f.ast.Position`), and severs `Unwrap()`.
  - **Suggested Fix:** Pass the raw `error` through `e.presenter(ctx, err)` before attaching `Path` and `Locations` (generalize `requestError` or add a raw-error path for `subscribeError`, keeping nil-presenter fallback).

- [x] **[H2] `WithMaxResponseBytes` mid-execution early-abort bypassed on concurrent fields & lists** — **2026-12-10:** Fixed: reportTask after each concurrent task (TestAConcurrentTaskReportsItsBytesBeforeReturning); alloc baseline unchanged.
  - **Files:** `exec_object.go:685-740` (`writeFieldsConcurrent`), `exec_object.go:762-810` (`writeListConcurrentPlain`), `exec_object.go:818-894` (`writeListConcurrent`), `internal/jsonw/writer.go:162-192,365-369`
  - **Trigger:** `OverLimit()` is checked only *before* resolving/writing a field (`exec_object.go:73,86`), never after a concurrent task finishes writing into its pooled `sub` writer. For queries like `{ items { bigText } }` (concurrent list of resolvers returning large leaf values), each task writes into `sub` (`sub.reported` remains 0–11 bytes) and exits without reporting `len(sub.buf)` to `budget.used`. `w.Splice(r.buf)` only adds `sub.reported`, so `w.LimitExceeded()` remains `false` across all elements until `finishData` (`exec.go:723`) rejects the fully-allocated response at the end.
  - **Suggested Fix:** Flush each concurrent task's written bytes to the shared budget before returning from `g.run` (e.g., call `sub.OverLimit()` at task completion, or account for `len(sub.buf) - sub.reported` in `Splice` / after `callLeaf`), verifying `TestAllocationBaseline` remains unchanged.

- [x] **[H3] Fiber `StreamRequestBody: true` bypasses `WithMaxBodyBytes` and corrupts 413 into malformed 400** — **2026-12-10:** Fixed (streamed body read through LimitReader, clean 413). "Bypasses WithMaxBodyBytes" was overstated.
  - **Files:** `transport/gqlfiber/source.go:65-71`, `transport/gqlfiber/handler.go:202-205`, `transport/gqlfiber/sse.go:126-129`
  - **Trigger:** On a Fiber v3 app with `fiber.Config{StreamRequestBody: true}`, `s.c.BodyRaw()` buffers up to `fiber.Config.BodyLimit` instead of bounding reads to `WithMaxBodyBytes`. When a streamed POST exceeds `BodyLimit`, Fiber immediately writes HTTP `413` `"Request Entity Too Large"` and `BodyRaw()` returns `[]byte(err.Error())` (33 bytes); `source.Body(limit)` sees `33 <= limit`, passes it to `httpreq.Decode`, which fails with `400` and appends a GraphQL JSON error onto `"Request Entity Too Large"`.
  - **Suggested Fix:** In `source.Body(limit)`, check `if s.c.Request().IsBodyStream()` and read from `s.c.Request().BodyStream()` via `io.LimitReader(stream, limit+1)`, returning `httpreq.ErrBodyTooLarge` when length exceeds `limit`. Add tests for `StreamRequestBody: true`.

- [x] **[H4] `gqlsse` swallows `rc.Flush()` errors on stalled/disconnected peers (parity bug vs `gqlfiber/sse`)** — **2026-12-10:** Parity fix only: over HTTP/1.1 net/http already cancels r.Context(), so no leak was reproduced.
  - **Files:** `transport/gqlsse/handler.go:289,325,332,422-433` (compare `transport/gqlfiber/sse.go:366-368,375-377,449-455`)
  - **Trigger:** Under `net/http`, small SSE events and `":\n\n"` keep-alives fit in the server's 4 KiB write buffer, so `Write` returns `nil` and the actual `i/o timeout` (from `WithWriteTimeout`) or `EPIPE`/`ECONNRESET` occurs in `rc.Flush()`. `h.flush(rc)` logs the error and returns nothing, and `flushed` disarms the write deadline—leaving stalled or dead subscriptions open indefinitely.
  - **Suggested Fix:** Have `flushed(rc)` return `bool` (treating only `errors.Is(err, http.ErrNotSupported)` as non-fatal) and return immediately from `subscribe` on flush failure.

- [x] **[H5] `gqlwsproto` ping goroutine is not joined before `Serve` returns (shutdown/drain & socket teardown race)** — **2026-12-10:** Fixed: ping goroutine joined via c.pinged; fastSocket.Write returns net.ErrClosed.
  - **Files:** `internal/gqlwsproto/conn.go:203-222,802-825`, `transport/gqlfiber/ws.go:125-127,194-196`, `transport/gqlws/handler.go:179`
  - **Trigger:** `startPings()` launches a goroutine not tracked by `c.wg`, and `stopPing()` closes `done` without waiting for the goroutine to exit. If a ping ticks as the connection closes (especially while blocked in `fastSocket.Write`), `Serve` returns and `drain.Leave()` completes while the ping goroutine is still writing, racing with `defer conn.Close()` / `defer ws.CloseNow()`.
  - **Suggested Fix:** Wait for the ping goroutine to exit inside `stopPing()` before `Serve` returns, and check `if s.closed { return net.ErrClosed }` inside `fastSocket.Write`.

- [x] **[H6] `codegen/manifest_emit.go` drops `FieldBinding.Convert` on non-pure methods (`Resolve`/`ResolveArgs`) — emits uncompilable Go** — **2026-12-10:** Fixed.
  - **Files:** `codegen/manifest_emit.go:68-91`, `codegen/autobind_fields.go:64-75`
  - **Trigger:** An object method matched by `AutoBind` or `Manifest` that takes `context.Context` and/or returns `error` AND requires basic-type conversion (e.g., `func (u *User) ExternalID(ctx context.Context) (string, error)` for `ID!`, or `Count(ctx context.Context) int64` for `Int!`). `manifestFieldCall` applies `wrap(...)` only in `FieldStruct` and `fb.pure()`, omitting conversion in the `Resolve`/`ResolveArgs` branch (`lines 74-90`).
  - **Suggested Fix:** Apply `Convert` wrapping in `Resolve`/`ResolveArgs` (converting the first return value before returning `(goRet, error)`).

- [x] **[H7] `codegen/emit_schema.go` emits uncompilable `schema.go` for federated subgraphs with zero `@key` types** — **2026-12-10:** Fixed (only the unused `none` broke the build).
  - **Files:** `codegen/emit_schema.go:47-56,141-143,220-228`
  - **Trigger:** `Config.Federation: true` on a subgraph with no resolvable `@key` types (valid in Apollo Federation v2 and supported by `fed/fed.go:154-208`). `emitSchemaFederated` / `emitSchemaGrouped` unconditionally imports `"context"` and `emitPlaceholderEntities` declares unused `none := func(context.Context, fed.Representation) (*struct{}, error) { return nil, nil }`.
  - **Suggested Fix:** Conditionally emit `"context"` and `none` only when at least one resolvable `@key` type is present.

- [x] **[H8] `codegen/group.go`: `sanitizeGroup` omits `vendor`, `testdata`, and Windows reserved device names** — **2026-12-10:** Fixed, including refusing a source named after a Windows device (con.graphql) before any write.
  - **Files:** `codegen/group.go:215,267-289`, `codegen/groupdir.go:75-90`, `codegen/prune.go:164-166`
  - **Trigger:** Multi-group schema containing `vendor.graphql`, `testdata.graphql`, or `con.graphql`/`aux.graphql`/`nul.graphql`. `Output/vendor` violates Go's `vendor` import rules and is skipped by `go build ./...` (`Config.Verify`) and `prune.go:164` (`ignoredDir`), leaving stale files unpruned and invisible to `codegen.Check`.
  - **Suggested Fix:** Reserve `"vendor"`, `"testdata"`, and Windows reserved device names (`con`, `prn`, `aux`, `nul`, `com1`-`com9`, `lpt1`-`lpt9`) in `groupDirNames` / `reservedGroup`.

- [x] **[H9] `codegen/wire.go` and `codegen/scaffold_group.go`: Go keyword package/import alias collisions** — **2026-12-10:** Fixed via packageIdent + predeclared checks (identFrom unchanged to keep pathQualifier output).
  - **Files:** `codegen/wire.go:18-21,46-50`, `codegen/scaffold_group.go:91,322-363`, `codegen/scaffold_imports.go:125`
  - **Trigger:** `Wire.Deps` or `Scaffold` target directory named after a Go keyword (e.g. `internal/default.Handler`, `example.com/app/select.Deps`). `wire.go:47` checks only `taken[q] || wireNames[q]` (missing `predeclared(q)` / `token.IsKeyword`), emitting `import ( default "..." )`; scaffold emits `package default`.
  - **Suggested Fix:** Check `predeclared(q)` in `wire.go:47` and validate/remap keyword package names in scaffold target validation.

- [x] **[H10] `fed/prelude.go` hardcodes `extend type Query` and `_entities` lacks per-representation error isolation** — **2026-12-10:** (a) custom query root and (b) per-representation isolation both fixed: an entity's error is null + error at ["_entities", i] (internal/bindhook.ElementError, checked only on the no-match branch).
  - **Files:** `fed/prelude.go:42,52-58`, `fed/fed.go:35-37,56,254,261-304`
  - **Trigger:** (a) A subgraph using a custom query root (`schema { query: RootQuery }`) or a pure-entity Federation 2 subgraph with no `type Query` fails schema load or extends the wrong type. (b) Any single representation error in `Resolver`/`BatchResolver` fails the entire non-null `_entities: [_Entity]!` field and bubbles `data: null`, instead of isolating failure to `null` at `path: ["_entities", i]` as required by the Apollo Federation Subgraph Spec.
  - **Suggested Fix:** Detect the actual query root name from the parsed SDL (emitting `type` if absent vs `extend type` if present), and support per-representation error isolation in `resolveEntities`.

---

## P1 — Medium-Severity Checklist (DoS, Spec Edge Cases, Authz, Transports, Codegen, Extensions, Lint)

- [~] **[M1] Zero-cost bypass of `QueryCost.Max` and `ext/throttle` via aliased `__schema`, `__type`, and `__typename`** — **2026-12-10:** Declined: documented decision (limits.go:22, plan.md). limits.go:159 wording fixed.
  - **Files:** `limits.go:440-443`, `plan_metrics.go:221-235`, `ext/throttle/throttle.go:112-131`
  - **Details:** `fieldCost` returns `0` for `__typename`, `__schema`, and `__type` (ignoring sub-selections), and `WithMaxPlanFields` is off by default. On a server with introspection enabled and `WithQueryCost` + `ext/throttle`, repeated aliased `__schema` or `__typename` queries report `Cost() == 0`, bypassing `QueryCost.Max` and consuming `0` throttle bucket points while generating up to 64 MiB responses. Also `limits.go:159` doc says `__schema`/`__type` count as 1 in `QueryCost`, contradicting `fieldCost` returning `0`.
  - **Suggested Fix:** Charge at least `1` (or configurable weight / per-operation floor) for `__schema`, `__type`, and/or repeated introspection aliases in `fieldCost` / `ext/throttle`.

- [x] **[M2] `rawInt64` IEEE-754 `2^63` boundary bug (`9223372036854775808.0` overflows `int64`) + `ID` float consistency** — **2026-12-10:** Fixed: inInt64 bounds as powers of two. ID 1.0 string/int inconsistency left as is.
  - **Files:** `scalar.go:297-321,374-405`
  - **Details:** `float64(math.MaxInt64)` rounds up to `2^63` (`9223372036854775808.0`), so `math.Abs(f) > math.MaxInt64` is `false` for `json.Number("9223372036854775808.0")`, overflowing `int64(f)`. `decodeIDInt[int64]` accepts this without range checking; `case float64:` also lacks any `int64` range check. Additionally, `decodeIDString` rejects `1.0` while `decodeIDInt` accepts `1.0` via `rawInt64`.
  - **Suggested Fix:** Reject `f < -9223372036854775808.0 || f >= 9223372036854775808.0` in both `json.Number` and `float64` branches, check 32-bit `int` bounds when needed, and align `decodeIDInt` with `decodeIDString` on integral floats if appropriate.

- [x] **[M3] `@authorizeInput` literal-vs-variable divergence: null variable inside literal list `[$w]` reports `Null: true` on enclosing key/argument** — **2026-12-10:** Fixed (oracle test updated to the corrected rule).
  - **Files:** `authz_input.go:224-237` (compare `authz_input.go:281-293`)
  - **Details:** Under `case ast.ListValue:`, only literal `ast.NullValue` elements are skipped. A list element that is a variable `$w` bound to `nil` descends into `w.raw(elem, nil, p)` and calls `w.addNull(p)` on the enclosing `inputPos`, making `where: { and: [$w] }` (with `w=null`) emit `{Path: ["and"], Null: true}` indistinguishable from `where: { and: null }`.
  - **Suggested Fix:** In `ast.ListValue` (`authz_input.go:233`), also skip `ast.Variable` elements whose value in `w.vars` is missing or `nil`.

- [x] **[M4] `concreteValue` does not verify Go type matches `obj.shapes` after `TypeResolver`, causing field-level panics** — **2026-12-10:** Fixed: error instead of per-field panic. (The panic was already recovered, so severity was overstated.)
  - **Files:** `exec_object.go:341-365`, `object.go:280-290`
  - **Details:** When a custom `TypeResolver` returns a valid possible type name `"Dog"` for a value whose dynamic Go type is `*Cat`, `concreteValue` falls through the `switch rt` and returns `(obj, v, false, nil)`. Every selected field panics in `parentGetter` (`v.(P)`), and selecting only `__typename` succeeds silently as `"Dog"`.
  - **Suggested Fix:** Return an explicit error when `rt != obj.shapes.ptr && rt != obj.shapes.elem`.

- [x] **[M5] `Selection.Fields()` and `Selection.Sub()` iterate `s.set.byType` map in non-deterministic order on abstract types** — **2026-12-10:** Fixed: sortedTypeNames.
  - **Files:** `context.go:406,507`
  - **Details:** `for _, concrete := range s.set.byType` iterates a Go map in randomized order. When concrete implementers share an alias, both `Selection.Fields()` emission order and which concrete `SelectedField` wins for `f.Selection()` / `f.Withheld(ctx)` vary randomly between calls.
  - **Suggested Fix:** Iterate `s.set.byType` keys in sorted order (matching `authz_shape.go:88-95` and `plan.go:345-349`).

- [x] **[M6] `drainList` ignores `ctx.Err()` / `w.LimitExceeded()`, and `WithMaxConcurrency` never bounds goroutines/buffers** — **2026-12-10:** Drain half fixed (stops on cancellation). Goroutine half [~] declined: documented (operations.md, executor.md).
  - **Files:** `exec_object.go:471-478,485-497,643-655,762-789`, `stats.go:53-54`
  - **Details:** `drainList` drains an entire `iter.Seq` even after `ctx.Err() != nil` or `w.LimitExceeded()`, and `writeListConcurrent*` spawns `len(elems)` goroutines + `jsonw.Writer`s regardless of `WithMaxConcurrency` while `Stats().ConcurrencyInUse` caps at `cap(e.sem)`.
  - **Suggested Fix:** Check `ctx.Err()` / `w.LimitExceeded()` before and during `drainList` for `iter.Seq`; track actual active tasks or clarify `ConcurrencyInUse` semantics.

- [x] **[M7] `ext/throttle`: `peek()` on rejected oversized queries evicts LRU callers; clock skew / negative rate / panic refund gaps** — **2026-12-10:** (1)-(4) fixed; (5) [~] declined: documented "never charged more than the quote".
  - **Files:** `ext/throttle/throttle.go:114-122,133,140-150,177-205`
  - **Details:** (1) `quoted > MaximumAvailable` calls `t.peek(key)` → `t.bucketLocked(key)`, inserting unknown keys into the 10k-entry LRU and evicting depleted real callers (resetting them to full). (2) `b.last = now` updates even when `elapsed <= 0` on backward clock steps. (3) Negative `RestoreRate` subtracts points. (4) A panic in `next` leaks the pre-charged quote. (5) `actual > quoted` is never deducted.
  - **Suggested Fix:** Have `peek` avoid inserting absent keys; clamp `RestoreRate >= 0`; update `b.last` only when `now.After(b.last)`; refund on panic in `next`.

- [x] **[M8] Multiple `Accept` header lines ignored across `gqlhttp`, `gqlsse`, `gqlmux`, `gqlfiber`** — **2026-12-10:** Fixed (httpreq.Accept joins lines). The claimed gqlhttp/gqlfiber divergence was false: both read the first line.
  - **Files:** `transport/gqlhttp/handler.go:99`, `transport/gqlsse/handler.go:146`, `transport/gqlmux/gqlmux.go:142`, `transport/gqlfiber/handler.go:47`, `transport/gqlfiber/sse.go:60`
  - **Details:** `net/http` handlers call `r.Header.Get("Accept")` (first line only) while Fiber calls `c.Get("Accept")` (last line only), violating RFC 9110 §5.3 and causing `gqlhttp` (`406`) vs `gqlfiber` (`200`) parity divergence when multiple `Accept` headers are sent.
  - **Suggested Fix:** Join all `Accept` header values (`r.Header.Values("Accept")` / `c.GetReqHeaders()["Accept"]`).

- [x] **[M9] `gqlhttp` and `gqlfiber` leak `resp.Release()` on `QueryOnlyRefused` and omit `Allow: POST` on 405** — **2026-12-10:** Allow: POST on all 405s. Release leak refuted (queryOnlyRefusal has no buffer).
  - **Files:** `transport/gqlhttp/handler.go:168-172,202-204`, `transport/gqlfiber/handler.go:116-120,151-153`, `transport/gqlsse/handler.go:258-260`, `transport/gqlfiber/sse.go:210-212`
  - **Details:** `gqlhttp:171` and `gqlfiber:119` return early without calling `resp.Release()` when a `RequestInterceptor` swaps a GET into a mutation; all 4 handlers return `405` without `Allow: POST` (RFC 9110 §15.5.6 MUST); `gqlhttp:170` and `gqlfiber:118` hardcode `ast.Mutation` even for swapped subscriptions.
  - **Suggested Fix:** Call `resp.Release()` before returning, set `Allow: POST` in `refuseOverGET`/`refuseMutationOverGET`, and use the actual operation kind if known.

- [x] **[M10] `gqlfiber/sse.go`: `armer` panics on nil `c.RequestCtx().Conn()`** — **2026-12-10:** Fixed.
  - **Files:** `transport/gqlfiber/sse.go:218-225`
  - **Details:** `conn := c.RequestCtx().Conn()` can be `nil` in direct `app.Handler()(ctx)` / in-memory tests, panicking inside `SendStreamWriter` when `h.writeTimeout > 0`.
  - **Suggested Fix:** Guard `if conn != nil && h.writeTimeout > 0`.

- [x] **[M11] `fed`: `RequireAuthCoverage` blind spots, `Representation.Int()` ARM64 saturation, and `@key` composition checks** — **2026-12-10:** (2), (3) fixed. (1) [~] declined: deliberate exemption; a Query requirement still guards protocol fields.
  - **Files:** `fed/fed.go:208,39-45`, `fed/representation.go:28-71`, `fed/key.go:77-115`
  - **Details:** (1) `fed.Subgraph` exempts `Query._service`, `Query._entities`, and `_Service.sdl`; without `@requiresScopes` on `type Query`, `_service` leaks the full SDL even with `DisableIntrospection()`, `_entities` invokes entity resolvers unauthenticated, and per-field-guarded entities leak existence via `_entities { __typename }`. (2) `Representation.Int` (`line 51`) uses `v != float64(int64(v))` which saturates on ARM64 for `float64(1<<63)`, returning `(math.MaxInt64, true)`; `ID` rejects `int`/`int64` and `Int`/`Float` reject `int`. (3) `checkKeys` accepts `@key` on list fields or fields with arguments, and does not validate `@requires`/`@provides` field sets.
  - **2026-12-21:** `@requires`/`@provides` field sets are now checked by the same walker (`checkFieldSets`).
  - **Suggested Fix:** Fix `Representation` bounds/types, extend `checkKeys` (or add `@requires`/`@provides` validation), and document/warn when `RequireAuthCoverage` is used on `fed.Subgraph` without `type Query` guards.

- [x] **[M12] `ext/otel`: loader panic span status, `recordedKey{}` collision, and `ObserveExecutor(nil)` panic** — **2026-12-10:** Fixed (all three).
  - **Files:** `ext/otel/loader.go:34-66`, `ext/otel/otel.go:278-287`, `ext/otel/runtime.go:27,73`
  - **Details:** (1) `otel.Batch`/`MappedBatch` do not recover/re-panic to call `recordPanic(span)`. (2) `interceptOperation` relies solely on `recordedKey{}` to detect subscriptions; opening a subscription from an active request context misclassifies events and races on `*flag = true`. (3) `ObserveExecutor(nil)` panics asynchronously during metric collection.
  - **Suggested Fix:** Record panic on loader spans; check `oc.Operation.Operation == ast.Subscription` (or clear `recordedKey{}`) in `interceptOperation`; return an error on `ObserveExecutor(nil)` / `ObserveDrain(nil)`.

- [~] **[M13] `internal/sdlprint/print.go` emits invalid SDL `type Empty {\n}` for empty object/interface types** — **2026-12-10:** Refuted: gqlparser refuses empty types at load, so the input cannot occur.
  - **Files:** `internal/sdlprint/print.go:300-308,324-327`
  - **Details:** `gqlparser` populates `d.Fields` with `__typename` on empty object/interface definitions; `definition()` checks `len(d.Fields) != 0` while `field()` skips built-in fields, producing `type Empty {\n}` which fails to re-parse.
  - **Suggested Fix:** Check whether at least one non-built-in field exists before emitting `{ ... }`.

- [x] **[M14] `codegen` & `cmd/gqlc` medium-severity edge cases** — **2026-12-10:** b-g fixed. (a) refuted: the climb stops at outDir, which always holds schema.go.
  - **Files & Details:**
    - `codegen/prune.go:74-84,91-140` & `codegen/sdlcopies.go:114-132`: `removeStale` stops at `dir != root` where `root = EvalSymlinks(outDir)` while `stale` SDL paths use un-resolved `outDir`, risking removing empty ancestor directories when `outDir` is behind a symlink (e.g. `/var` → `/private/var` on macOS).
    - `codegen/autobind_unbindable.go:188-189`: `isGQLMarshaler` accepts non-empty interfaces as `UnmarshalGQL`'s parameter (fails to compile against `graphql.Marshaler[T]`).
    - `codegen/autobind.go:195-198`: `if len(man.Types) == 0` discards `man.ExtraEnums` discovered on input structs.
    - `codegen/scaffold.go:194-200` & `codegen/scaffold_group.go:130-135`: `splitTarget` omits `token.IsIdentifier(typ)` and `scaffold_group` skips `commentText(m.doc)`, failing mid-apply after writing files.
    - `codegen/scaffold_group.go:293`: raw `bytes.Contains` for group qualifier triggers false positives on comments/strings, adding unused imports.
    - `codegen/generate.go:280-286` & `codegen/pkgsource.go:21-43`: `verifyBuild` fails when `dir` is relative and `outDir` is absolute, and `pkgsource.dirOf` fails on un-absolutized `"graph"` when `go.mod` is in a parent directory.
    - `cmd/gqlc/main.go:342-356`: silently ignores flag-mode CLI flags when `-schema` is omitted (e.g. `-config gqlc.yaml -out other`).

- [x] **[M15] `lint/contextrace.go` false positives and false negatives** — **2026-12-10:** Method expressions, interface assignment, struct-key normalization, exclusive branches fixed; remaining bounds documented.
  - **Files:** `lint/contextrace.go:65-118,168-180,337,411-438`
  - **Details:**
    - *False positives:* mutually exclusive `if`/`else`/`switch` branches; two distinct local `OperationContext` variables or separate `t.Run` closures; reassigned key variable (`k := "a"; oc.Get(k); k = "b"; oc.Set(k, v)`); unrelated returned closures.
    - *False negatives:* `defer oc.Set(...)` before `oc.Get(...)`; loops where `Set` precedes `Get` lexically; struct literal keys with reordered/omitted fields; interface `MethodExpr` (`Store.Get(oc, "k")`) and post-declaration assignment (`var s Store; s = oc`).
  - **Suggested Fix:** Tighten CFG/branch/scope/defer handling or clearly document the lexical analyzer's bounds and fix the cleanest false positives (mutually exclusive branches, reassigned key vars, distinct local contexts).

- [x] **[M16] Pre-v1 Public API & Dependency Hygiene Decisions** — **2026-12-10:** Item 2 done without breaking callers (DefaultCSRFHeaders copied). Item 3 declined by the owner (Go 1.27 stays). Item 4 done (gqlfiber HTTPOption/SSEOption/WSOption). Item 5 done (WithConcurrentResolvers; the old name removed, not aliased). Item 1, the module split, waits for publication per docs/module-layout.md.
  - **Files:** `go.mod`, `context.go:416`, `internal/httpreq/httpreq.go:48`, `transport/gqlhttp/handler.go:32`, `transport/gqlsse/handler.go:38`, `transport/gqlfiber/gqlfiber.go:48`
  - **Items to decide/address before tagging v1.0:**
    1. Execute the planned module split (`docs/module-layout.md`): root `go.mod` currently pulls **62 modules** (`fiber/v3`, `echo/v5`, `otel/sdk`, `x/tools`, `yaml.v3`). Note that `codegen/scaffold_imports.go:14` and `codegen/wire_deps.go:16` also import `x/tools/go/ast/astutil` (not only `autobind.go`).
    2. Protect `DefaultCSRFHeaders`: either clone on `New` / make unexported or provide a helper, so mutating a global slice cannot weaken CSRF across handlers.
    3. Re-evaluate `go 1.27` minimum: `Selection.Collect[T]` (`context.go:416`) is the sole Go 1.27 generic method in production code; replacing it with a function or confirming Go 1.27 is intentional simplifies adoption.
    4. Consider splitting `gqlfiber.Option` per transport (`HTTPOption`, `SSEOption`, `WSOption`) to match `gqlhttp`/`gqlsse`/`gqlws`/`gqlecho`, or rejecting mismatched options.
    5. Clarify/rename or bound `WithMaxConcurrency` (`exec.go:90`) so callers do not expect it to block goroutine creation.

---

## P2 — Low-Severity & Polish Checklist

- [x] **[L1]** Cache omitted ("not found") keys in `loader/loader.go:518-526` (`batch.run`) and remove the redundant `s.cached` map (`lines 355-356,400-405`). — **2026-12-10:** Fixed: misses cached, s.cached removed.
- [x] **[L2]** Handle `(nil, nil)` return from `Subscribe`/`SubscribeArgs` opener in `subscription.go:71-86` (return clean close or error instead of hanging forever on a nil channel). — **2026-12-10:** Fixed: nil channel refused. (It closed on cancel, so it did not hang forever.)
- [x] **[L3]** Recompute or invalidate `oc.costOK` in `limits.go:359-366` / `exec.go:550-552` if an `OperationInterceptor` or `SubscriptionInterceptor` replaces `oc.Variables`. — **2026-12-10:** Fixed for operation and subscription interceptors.
- [x] **[L4]** Guard against a custom `ErrorPresenter` returning `nil` on engine-level errors (`finishData` `CodeResponseTooLarge`, `recordCancellation`) in `exec.go:722-729,889-893` so responses never emit `{"data": null}` with empty `errors`. — **2026-12-10:** Fixed for engine errors. A timeout reported through a field's own error is still droppable, as documented.
- [x] **[L5]** Clamp `asCostInt` (`limits.go:564-567`) to `[math.MinInt, math.MaxInt]` to prevent 32-bit truncation on `GOARCH=386`/`arm`. — **2026-12-10:** Fixed: clampCostInt.
- [x] **[L6]** Bound `describeJSON` (`coerce.go:314-324`) without marshaling multi-megabyte invalid values whole and without slicing `b[:limit]` mid-UTF-8 rune. — **2026-12-10:** Fixed: rune-boundary cut.
- [~] **[L7]** Check `if total > budget` inside the unknown-fragment branch (`i < 0`) of `document_limits.go:145-152`. — **2026-12-10:** Refuted: the caller re-checks the budget, and the extra work is linear.
- [x] **[L8]** `internal/gqlwsproto/conn.go`: check `draining`/`Closing` before `ResolvePersisted` (`line 433`), validate `SubscribePayload.Variables` with `IsJSONObject` and reject `null` payload (`line 411`), propagate `persistedResult` write error (`line 435`), and call `c.forget` (or check `draining` before `holds`) so reusing a cancelled subscription ID during drain does not `4409`-abort in-flight queries (`lines 420,571`). — **2026-12-10:** payload:null fixed. Other sub-points refuted (variables already validated; 4409 is protocol-correct).
- [x] **[L9]** `ext/apq` & `ext/trusted`: return `CodeNotInList` (not `CodeNotFound` 200 retry handshake) when a `TrustedStore` misses a hash (`ext/apq/apq.go:124-131`); accept `int(1)` alongside `float64(1)` for `version` (`line 107`); reject empty `id`/`body` entries in `trusted.LoadManifest` (`ext/trusted/trusted.go:87-99`); check `u.Host != ""` in `transport/gqlfiber/ws.go:298`. — **2026-12-10:** Unknown trusted id is now NOT_IN_LIST; empty manifest entries refused. int(1) refuted (always float64 from JSON). u.Host [~] declined: deliberate mirror of coder/websocket.
- [x] **[L10]** Document or align `WithMaxBodyBytes(0)` (rejects all non-empty bodies vs `0 = unlimited` everywhere else; `internal/httpreq/source.go:59-68`, `transport/gqlfiber/source.go:65-71`) and deduplicate overlapping `SDLFS` glob matches in `source.go:58-72` (matching `fed.SubgraphFS`). — **2026-12-10:** WithMaxBodyBytes(0) documented; SDLFS deduplicates matches.
- [x] **[L11]** Minor codegen/CLI/style nits: fix `tags.go:53-68` suppressing `JSONTags` on output fields carrying `@goTag(key:"json")`; stop double-printing flag parse errors in `cmd/gqlc/main.go:251,308`; move `internal/*` imports out of the stdlib import block in `schema.go:3-13` and `fed/fed.go:3-18`; align `examples/backoffice/go.mod:3` (`go 1.27.0` → `go 1.27`); group third-party vs stdlib imports by first path element in `codegen/emit_imports.go:31`. — **2026-12-10:** Tags, double-print, import grouping (emit_imports, schema.go, fed/fed.go) fixed. backoffice `go 1.27.0` left: it is what the toolchain writes.

---

## P3 — Documentation Drift Checklist

- [x] **[D1]** `doc.go:20-22` & `CLAUDE.md:119`: update "under a bounded semaphore" to match `exec.go:83-85` and `exec_object.go:649-655` (slot budget is non-blocking; goroutines are unbounded).
- [x] **[D2]** `docs/operations.md:320-322`: remove the contradiction claiming `WithMaxConcurrency` caps fan-out when `--cpus` is capped (directly contradicts `lines 174-179`).
- [x] **[D3]** `README.md:20-21` & `docs/benchmarks.md:177-178`: update stale "44 MB" codegen RSS claim to match the post-`AutoBind` measurement (`82 MB` flat / `72 MB` split). — **2026-12-10:** Also docs/workflow.md.
- [x] **[D4]** `docs/module-layout.md:19,75,119-130`: update module count (`35` → `62`) and note that `x/tools/go/ast/astutil` is also imported in `codegen/scaffold_imports.go:14` and `codegen/wire_deps.go:16`. — **2026-12-10:** Added as a new row: the table is historical.
- [x] **[D5]** `docs/root-package.md:3,20-21` & `docs/README.md:43`: update file/line counts (`32 files, ~9.5k lines` → `36 non-test files, ~14.7k lines`).
- [x] **[D6]** `docs/spec-conformance.md:10-12`: update `gqlparser/v2` reference (`v2.5.59` → `v2.5.64`) and re-verify whether any of the 4 parser gaps changed. — **2026-12-10:** Open: needs the four parser gaps re-tested against v2.5.64 before the version is bumped. — **2026-12-10:** Re-tested on v2.5.64: gaps 2-4 closed upstream, gap 1 (lone surrogate) open; TestSpecGap1-4 pin each. The engine half of gap 4 (directive deprecation in introspection) fixed.
- [x] **[D7]** `docs/production-readiness.md:17,97-99` & `.claude/rules/plan.md:297`: remove stale claim that `MaxIntrospectionDepth` is replaced in-repo (removed in `introspection.go:49`) and update `velox v0.3.0` (`examples/backoffice/go.mod` uses `v1.0.0-rc.1`).
- [x] **[D8]** `CLAUDE.md:81,151,187-188`: update "Not measured" items (Linux latency percentiles and cgroup memory limit are now in `docs/operations.md:258-352`), update "three modules" skipped by `go test ./...` to four, and correct `reflect.TypeFor` attribution (Go 1.22, not Go 1.27). — **2026-12-10:** "three modules" kept: it is a historical instance.
- [x] **[D9]** `docs/api-stability.md:12`: update `466 exported declarations` to `478`.
- [x] **[D10]** `docs/README.md:15` & `docs/operations.md:343-346`: update "seven examples" to nine (`examples/README.md`), and reconcile line 343 ("Everything in `docs/performance.md` was measured on Windows") with line 346 (Linux latency percentiles).
- [x] **[D11]** `request.go:88-90` & `errors.go:150-151`: update godocs that still say a serialization failure leaves an empty HTTP body (transports now write `httpreq.FallbackBody`).

---

## Generated Code Design Audit & Action Items (Score: 86 / 100, Grade: A-)

| Dimension | Score | Notes |
|---|---:|---|
| Readability & Idiomatic Go | 9.5 / 10 | Plain typed calls (`graphql.Object`, `Field`, `Resolve`); zero generated state-machine blobs |
| Build-Graph & Incremental Compile Isolation | 9.2 / 10 | Narrow per-group packages + `Wire` dependency slicing minimize rebuild blast radius |
| Regeneration Safety & Hygiene | 9.0 / 10 | Header-checked overwrites/pruning, atomic replace, `ValidateSchema`, `CheckOptions` |
| Compile-Time Generic Efficiency | 7.8 / 10 | Redundant `graphql.Args[T]()` calls and per-field `(P, R)` generic fan-out inflate compile CPU & binary size |
| Naming, Docs & Model Ergonomics | 7.5 / 10 | Snake-case/initialism naming bugs, dropped SDL descriptions on models/args, sparse enum helpers |

> **Note:** Correctness bugs already tracked in P0 (`H6` `manifestFieldCall` dropping `Convert`, `H7` zero-`@key` federation unused imports, `H8` `vendor`/`testdata`/Windows reserved group names, `H9` Go keyword collisions in `wire.go`/scaffold) also apply to `codegen/` and are not duplicated below.

- [x] **[G1] Stop emitting redundant `graphql.Args[T]()` calls in `bindArgs`** — **2026-12-10:** Done: 7.2% less instantiated code in a backoffice group, compile CPU -6.6% (p=0.000, n=30); TestBindingCodeSize bound tightened.
  - **Files:** `codegen/emit_bindings.go:156-166`, `object.go:173-174` (observed in `examples/blog/graph/generated.go:134-141`, `examples/backoffice/graph/order/generated.go:144-150`, `compare/graphqlgo/gen/entity000/generated.go:141-146`)
  - **Details:** The runtime engine already derives argument decoders automatically from `ResolveArgs`, `FieldArgs`, and `SubscribeArgs`. Emitting `graphql.Args[XArgs]()` for every parameterized field creates redundant generic instantiations across every package, exacerbating the 214s large-schema compile CPU cost documented in `docs/large-schemas.md:50-56`.
  - **Suggested Fix:** Omit `bindArgs` emission whenever the argument struct has no explicit custom options.

- [x] **[G2] Fix unidiomatic snake_case and initialism naming in generated Go identifiers** — **2026-12-10:** Done with the owner's approval: staticcheck initialisms, split on _ and camel case, plurals (IDs); collisions are still a generation error.
  - **Files:** `codegen/ident.go:75-105`, `codegen/emit_model.go:24`, `codegen/emit_bindings.go:53` (observed in `compare/graphqlgo/gen/model/entity000/models.go:16,37`)
  - **Details:** `goIdent` does not split `_` into CamelCase (`CREATED_AT` generates `Entity000OrderFieldCreated_at`) and only normalizes exact `"id"` or trailing `"Id"` (missing leading/mid-word initialisms such as `idIn` -> `IdIn` instead of `IDIn`, `url`, `httpUrl`, `userIds`).
  - **Suggested Fix:** Tokenize identifiers on `_` and camelCase boundaries, normalize Go initialisms (`ID`, `URL`, `HTTP`, `UUID`, `JSON`, etc.) per token, and keep the existing collision checks intact.

- [~] **[G3] Reduce per-field `(P, R)` generic instantiation fan-out in generated bindings** — **2026-12-10:** Declined for now: G1 and the earlier non-generic extraction took the cheap part; the rest is an API redesign.
  - **Files:** `object.go:186-222`, `codegen/emit_bindings.go`, `docs/large-schemas.md:50-56`
  - **Details:** Every field currently instantiates `Field[P, R]`, `newFieldSpec[P, R]`, and `parentGetter[P]` per `(Parent, Return)` pair, contributing to 214s compile CPU and 198 MB binaries on 300-entity schemas.
  - **Suggested Fix:** Hoist `parentGetter[P]` onto `Object[P]` / a typed `ObjectBuilder[P]`, and consider single-type-parameter or offset/helper field constructors for plain scalar struct fields in generated bindings.

- [x] **[G4] Propagate SDL doc descriptions onto generated models, inputs, enums, and `*Args` structs** — **2026-12-10:** Done, through commentText (hostile descriptions tested).
  - **Files:** `codegen/emit_model.go`, `codegen/emit_group.go:10-32` (compare `Resolver` interface docs at `codegen/emit_group.go:61-67`)
  - **Details:** Currently only `Resolver` methods carry SDL doc comments, leaving generated structs, struct fields, enums, and `*Args` structs undocumented in `gopls` hover tooltips and `pkg.go.dev`.
  - **Suggested Fix:** Emit formatted Go doc comments from SDL type, field, input-field, enum/enum-value, and argument descriptions on generated model and args declarations.

- [x] **[G5] Have generated `Wire(...)` return a single `graphql.SchemaOption`** — **2026-12-10:** Done with the owner's approval: Wire returns one graphql.SchemaOption.
  - **Files:** `codegen/wire.go`, `examples/backoffice/graph/wire.go:27-37`
  - **Details:** `Wire(d ...)` currently returns `[]graphql.SchemaOption`, forcing callers to `append(graph.Wire(svcs), extraOpts...)` instead of passing it directly alongside scalar/schema options.
  - **Suggested Fix:** Emit `func Wire(d ...) graphql.SchemaOption` backed by `graphql.Options(...)` (or add a single-option wrapper) so callers can write `graph.NewSchema(entities, graph.Wire(svcs), ...)`.

- [x] **[G6] Fix federation-mode `NewSchema` godoc example mismatch** — **2026-12-10:** Fixed in the earlier pass (federated NewSchema example).
  - **Files:** `codegen/emit_schema.go`, `examples/backoffice/graph/schema.go:55-67`
  - **Details:** The generated comment example above `NewSchema(entities []fed.Entity, opts ...graphql.SchemaOption)` (`line 59`) omits the `entities` argument (`graph.NewSchema(user.Bindings(...), ...)`), which does not compile in federation mode.
  - **Suggested Fix:** Update the godoc snippet emitted in federation mode to include `entities`.

- [~] **[G7] Move `gqlc` persisted generator state out of verbose prose comments in `schema.go`** — **2026-12-10:** Declined: a separate state file has to be kept in sync; low value.
  - **Files:** `codegen/emit_schema.go`, `examples/backoffice/graph/schema.go:22-50`
  - **Details:** Storing the copied SDL manifest and previously reported custom scalars inside explanatory prose comments above `var sdl embed.FS` turns `schema.go` into hundreds of lines of comment noise on large schemas and couples state parsing to prose text.
  - **Suggested Fix:** Persist generator manifest/scalar tracking in a compact machine-readable directive comment or dedicated state file (e.g., `.gqlc-state`).

- [x] **[G8] Add ergonomic enum helpers and opt-in `UnimplementedResolver` stubs** — **2026-12-10:** String() and IsValid() on generated enums. UnimplementedResolver declined: it hides missing methods from the compiler.
  - **Files:** `codegen/emit_model.go`, `codegen/emit_group.go`
  - **Details:** Generated enum types lack `IsValid() bool` and `String() string` helpers, and large resolver groups have no opt-in `UnimplementedResolver` embedding stub (like gRPC servers) for partial test mocks.
  - **Suggested Fix:** Emit `IsValid() bool` and `String() string` on generated enum types, and provide an opt-in config flag to generate `UnimplementedResolver` stubs alongside `Resolver`.

---

## Strategic Improvement Roadmap (`90` -> `97+ / 100`)

Prioritized architectural, dependency, concurrency, DX, and adoption improvements beyond the bug fixes above:

- [ ] **[R1] Execute the multi-module split and decouple `x/tools` from `codegen`** *(Impact: Very High)* — **2026-12-10:** Already decided in docs/module-layout.md: split at publication.
  - **Files:** `go.mod`, `docs/module-layout.md`, `codegen/scaffold_imports.go:14`, `codegen/wire_deps.go:16`
  - **Details:** Root `go.mod` currently pulls 62 modules (`fiber/v3`, `echo/v5`, `otel/sdk`, `x/tools`, `yaml.v3`). Moving transports (`transport/gqlecho`, `transport/gqlfiber`), `ext/otel`, and `codegen`/`cmd/gqlc` into dedicated submodules keeps the root core engine at stdlib + `gqlparser/v2` only. Replacing the two `x/tools/go/ast/astutil` calls (`codegen/scaffold_imports.go:14`, `codegen/wire_deps.go:16`) with stdlib `go/ast` and isolating `x/tools/go/packages` behind an optional `codegen/autobind` package restores `gqlc`'s ~5 MB / 44 MB RSS footprint without `autobind`.

- [~] **[R2] Relax the `go 1.27` toolchain floor to `go 1.26` (or `go 1.25`)** *(Impact: Very High)* — **2026-12-10:** Declined by the owner: Go 1.27 stays the floor (generic methods; Selection.Collect[T] stays).
  - **Files:** `go.mod`, `context.go:416` (`Selection.Collect[T]`)
  - **Details:** `Selection.Collect[T]` (`context.go:416`) is the sole generic method requiring Go 1.27 in production code. Converting it to a free function `graphql.CollectFields[T](sel, fn)` (and optionally swapping `errors.AsType` with a small helper for Go 1.25) dramatically broadens real-world Go version compatibility.

- [~] **[R3] Clarify `WithMaxConcurrency` semantics and add bounded wave fan-out for concurrent lists** *(Impact: High)* — **2026-12-10:** Declined as proposed: a blocking bound stalls DataLoader waves and chunking splits batches. H2 now stops a list at the response limit. Renaming WithMaxConcurrency is breaking and awaits the owner.
  - **Files:** `exec.go:83-90`, `exec_object.go:649-655,762-894`, `stats.go:53-54`
  - **Details:** `WithMaxConcurrency` is currently a non-blocking telemetry budget while `writeListConcurrent*` spawns `len(elems)` goroutines and pooled `jsonw.Writer`s up front. Rename the telemetry hook (or make `WithMaxConcurrency` enforce a real bound) and add chunked wave fan-out (e.g., `WithListBatchSize(n)`) so DataLoader batching still works per wave while capping peak goroutines/buffers and enabling mid-list `WithMaxResponseBytes` abort (`H2`).

- [~] **[R4] Ship a "Pit of Success" `ProductionDefaults` preset and safer `OperationContext` API** *(Impact: High)* — **2026-12-10:** Declined: limits are schema-specific (operations.md), so a preset would pick numbers for you; GetOrSet already exists and the loader already avoids building on a hit.
  - **Files:** `exec.go`, `context.go`, `errors.go`, `limits.go`
  - **Details:** (1) Provide a composable `graphql.ProductionDefaults(...)` option bundling `MaskingErrorPresenter`, introspection/suggestion disabling, and explicit depth/complexity/timeout limits. (2) Add `OperationContext.GetOrCreate(key any, init func() any) any` (lazy, zero-alloc on hit, concurrency-safe) and deprecate/remove raw `Set` before v1.0 so the cross-goroutine race class becomes unrepresentable by construction.

- [~] **[R5] Support optional zero-reflection compiled input decoders in `gqlc`** *(Impact: Medium-High)* — **2026-12-10:** Deferred until a profile shows input decoding matters.
  - **Files:** `codegen/`, `coerce.go` / input decoder path
  - **Details:** `graphql-go` is zero-reflection on outputs, while `Input[T]` / `Args[T]` still reflect once per field on decode. Having `gqlc` optionally emit explicit typed input decoders for generated structs removes reflection on hot mutation/filter paths too.

- [x] **[R6] Upgrade transport and testing ergonomics (`gqlfiber`, `gqltest`, dev playground)** *(Impact: Medium-High)* — **2026-12-10:** gqlfiber options split per transport, with a compile-fail test. A gqltest helper and dev GraphiQL handler were not built.
  - **Files:** `transport/gqlfiber/gqlfiber.go`, `transport/gqlhttp/`, `docs/tasks/testing-a-server.md`
  - **Details:** Split `gqlfiber.Option` into transport-specific options (`HTTPOption`, `SSEOption`, `WSOption`, matching `gqlhttp`/`gqlsse`/`gqlws`/`gqlecho`), ship a tiny stdlib-only `gqltest` test client helper (wrapping `Execute`, `defer resp.Release()`, variable encoding, and assertions), and consider a zero-dep opt-in dev GraphiQL handler.

- [x] **[R7] Federation v2.5+ directives, large-schema startup optimization, and first semver tag** *(Impact: Medium)* — **2026-12-10:** @cost and @listSize honoured under WithQueryCost (FieldWeight wins), read once at NewSchema, malformed arguments a build error; requireOneSlicingArgument validated not enforced; fed prelude does not declare them yet.
  - **Files:** `fed/`, `schema.go`, `docs/performance.md:361-390`
  - **Details:** Bridge Federation v2.5+ directives (`@authenticated`, `@requiresScopes`, `@cost`, `@listSize`) alongside query-less subgraphs and per-representation `_entities` error isolation (`H10`). Index `ast.Definition` field lookups once during `NewSchema` (eliminating `gqlparser`'s O(k^2) `FieldList.ForName` scan) and lazily build decoders for unused input types to reduce large-schema startup latency and RSS. Once `P0` fixes, `R1`, and `R2` land, tag `v0.1.0` / `v1.0.0-rc.1` to unlock ecosystem soak testing.
