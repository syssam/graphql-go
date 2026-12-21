---
paths:
  - "transport/**"
  - "internal/httpreq/**"
  - "internal/gqlwsproto/**"
  - "internal/jitter/**"
---

# Transports, drain and connection limits

**`gqlecho`, `gqlfiber` and `transport/equivalence` are modules of their own** (see
`docs/module-layout.md`), so Echo and Fiber stay out of the root's graph. The two transports
import `internal/httpreq`, `internal/gqlwsproto` and `internal/jitter` across the module
boundary, which Go allows by import path: a change to one of those packages is checked by the
gate in every module, not by `go test ./...` from the root. The cross-transport tests live in
`transport/equivalence/`, a test-only module, because they import both.

**Transports.** `transport/gqlhttp` is the GraphQL-over-HTTP handler; `transport/gqlsse`
streams over Server-Sent Events (distinct connections mode); `transport/gqlws` speaks
`graphql-transport-ws` over `coder/websocket`; `transport/gqlecho` and `transport/gqlfiber`
add Echo v5 and Fiber v3. All five serve every operation kind — a query or mutation is one
`next` then `complete` — so a client needs one endpoint. `internal/httpreq` expresses its
CSRF, body-limit and decoding rules over a `Source` accessor, and owns `Negotiate` (Accept
q-values, and with them the response `Content-Type` and whether a request error is 200 or
400), so `gqlhttp`, `gqlsse`, `gqlecho` and `gqlfiber` share one rule set and a request one
rejects as forgeable or oversized is rejected by all of them;
`transport/equivalence/equivalence_test.go` proves this by driving real requests through all six
HTTP-carrying handlers — both SSE handlers included, since `gqlfiber`'s is hand-written —
rather than by inspecting the code. The one documented exception: "mutations are not allowed
over GET" has two wordings, both in `httpreq` (`ErrMutationOverGET`, `NotQueryOverGET`): the SSE
family (`gqlsse`, `gqlecho.SSE`, `gqlfiber.SSE`) and the plain-HTTP family word it differently,
as they do the unacceptable-`Accept` message — a real split along transport kind, not
drift to fix. A row that splits still asserts every handler on both sides of it.
**"No mutation over GET" is held twice, and each half has its own row in `TestEquivalence`.**
The transport refuses on the text it received, before anything runs. That text is not always
what runs: a `RequestInterceptor` may replace `req.Query` (its doc offers it for persisted-query
lookups), and a stored mutation reached through `?query={hello}&extensions={"docId":...}`
executed on all six handlers. So every GET is also marked `Request.QueryOnly`, by
`httpreq.ParseGET`, and the executor
refuses a non-query in `execute`, after the request interceptors, with an unpresented error
coded `QUERY_ONLY` that `httpreq.QueryOnlyRefused` finds and the transport answers with the
same 405. The code is `graphql.CodeQueryOnly`
(`TestQueryOnlyRefusedRecognisesTheExecutorsRefusal` runs the executor rather than build the refusal by hand).
Removing the transport half leaves the status at 405 and lets every request interceptor see the
GET first ("refused before any interceptor runs" counts them); removing the executor half runs
the mutation. An interceptor that hands `next` a `Request` of its own need not copy the field: `Execute`
carries it in the context it gives the chain.

**`httpreq.Decode` skips leading JSON whitespace itself**: `gqlhttp` and `gqlfiber` trimmed
before calling it (they look for a batch `[` first) and the SSE handlers did not, so
`" {...}"` was 200 over HTTP and 400 over SSE (`TestEquivalence/leading whitespace`).

**A client that names neither JSON type gets `application/json`.** An empty `Accept` and a
wildcard both answer `MediaTypeJSON`, and with it the 200 that media type carries for a
request error: the client never opted into `application/graphql-response+json`, so it should
not be handed the status that goes with it. The specification's audit suite requires both
rows ("SHOULD accept */* and use application/json for the content-type", "SHOULD assume
application/json content-type when accept is missing") and graphql-http, graphql-yoga and
Apollo Server all answer `application/json` to a wildcard. An explicit type still outranks a
wildcard in either order. A `q` outside RFC 9110's qvalue grammar (`q=O`, `q=2`, `q=1e0`)
makes that range not acceptable, as `q=0` does; it used to count as `q=1`, promoting what
was probably a typo for a refusal to first choice. `internal/httpreq.TestNegotiate` is the whole table, which
`Negotiate` had no direct test for until this changed. **`gqlhttp` takes 61 of 61 on that
audit** with CSRF prevention off, 58 with it on, where the three are `MAY` rows sending a GET
with no preflight header. See `testdata/httpaudit/`.

**A missing `query` member is 400 whatever was negotiated**, because a body that carried no
query never became an operation -- it is a malformed request, not a GraphQL request error, and
only the latter follows the media type. `execute` returns that as a second result rather than
letting the status rule see it. With persisted queries on the check happens after APQ
resolution, and until this was fixed it went through the media-type rule there: an
`application/json` client got 200 for a request `httpreq` answers 400 when APQ is off, so the
same request had two answers depending on an unrelated option.

**A response that fails to serialize still gets a body.** The status header is already on the
wire when `WriteTo` fails -- the only thing that can fail is an extension value
`encoding/json` will not take -- so the status cannot be corrected, but an empty 200 is
indistinguishable from success to any client and the operator sees only a warning.
`httpreq.WriteBody` counts what was written and the handler appends
`{"errors":[{"message":"internal system error"}]}` **only when nothing was**, which is what
keeps a failure *after* bytes went out -- a client disconnecting mid-write -- from corrupting a
partly-written response. It is safe because `Response.WriteTo` composes the whole envelope
before writing any of it. Both SSE handlers do the same through `writePayload`, for a
pre-stream request error (their `writeResponse`) and for a `next` event, which used to go
out as `data: ` with nothing after it and end the stream without `complete`. **WebSocket was
the handler left out**: `gqlwsproto.writeNext` returned the serialization error, its callers
read it as a failed write and retired the operation, and the client got no `next`, no `error`,
no `complete` and the server no log line. It sends the fallback as the `next` now, so a query
still completes and a subscription goes on to its next event (`serialize_test.go`).

Losing the envelope is the reference behaviour, not a shortcoming: graphql-js, run for
comparison, is `JSON.stringify` semantics -- a function or `undefined` is silently dropped, a
BigInt or a cycle throws and the whole response is lost. Go has no drop tier, so every one of
those is an error here. Answering with *nothing at all* is the part that had no precedent.

**`DefaultCSRFHeaders` is an interop surface, and its bar is one property.** A header belongs
on it when a browser cannot put it on a cross-origin request without a preflight -- that is,
when it is outside the CORS safelist (`Accept`, `Accept-Language`, `Content-Language`,
`Content-Type`, `Range`). Every name that clears that bar costs nothing and admits a client
that would otherwise see a 403 it has no way to distinguish from the server being down. The
list carried the specification's `GraphQL-Require-Preflight` and the pre-CORS
`X-Requested-With` but not Apollo Server's `Apollo-Require-Preflight`, which is the one Apollo
Client sends -- so the most widely deployed GraphQL client was refused from a GET, the request
shape automatic persisted queries are built on. `WithCSRFPrevention`'s variadic headers
*replace* the list rather than extend it, so narrowing it is deliberate.
`TestEquivalence/every default CSRF header is accepted` drives every name in the list through
every handler, so adding one without wiring it fails rather than being assumed.
**`Forgeable` has a table of its own** (`internal/httpreq/forgeable_test.go`): a POST of any
simple type is refused again by `RequireJSONBody`, so dropping `multipart/form-data` from the
rule changed no handler's answer and no test noticed. **A `Content-Type` sent twice is forgeable,
and never JSON**: net/http reads the first and fasthttp keeps the last, so `text/plain` beside
`application/json` ran a mutation on three handlers and was refused by the other three.
`Source.Repeated` asks the request as it arrived; on Fiber that is a scan of the raw headers.
Since fasthttp v1.80 two *different* Content-Types never reach a Fiber handler: fasthttp answers
400 itself while parsing, which the handler cannot change, so that row of `TestEquivalence` accepts
fasthttp's 400 for the two `gqlfiber` handlers. The same type twice still reaches them and is
refused like everywhere else, which is what keeps `Repeated` tested.

**The APQ path nothing drove was a miss over GET.** Every APQ test registered the query first,
so `writeGraphQLError` -- the only caller of which is the persisted-query miss on the GET
branch -- was at 0% in `gqlhttp` and `gqlfiber` both. It is the *first* request an Apollo
client ever sends.

**A persisted query is resolved once per request.** The GET branch resolves before the
mutation-over-GET check, so it passes `resolved` to `execute` in `gqlhttp` and `gqlfiber`.
Resolving twice was harmless for APQ, which re-verified the hash of the text it had just
loaded, and fatal for a safelist, which refuses any request carrying text: every registered
id over GET, the CDN-cacheable shape a safelist is for, came back `PersistedQueryNotInList`.
Every safelist test sent text or used POST ("safelisted id over GET executes").

**An APQ retry handshake is 200 under every media type** (`apq.IsRetryHandshake`, consulted at
all four status decisions in `gqlhttp` and `gqlfiber`). This used to follow the media type like
any other request error -- 200 for `application/json`, 400 for
`application/graphql-response+json` "because that is what the specification says" -- and a
differential against Apollo Server 5.5.1 showed both halves of that reasoning were wrong.
Automatic persisted queries are not in the specification at all; they are Apollo's protocol,
and Apollo answers `PersistedQueryNotFound` with 200 whatever was negotiated. Apollo Client
sends `Accept: application/graphql-response+json`, and `*/*` and a missing `Accept` reach the
same branch here, so the 400 was what real clients got on every cold cache -- the exact failure
the `application/json` case was written to avoid. `CodeNotInList` is excluded: a safelist
refusal is a rejection, and retrying with the text is what it forbids. Both codes and the
safelist case are asserted across the HTTP family. The SSE family follows the same split: it
answers before the stream as `application/graphql-response+json`, so a refusal is 400 like
every other request error there (it was 200, whatever `apq.Resolve` returned) and the retry
handshake stays 200.

An unknown *hash* against a `TrustedStore` answers `PersistedQueryNotInList` too
(`TestUnknownIDIsNotInList`): it was `PersistedQueryNotFound`, which invited a retry with the
text that the safelist then refused. The safelist row still sends query text, the freeform case.

`gqlecho` is `net/http` underneath, so it delegates to `gqlhttp`/`gqlsse`/`gqlws` rather than
reimplementing them; its only addition over `echo.WrapHandler` is raising an
`*echo.HTTPError` for **every error status but 400** (`reportable`) so Echo's error handler
and middleware see it; the body is already written and stays the GraphQL envelope. It was an
allow-list of 403/405/406/415, which let 413, a drain's 503 and `gqlsse`'s 500 pass as
successes. 400 stays unraised because it is the status of a GraphQL request error (validation
under `application/graphql-response+json`, every request error on SSE) -- a response the
client asked for -- and the recorder sees only the status, so a malformed body's 400 cannot be
told apart from it. `gqlfiber` is fasthttp-native instead: parsing
goes through `httpreq`'s fasthttp `Source`, writing goes straight into the fasthttp response
buffer via `Response.WriteTo`, and no `net/http` value exists anywhere on the path. Fiber's
own `Ctx` can never be cancelled — `Done()` is always nil, and `Context()` is
`context.Background()` unless middleware set one — so every `gqlfiber` handler derives its
own cancellable context; without it, `Executor.Subscribe`'s teardown has nothing to unwind
through. **That derived context cancels on handler return, not on client disconnect**: fine
for unary requests, but the SSE handler parks inside `SendStreamWriter` for the whole stream,
so a failed `w.Flush()` — fasthttp's only disconnect signal — is what drives the cancel.
Getting this backwards produces a leak test that cannot fail, which this branch's own plan
did once, caught in review before it reached a commit. Two related, deliberate limits: `gqlfiber`'s WebSocket sets no read deadline (the
only candidate interval is `PingInterval`, and the protocol tracks no pongs, so a derived
deadline would drop slow-but-live clients), and `WithKeepAlive(0)` on its SSE leaves an idle
subscription with no write that can fail, so it is held open until its source ends (or `WithMaxStreamAge` ends it) — the
handler warns at construction rather than reinterpreting the option's meaning. Its WebSocket
layer (`gofiber/contrib/v3/websocket`, over `fasthttp/websocket`) has no origin-check hook of
its own, so `transport/gqlfiber/ws.go` hand-rolls one mirroring `coder/websocket`'s semantics
branch for branch — keep it a mirror; divergence there is a security divergence.
`transport/equivalence/origin_test.go` asks every row of one table of both drivers; before it only the copy
had a test, and `gqlws` with the check off by default passed its own suite, `gqlmux`'s and
`gqlecho`'s.

**`gqlfiber` has one option type per constructor** (`HTTPOption`, `SSEOption`, `WSOption`), each
closed by one unexported method, so an option a handler would ignore does not compile there, as
with `gqlhttp`/`gqlsse`/`gqlws`. Which transports an option claims is decided by what each
handler reads from `config`: `RequestOption` (`New`+`SSE`: `WithMaxBodyBytes`,
`WithCSRFPrevention`), `StreamOption` (`SSE`+`WS`: `WithWriteTimeout`, `WithDrain` — the plain
handler reads neither), `CommonOption` (all three: `WithPersistedQueries`, `WithLogger`); the
rest return the one interface they apply to. A new option or a new `config` read must keep
that mapping true. The compiler refusing a mismatch is only observable from outside the
package, so `option_compile_test.go` builds a consumer module in a temp dir (with a control
package passing every option to every transport it claims, so a broken module setup cannot
pass for a type error) and uses `go build -gcflags=-e`, since `go vet` stops at the first error.

**Long-lived connections are drained by `transport/drain`, not by the servers.** `net/http`'s
`Shutdown` says so in as many words ("does not attempt to close nor wait for hijacked
connections such as WebSockets"), and an SSE stream is an active request that never ends, so
`Shutdown` waited out its whole deadline and the process then cut the stream. One `drain.Drain`
is handed to `gqlws`/`gqlsse`/`gqlfiber` through `WithDrain` (a shared object rather than a
method, because `gqlfiber` and `gqlecho` return handler functions) and shut down *alongside* the
server, never before or after: `srv.Shutdown` waits for SSE handlers that only the drain ends.
On `Closing`, a WebSocket (`internal/gqlwsproto`, both drivers) refuses new operations with an
`error`, cancels subscriptions without `complete`, lets queries and mutations finish so their
clients learn the result, and closes 1001; an SSE subscription stream returns without a
`complete` event. Omitting `complete` is the point — it would tell graphql-ws and graphql-sse
clients the subscription ended for good instead of reconnecting. New WebSocket connections and
new SSE subscriptions get 503. Past its deadline `Shutdown` cancels every entered context and returns without waiting; the wait
goroutine outlives that return until handlers call `leave`. **`gqlwsproto.watch` closes the
socket itself** when its parent context is cancelled, including mid-drain while an operation
ignores cancellation: `gqlfiber`'s `Read` ignores its context, so closing the socket is the only
thing that ends it, and the first version of the drain waited on the operations with nothing
watching the parent and never closed at all. **`gqlwsproto` reads under
`context.WithoutCancel`**: coder/websocket closes a connection with no frame the moment a read's
context is cancelled, so on `gqlws` a drain giving up produced EOF instead of 1001 — caught only by
a transport-level test, since the protocol's fake socket cannot close anything. A read now ends
only when the socket closes, so every path that ends a connection must close it. **A cancelled
connection context — the one `OnConnect` returned, say on token expiry — closes the socket with
1001 through a `context.AfterFunc`** registered after the ack and unregistered first in `serve`'s
defer (so Serve's own cancel on a normal exit sends nothing); both drivers need it now that
neither read is cancellable, and `gqlfiber` never had it. `Serve` releases `watch` from a defer,
so a panicking `OnConnect` does not leave it parked. Two drain divergences are deliberate and
known: `gqlws` checks the drain before anything else, so a non-upgrade GET while draining gets
503 where `gqlfiber` answers 426, then 403 (origin), then 503; and drain refusals are not in
`transport/equivalence/equivalence_test.go`. Two guards in `gqlwsproto` have no deterministic
test and say so beside them (`closed(cfg.Closing)` in `subscribe`, and `Serve` waiting for
`watch`); a reviewer's 50-run break of each failed 0 and 3 times. `gqlhttp` needs nothing. `Serve` also waits for the ping goroutine
(`c.pinged`, after `cancelAll`), which it did not: it returned with a ping inside
`Socket.Write` and the driver closed the descriptor under it (`TestServeWaitsForAPingInFlight`).

**Connection age and idle limits mirror grpc's `keepalive.ServerParameters`**, all off by
default. On a WebSocket (`WithMaxConnectionAge(age, grace)`, `WithMaxConnectionIdle` on `gqlws`
and `gqlfiber`, both driving `gqlwsproto.Config`) age is counted from `Serve` starting and spread
±10% by `internal/jitter.Spread`, so connections opened together do not reconnect together; it
runs the shutdown drain for that one connection (refusal message "The connection has reached its
maximum age.", subscriptions end without `complete`, queries finish, 1001), and a positive grace
closes 1001 anyway once it passes. `Spread` clamps at `MaxInt64`: the first version wrapped
negative for huge ages, so setting an age of "never" drained every connection at once. Idle means
no operation in flight — subscriptions count, pings and a `complete` for an unknown id do not — and
closes 1000, since nothing was lost. A rotation is not free for a busy client: an operation sent
while the age drain waits for a long query gets a terminal `error`, which graphql-ws does not
retry, and that happens every age period, not only at shutdown. **The idle timer's `Stop` in `subscribe` and `closeIfIdle`'s
re-check under `mu` are deliberately redundant**: breaking either alone leaves every test green,
and only breaking both fails, the same shape as `cancelAll`. `closeIfIdle` also refuses to close
before `idleDeadline`, for a timer that fired just as a fast query started and finished; no test
forces that, and none covers `serve`'s defer stopping the timer. SSE has only
`WithMaxStreamAge` (`gqlsse`, `gqlfiber`): a stream is one subscription, never idle while open,
and ends without `complete` so the client reconnects. The protocol-level tests run in
`testing/synctest`, hours of fake time exact and instant; the transport tests use real 100 ms
limits with deadlines, since sockets cannot run in a bubble.

**`fakeSocket` cannot fail a write**, so for a long time nothing in `gqlwsproto` reached any
write-failure branch; `failWriteSocket` (`writefail_test.go`) fails exactly one write and then
behaves, which is what lets a test see what the connection does after losing a message rather
than after losing all of them. The guard worth knowing about is `c.stop(id)` in `run`'s
write-failure branch, and **it is not what releases the source** — subscribe launches the pump
as `go func() { defer cancel(); c.run(...) }()`, so the source is freed however `run` returns.
What only `stop` does is delete the entry from `c.subs`, and while that entry is there the
connection believes an operation is in flight: it never goes idle, the id cannot be reused,
and the slot stays counted against `MaxSubs`. Removing it leaves every other test in this
package green and fails only `TestCancelledConnectContextCloses` in `transport/gqlws`, which
is about a different guard entirely. `TestWriteFailureRetiresTheSubscription` holds it
directly, using idle under `synctest` as the observable because polling for a `MaxSubs`
refusal races the pump and reads whichever answer arrives first.

**An operation is tracked by identity, not by its id** (`operation` in `gqlwsproto`). The
protocol lets a client reuse an id the moment it has completed it, while the goroutine serving
the first use is still running. `c.subs` was keyed by the bare id and `forget` deleted by it,
so a completed query answered into the subscription that had reused its id, and a completed
operation's terminal error deleted that subscription's entry: it kept running where `complete`
could not reach it and `MaxSubs` did not count it (40 live on a cap of 2). `forget` and
`finish` now compare the operation, and `runOnce` sends nothing once its context is cancelled
(`reuse_test.go`, under `synctest`).

**`MaxSubs` is a count of ids and a count of running operations, and they are different
counts.** `len(c.subs)` bounds what a client holds; a `complete` gives the id back at once,
while the operation it named runs until its resolvers return, so alternating subscribe and
complete ran ten of ten at a time on a cap of 2. Each operation now takes one of `MaxSubs` slots
(`conn.slots`) before it runs and gives it back when its goroutine leaves. A subscribe that
finds every slot held by operations already completed is **accepted and waits** rather than
refused: refusing would break "complete, then subscribe again under the same id" whenever the
first goroutine had not left yet (`slots_test.go`). **A duplicate id is refused before the
persisted-query hook runs**: a miss is answered `next` and `complete`, which under a live id
told the client its subscription had ended while the server kept sending its events.

**A response with errors and no data is 400 unless it is the server's failure**
(`httpreq.ErrorStatus`, at every status decision in all six handlers). A panic or an unreachable
policy backend leaves no data either, carries `INTERNAL_SERVER_ERROR`, and is 500: answered 400 it
never reached 5xx alerting and told a client not to retry. `application/json` is still 200.

**The SSE write deadline is taken off after each flushed write.** Left set it is a deadline on
the stream: HTTP/2 resets a stream whose write deadline passes whether or not anything is being
written, so a subscription quiet for longer than the timeout was reset, and on HTTP/1.1 the chunk
that ends the response failed (`deadline_test.go`, both protocols). On Fiber the deadline lives on
the connection and fasthttp does not reset it between responses, so a stream's connection is
closed after it (`SetConnectionClose`) and its tail is bounded by one last deadline.

**`gqlsse` sets a write deadline before every event** (`WithWriteTimeout`, 10 s, through
`http.ResponseController`), **a query's or mutation's single result included**: `single` wrote
with none, on both SSE handlers, so a client that asked for 32 MB and read nothing held the
handler and the buffer (`transport/equivalence/sse_stall_test.go`, four handlers). Payloads go out in
32 KiB pieces with the deadline set again before each (`httpreq.TimedWriter`, shared with
`gqlfiber`; one deadline per event and one more per further piece, not one per write), because one deadline over
a whole result bounds its size by the client's bandwidth; the slow-reader test fails with the
piece made unbounded. `gqlfiber`'s single result goes through a stream writer for this, since a
buffered body is written by fasthttp after the handler has returned; with `WithWriteTimeout(0)`
there is no deadline to set and it is buffered, the same response under a `Content-Length`
instead of chunks (`TestSSEAnswersAQueryTheSameWithAndWithoutAWriteTimeout`). The deadline also replaces
`http.Server.WriteTimeout` on the stream, so the two can be set together
(`TestTheServersWriteTimeoutAndAStream`); with `WithWriteTimeout(0)` the server's ends it. A subscriber that stops reading parks the handler in a socket
write, where it sees neither `drain.Closing()` nor its context, and the stream outlived
`drain.Shutdown` and `http.Server.Shutdown` both (`stall_test.go`, a raw TCP client that reads
the status line and nothing else). `gqlfiber`'s SSE stalled the same way and is bounded the same
way, through the connection's own write deadline, since its writes go through fasthttp's pipe.

**An SSE payload is written through `httpreq.EventData`**, which turns a line break into a
further `data:` line. The engine writes compact JSON, but a custom scalar writes its own bytes
and one built on `json.Encoder` ends them with a newline, which ended the event half way through
the response on all three SSE handlers (`TestSSEFramesAPayloadThatContainsANewline`).
**`gqlfiber` reads the body as sent** (`BodyRaw`), like the net/http handlers: Fiber's `Body()`
decompresses, so a gzip body had two answers across transports, and a failed decode came back as
Fiber's error text standing in for the body (`TestARequestBodyIsNeverDecompressed`). Under
`fiber.Config{StreamRequestBody: true}` it reads `BodyStream` itself, capped at the smaller of
`WithMaxBodyBytes` and `BodyLimit`: `BodyRaw` wrote Fiber's own 413 past `BodyLimit` and returned
its error text as the body, answered 400 (`TestAStreamedBodyIsBoundedLikeABufferedOne`).

**`transport/gqlmux` is the three net/http handlers on one path** and adds no transport of its
own. It links all three: the quickstart went from 11.23 MB and 224 packages to 11.70 MB and 232
(`coder/websocket` and `gqlwsproto`) when it moved from `gqlhttp` plus `gqlsse` to it. Dispatch: a WebSocket upgrade goes to `gqlws`, a request that names `text/event-stream` and weighs
it above JSON goes to `gqlsse`, everything else to `gqlhttp`. `httpreq.PrefersEventStream`
reads JSON's weight through `weigh`, the function `Negotiate` uses, so the two cannot rank a
range differently: its first version counted only the two exact JSON types, and
`*/*, text/event-stream;q=0.1` -- a client that would rather have anything else -- was sent a
stream. At one weight the stream loses to a JSON type the client named and wins against a
wildcard, as a named type does in `Negotiate`. The reason it exists is the options
that must hold everywhere: `WithPersistedQueries` and `WithDrain` are given once, where three
constructors let a safelist be handed to two handlers and leave the third resolving nothing.
`WithHTTP`/`WithSSE`/`WithWS` pass an option to one handler and are applied after the shared
ones, whatever order they were written in -- each option writes to a shared or an own list in
`config`, where the first version inferred which it was from how many transports it touched
(`TestATransportsOwnOptionWinsInEitherOrder`, which fails with the two lists appended the other
way round). The safelist test asserts that a registered id
*resolves* on each transport: a refusal alone shows nothing, because `Enforce` on the executor
refuses everywhere on its own, and the test bites only on the first form (confirmed by removing
the WebSocket line).

**`TestEquivalence` asserts literal answers for the cases it lists; `agreement_test.go` asks
only that a family agrees with itself**, over forty request shapes it did not list, so a probe
needs no expected answer to be worth adding. It found one divergence -- a GET with invalid
percent-encoding was refused by net/http and passed to the parser by Fiber, fixed by reading
every parameter through `httpreq.QueryValue` -- and the batching handlers, written twice, are
compared the same way. Three things the handlers agreed on and were still wrong about are fixed
in `httpreq`, where they exist once: `Negotiate` keeps a type refused with `q=0` refused when a
wildcard follows; `AcceptsEventStream` reads the weight and lets the most specific range decide
(it used to be two verbatim copies that ignored `q`); and `WriteBatch` replaces an entry that
will not serialize with the fallback body instead of leaving the client `[{...},` under a 200.

**Smaller rules that exist once and are asserted across handlers.** Every HTTP-carrying handler
answers `Vary: Accept`, since Accept picks the media type, the status of a request error, and
behind `gqlmux` whether the URL streams; an Accept sent on several lines is read as one
list (`httpreq.Accept`, `gqlfiber`'s `accept`), as RFC 9110 5.3 says, where every handler read
the first line. A 405 for a non-query over GET carries `Allow: POST` -- POST alone, as
graphql-http answers it, since listing GET invites the same request again. A body member of the wrong JSON type is refused in the
request's words (`"query" must be a string, not a number.`), not encoding/json's, which name
the Go struct and type. `WithMaxBodyBytes(0)` refuses every non-empty body, and says so;
`WithReadLimit(0)` is no limit on both WebSocket drivers; coder/websocket
reads zero as "refuse every message", so `gqlws` passes it -1. **`Executor.Subscribe` returns
nothing but a `*SubscribeError`**: a `SubscriptionInterceptor`'s own error is presented by the
executor (`interceptorRefusal`) instead of reaching the transports raw, which sent its text past
a masking presenter on all five streaming handlers. The transports' branch for any other error
logs it and answers a fixed internal error; nothing reaches that branch through an `Executor`,
which is why it has no test.

**What `DecorateContext` adds for the handshake is taken off again by `ClearContext`.** Both
`RequestFrom` and `ConnFrom` are documented as available to a `ConnectFunc` and to nothing
later, but the idiomatic hook returns a context derived from the one it was given, which became
the parent of every operation: the upgrade request, or on Fiber a recycled connection, reached
every resolver (`TestTheUpgradeRequestDoesNotReachOperations`).

`internal/gqlwsproto` is `graphql-transport-ws` extracted so `gqlws` and `gqlfiber`'s
WebSocket layer both drive it. It locks around every write: `coder/websocket` serializes
writers itself, but `fasthttp/websocket` (a gorilla derivative) does not, and concurrent
subscriptions on one connection all write to the same socket. `Close` is deliberately outside
that lock and serializes itself instead — an interleaved close frame corrupts the stream.
Subscription release is double-secured on purpose: operation contexts derive from the
connection context (so `cancel()` alone frees every one) and `cancelAll` also cancels each
subscription explicitly. Either path alone suffices, so **a green test suite is not evidence
that either one is dead code** — breaking each half separately still passes every test; only
breaking both leaks. See the comment on `cancelAll` in `internal/gqlwsproto/conn.go`.

`transport/gqlws/load_test.go` opens 150 concurrent subscriptions and requires both the
source registrations and the goroutines back afterwards; it honours `-short`. **`GQLWS_LOAD_CONNS` raises the count** -- 150 is what the Windows development machine's
ephemeral ports allow, not a limit of the engine. Run at 1 000, 10 000 and 20 000 on Linux
(`--ulimit nofile=200000`): exactly one goroutine per subscription, every one returned to a
3-goroutine baseline, and 30-37 KB per connection for client and server together, flat across
the whole range. The leak threshold stays absolute (`baseline+10`) rather than scaling, so a
larger run is stricter per connection; the waits scale with the count, because 20 000 clients
take longer to register than 150 and a fixed deadline would report that as a leak.
`BenchmarkSubscriptionFanout` measures a broadcast reaching every subscriber by counting
receipts, because `publish` drops rather than blocks and timing it alone reports a fan-out
to 128 clients at 45ns each when the honest figure is 4us. **Releasing an operation is
doubly redundant** — the operation context derives from the connection context, and
`cancelAll` also calls each stored cancel — so breaking either leaves every test green and
only breaking both leaks. Do not read a green suite as evidence that one of them is dead.

In `gqlwsproto`, **writes use the connection context, never the operation's**: coder/websocket
tears down the whole connection when a write context is cancelled mid-frame, so writing a
`next` under the operation context would let one client's unsubscribe drop every other
subscription on that connection. The init timeout likewise closes the connection from a
timer rather than bounding the read, because a read aborted by its own context leaves no
way to send the 4408 close frame. **The ack and that timer decide under one lock
(`initDeadline`)** before the ack is written: the timer used to be stopped only by
`handshake`'s defer, so one firing while the ack write blocked closed an authenticated
connection 4408, and one firing during a slow `OnConnect` closed the socket and the handshake
acknowledged it anyway. `ack`'s `timer.Stop` is only cleanup -- the `acked` check in `fire` is
what answers, so breaking the Stop alone changes nothing observable.

**Why `gqlfiber` is native rather than `adaptor.HTTPHandler(gqlhttp...)`**, and it has nothing
to do with allocations (the cost comparison is in `docs/benchmarks.md`): `fasthttpadaptor`
hands the wrapped handler a `*fasthttp.RequestCtx` as its request context, and
`RequestCtx.Done()` is documented as the **server's** shutdown channel, not a per-request one —
so a `gqlhttp` handler reached through the adaptor never sees a client disconnect, and every
in-flight adapted request sees `ctx.Err() != nil` the moment shutdown begins.
`benchmarks/k6/` load tests the HTTP transports against `benchmarks/cmd/transportserver`; read
its README before quoting a number from it, because the timings it first recorded were single
samples and have been retracted.
