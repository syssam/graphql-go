package otel_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/syssam/graphql-go"
	gqlotel "github.com/syssam/graphql-go/ext/otel"
	"github.com/syssam/graphql-go/loader"
)

const sdl = `
type User { id: ID! name: String! boom: String! kaboom: String! }
type Query { me: User! }
type Subscription { ticks: Int! }
`

type user struct {
	ID   string
	Name string
}

type harness struct {
	spans   *tracetest.SpanRecorder
	metrics *sdkmetric.ManualReader
	exec    *graphql.Executor
	ticks   chan int
}

func newHarness(t *testing.T, opts ...gqlotel.Option) *harness {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	ticks := make(chan int)
	s := newSchema(t, ticks)

	opts = append([]gqlotel.Option{
		gqlotel.WithTracerProvider(tp),
		gqlotel.WithMeterProvider(mp),
	}, opts...)
	return &harness{
		spans:   sr,
		metrics: reader,
		exec:    graphql.NewExecutor(s, gqlotel.New(opts...)...),
		ticks:   ticks,
	}
}

func newSchema(t *testing.T, ticks chan int) *graphql.Schema {
	t.Helper()
	s, err := graphql.NewSchema(graphql.SDL(sdl),
		graphql.Object[user]("User",
			graphql.Field("id", func(u *user) string { return u.ID }),
			graphql.Field("name", func(u *user) string { return u.Name }),
			graphql.Resolve("boom", func(context.Context, *user) (string, error) {
				return "", errors.New("boom")
			}),
			graphql.Resolve("kaboom", func(context.Context, *user) (string, error) {
				panic("kaboom")
			}),
		),
		graphql.Query(
			graphql.Resolve("me", func(context.Context, graphql.Root) (*user, error) {
				return &user{ID: "1", Name: "Ada"}, nil
			}),
		),
		graphql.Subscription(
			graphql.Subscribe("ticks", func(context.Context) (<-chan int, error) { return ticks, nil }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *harness) run(t *testing.T, query, opName string) *graphql.Response {
	t.Helper()
	resp := h.exec.Execute(context.Background(), &graphql.Request{Query: query, OperationName: opName})
	t.Cleanup(resp.Release)
	return resp
}

func attrOf(t *testing.T, s sdktrace.ReadOnlySpan, key attribute.Key) attribute.Value {
	t.Helper()
	for _, kv := range s.Attributes() {
		if kv.Key == key {
			return kv.Value
		}
	}
	t.Fatalf("span %q has no attribute %s (has %v)", s.Name(), key, s.Attributes())
	return attribute.Value{}
}

// named returns the one span with this name, failing if there is not exactly
// one. Field spans make several, so tests that enable them look up by name.
func named(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	var found sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.Name() == name {
			if found != nil {
				t.Fatalf("more than one span named %q", name)
			}
			found = s
		}
	}
	if found == nil {
		var names []string
		for _, s := range spans {
			names = append(names, s.Name())
		}
		t.Fatalf("no span named %q, got %v", name, names)
	}
	return found
}

// TestQuerySpanIsNamedForTheOperation covers the reason the span is renamed
// rather than named up front: the name only exists after parsing, and a span
// called graphql.request tells an operator nothing.
func TestQuerySpanIsNamedForTheOperation(t *testing.T) {
	h := newHarness(t)
	h.run(t, `query UserPage { me { id name } }`, "")

	spans := h.spans.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "query UserPage" {
		t.Fatalf("span name = %q", s.Name())
	}
	if got := attrOf(t, s, gqlotel.AttrOperationType).AsString(); got != "query" {
		t.Fatalf("operation type = %q", got)
	}
	if got := attrOf(t, s, gqlotel.AttrOperationName).AsString(); got != "UserPage" {
		t.Fatalf("operation name = %q", got)
	}
	if got := attrOf(t, s, gqlotel.AttrErrorCount).AsInt64(); got != 0 {
		t.Fatalf("error count = %d", got)
	}
	if s.Status().Code != codes.Ok {
		t.Fatalf("status = %v", s.Status())
	}
	if attrOf(t, s, gqlotel.AttrComplexity).AsInt64() == 0 {
		t.Fatal("complexity should come from operationMetrics, copied onto the plan")
	}
}

func TestAnonymousOperationHasNoTrailingSpace(t *testing.T) {
	h := newHarness(t)
	h.run(t, `{ me { id } }`, "")
	if got := named(t, h.spans.Ended(), "query").Name(); got != "query" {
		t.Fatalf("span name = %q", got)
	}
}

// TestParseFailureStillProducesASpan is why the span starts in the request
// interceptor: a document that never parses never reaches the operation
// chain, and a failure with no span is the one an operator most wants.
func TestParseFailureStillProducesASpan(t *testing.T) {
	h := newHarness(t)
	resp := h.run(t, `{ me {`, "")
	if !resp.HasRequestErrors() {
		t.Fatal("wanted a request error")
	}

	spans := h.spans.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "graphql.request" {
		t.Fatalf("span name = %q, want the pre-parse name", s.Name())
	}
	if s.Status().Code != codes.Error {
		t.Fatalf("status = %v, want error", s.Status())
	}
	if len(s.Events()) == 0 {
		t.Fatal("the error should be recorded on the span")
	}
}

// TestFieldErrorsMarkTheSpan covers the case a status code alone would hide:
// the response is a 200 carrying errors, but the request did not do what was
// asked.
func TestFieldErrorsMarkTheSpan(t *testing.T) {
	h := newHarness(t)
	resp := h.run(t, `{ me { boom } }`, "")
	if len(resp.Errors) != 1 {
		t.Fatalf("wanted one error, got %d", len(resp.Errors))
	}

	s := named(t, h.spans.Ended(), "query")
	if s.Status().Code != codes.Error {
		t.Fatalf("status = %v, want error", s.Status())
	}
	if got := attrOf(t, s, gqlotel.AttrErrorCount).AsInt64(); got != 1 {
		t.Fatalf("error count = %d", got)
	}
}

func TestFieldSpansAreOptional(t *testing.T) {
	off := newHarness(t)
	off.run(t, `{ me { id name } }`, "")
	if n := len(off.spans.Ended()); n != 1 {
		t.Fatalf("got %d spans with field spans off, want 1", n)
	}

	on := newHarness(t, gqlotel.WithFieldSpans(true))
	on.run(t, `{ me { id name } }`, "")
	spans := on.spans.Ended()
	if len(spans) < 4 {
		t.Fatalf("got %d spans, want the operation plus one per field", len(spans))
	}
	field := named(t, spans, "User.name")
	if got := attrOf(t, field, gqlotel.AttrFieldPath).AsString(); got != "me.name" {
		t.Fatalf("field path = %q", got)
	}
}

// TestFieldSpansEndUnderTwoProviders registers ext/otel twice on one
// executor. Each configuration's EndField has to be handed the context its own
// BeginField returned; given the innermost one instead, the outer
// configuration ends the inner span and leaves every span of its own open.
func TestFieldSpansEndUnderTwoProviders(t *testing.T) {
	var recorders []*tracetest.SpanRecorder
	var opts []graphql.ExecutorOption
	for range 2 {
		sr := tracetest.NewSpanRecorder()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
		recorders = append(recorders, sr)
		opts = append(opts, gqlotel.New(gqlotel.WithTracerProvider(tp), gqlotel.WithFieldSpans(true))...)
	}
	e := graphql.NewExecutor(newSchema(t, make(chan int)), opts...)
	resp := e.Execute(context.Background(), &graphql.Request{Query: `{ me { id name } }`})
	t.Cleanup(resp.Release)

	for i, sr := range recorders {
		started, ended := fieldSpanNames(sr.Started()), fieldSpanNames(sr.Ended())
		if len(started) != 3 {
			t.Errorf("provider %d started field spans %v, want Query.me, User.id and User.name", i+1, started)
		}
		if strings.Join(started, ",") != strings.Join(ended, ",") {
			t.Errorf("provider %d started field spans %v but ended %v", i+1, started, ended)
		}
	}
}

func fieldSpanNames[S interface{ Name() string }](spans []S) []string {
	var names []string
	for _, s := range spans {
		switch s.Name() {
		case "Query.me", "User.id", "User.name":
			names = append(names, s.Name())
		}
	}
	slices.Sort(names)
	return names
}

// TestFieldSpansRecordAPanicAsAnError pins the property this task exists for:
// that field spans are wired through the observer, not a field interceptor.
// The interceptor's own defer runs during the panic's unwind, before recovery
// converts it to an error, so its span always ended clean even for a field
// that crashed. The observer's EndField is deliberately called after recovery
// has set err, so it sees what the interceptor could not.
func TestFieldSpansRecordAPanicAsAnError(t *testing.T) {
	h := newHarness(t, gqlotel.WithFieldSpans(true))
	resp := h.run(t, `{ me { kaboom } }`, "")
	if len(resp.Errors) != 1 {
		t.Fatalf("wanted one error, got %d", len(resp.Errors))
	}

	field := named(t, h.spans.Ended(), "User.kaboom")
	if field.Status().Code != codes.Error {
		t.Fatalf("status = %v, want error", field.Status())
	}
	if len(field.Events()) == 0 {
		t.Fatal("the panic should be recorded on the field span")
	}
}

func TestDocumentIsNotRecordedByDefault(t *testing.T) {
	const query = `{ me { id } }`

	off := newHarness(t)
	off.run(t, query, "")
	for _, kv := range named(t, off.spans.Ended(), "query").Attributes() {
		if kv.Key == gqlotel.AttrDocument {
			t.Fatal("the document should not be recorded unless asked for")
		}
	}

	on := newHarness(t, gqlotel.WithDocument(true))
	on.run(t, query, "")
	if got := attrOf(t, named(t, on.spans.Ended(), "query"), gqlotel.AttrDocument).AsString(); got != query {
		t.Fatalf("document = %q", got)
	}
}

// TestSubscriptionEventsGetTheirOwnSpans is the documented exception to one
// span per request: Subscribe skips the request chain, so each event is its
// own unit of work rather than a subscription open for a day being one span.
func TestSubscriptionEventsGetTheirOwnSpans(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()

	events, err := h.exec.Subscribe(ctx, &graphql.Request{Query: `subscription Feed { ticks }`})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	go func() {
		h.ticks <- 1
		h.ticks <- 2
		close(h.ticks)
	}()
	for range 2 {
		resp, ok := <-events
		if !ok {
			t.Fatal("stream closed early")
		}
		resp.Release()
	}
	for range events {
	}

	spans := h.spans.Ended()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want one per event", len(spans))
	}
	for _, s := range spans {
		if s.Name() != "subscription Feed" {
			t.Fatalf("span name = %q", s.Name())
		}
		if s.Status().Code != codes.Ok {
			t.Fatalf("status = %v", s.Status())
		}
	}
}

func TestMetricsAreRecorded(t *testing.T) {
	h := newHarness(t)
	h.run(t, `{ me { id } }`, "")
	h.run(t, `{ me { boom } }`, "")

	var rm metricdata.ResourceMetrics
	if err := h.metrics.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}

	var sawDuration, sawErrors bool
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != gqlotel.ScopeName {
			continue
		}
		for _, m := range sm.Metrics {
			switch m.Name {
			case "graphql.server.request.duration":
				sawDuration = true
				h, ok := m.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("duration is %T, want a float histogram", m.Data)
				}
				var count uint64
				for _, dp := range h.DataPoints {
					count += dp.Count
				}
				// Exactly one record per request, not one per chain layer.
				if count != 2 {
					t.Fatalf("duration recorded %d times for 2 requests, want 2", count)
				}
			case "graphql.server.errors":
				sawErrors = true
				c, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("errors is %T, want an int sum", m.Data)
				}
				var total int64
				for _, dp := range c.DataPoints {
					total += dp.Value
				}
				if total != 1 {
					t.Fatalf("error count = %d, want 1", total)
				}
			}
		}
	}
	if !sawDuration || !sawErrors {
		t.Fatalf("missing instruments: duration=%v errors=%v", sawDuration, sawErrors)
	}
}

// TestNoProviderIsSafe checks the zero-configuration path: with no providers
// the global no-op ones are used and nothing panics.
func TestNoProviderIsSafe(t *testing.T) {
	s, err := graphql.NewSchema(graphql.SDL(sdl),
		graphql.Object[user]("User",
			graphql.Field("id", func(u *user) string { return u.ID }),
			graphql.Field("name", func(u *user) string { return u.Name }),
			graphql.Resolve("boom", func(context.Context, *user) (string, error) {
				return "", errors.New("boom")
			}),
			graphql.Resolve("kaboom", func(context.Context, *user) (string, error) {
				panic("kaboom")
			}),
		),
		graphql.Query(graphql.Resolve("me", func(context.Context, graphql.Root) (*user, error) {
			return &user{ID: "1"}, nil
		})),
		graphql.Subscription(
			graphql.Subscribe("ticks", func(context.Context) (<-chan int, error) { return nil, nil }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	e := graphql.NewExecutor(s, gqlotel.New()...)
	resp := e.Execute(context.Background(), &graphql.Request{Query: `{ me { id } }`})
	defer resp.Release()
	if got := string(resp.Data); !strings.Contains(got, `"id":"1"`) {
		t.Fatalf("data = %s", got)
	}
}

// TestParseFailureIsCountedOnce covers the layer split from the other side: a
// document that never parses never reaches the operation chain, so the request
// layer records it, and must still record it only once.
func TestParseFailureIsCountedOnce(t *testing.T) {
	h := newHarness(t)
	h.run(t, `{ me {`, "")

	var rm metricdata.ResourceMetrics
	if err := h.metrics.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var count uint64
	var errs int64
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != gqlotel.ScopeName {
			continue
		}
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					count += dp.Count
				}
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					errs += dp.Value
				}
			}
		}
	}
	if count != 1 {
		t.Fatalf("duration recorded %d times, want 1", count)
	}
	if errs != 1 {
		t.Fatalf("error count = %d, want 1", errs)
	}
}

// condVarQuery builds a document with n distinct Boolean @include variables,
// each defaulted so the request needs no variables of its own.
func condVarQuery(n int) string {
	var decl, sel strings.Builder
	for i := range n {
		if i > 0 {
			decl.WriteString(", ")
		}
		fmt.Fprintf(&decl, "$v%d: Boolean! = true", i)
		fmt.Fprintf(&sel, " m%d: me @include(if: $v%d) { id }", i, i)
	}
	return fmt.Sprintf("query Q(%s) {%s }", decl.String(), sel.String())
}

// An operator looking at a plan cache that never warms up needs to know
// whether the document is cacheable at all; a false cache_hit alone cannot
// tell them.
func TestUncacheablePlanIsMarkedOnTheSpan(t *testing.T) {
	h := newHarness(t)
	h.run(t, condVarQuery(17), "")
	s := named(t, h.spans.Ended(), "query Q")
	if !attrOf(t, s, gqlotel.AttrPlanUncacheable).AsBool() {
		t.Fatal("a document recompiled on every request is not marked uncacheable")
	}
}

// The attribute is absent rather than false for the overwhelming majority of
// documents, so it costs nothing on the common path and filters cleanly.
func TestCacheablePlanCarriesNoUncacheableAttribute(t *testing.T) {
	h := newHarness(t)
	h.run(t, `{ me { id } }`, "")
	for _, kv := range named(t, h.spans.Ended(), "query").Attributes() {
		if kv.Key == gqlotel.AttrPlanUncacheable {
			t.Fatalf("cacheable plan carries %s", kv.Key)
		}
	}
}

type loadItem struct{ OwnerID string }

// newLoaderHarness builds a schema whose owner field goes through a loader,
// so the batch call is a real one made by the executor rather than a direct
// call in the test.
func newLoaderHarness(t *testing.T, batch loader.BatchFunc[string, *user]) (*tracetest.SpanRecorder, *graphql.Executor) {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	ld := loader.New(gqlotel.Batch("user", batch, gqlotel.WithTracerProvider(tp)))

	s, err := graphql.NewSchema(graphql.SDL(`
		type User { id: ID! name: String! }
		type Item { owner: User! }
		type Query { items: [Item!]! }
	`),
		graphql.Object[user]("User",
			graphql.Field("id", func(u *user) string { return u.ID }),
			graphql.Field("name", func(u *user) string { return u.Name }),
		),
		graphql.Object[loadItem]("Item",
			graphql.Resolve("owner", func(ctx context.Context, it *loadItem) (*user, error) {
				return ld.Load(ctx, it.OwnerID)
			}),
		),
		graphql.Query(graphql.Resolve("items", func(context.Context, graphql.Root) ([]*loadItem, error) {
			return []*loadItem{{"1"}, {"2"}, {"1"}}, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	return sr, graphql.NewExecutor(s, gqlotel.New(gqlotel.WithTracerProvider(tp))...)
}

// The batch span has to hang under the request that caused it. That only
// works because the loader hands the batch function the request's context;
// a batch started from a background context is an orphan span, which is the
// one an operator cannot use.
func TestLoaderBatchSpanHangsUnderTheRequest(t *testing.T) {
	sr, e := newLoaderHarness(t, func(_ context.Context, keys []string) (map[string]*user, error) {
		out := make(map[string]*user, len(keys))
		for _, k := range keys {
			out[k] = &user{ID: k, Name: "n" + k}
		}
		return out, nil
	})
	resp := e.Execute(context.Background(), &graphql.Request{Query: `{ items { owner { id name } } }`})
	if len(resp.Errors) > 0 {
		t.Fatalf("errors: %v", resp.Errors)
	}

	spans := sr.Ended()
	batch := named(t, spans, "loader user")
	op := named(t, spans, "query")
	if batch.Parent().SpanID() != op.SpanContext().SpanID() {
		t.Fatal("the batch span is not a child of the request span")
	}
	if got := attrOf(t, batch, gqlotel.AttrLoaderKeys).AsInt64(); got != 2 {
		t.Fatalf("key count = %d, want 2 (three loads, two distinct ids)", got)
	}
}

func TestLoaderBatchErrorMarksTheSpan(t *testing.T) {
	sr, e := newLoaderHarness(t, func(context.Context, []string) (map[string]*user, error) {
		return nil, errors.New("database unavailable")
	})
	e.Execute(context.Background(), &graphql.Request{Query: `{ items { owner { id } } }`})

	batch := named(t, sr.Ended(), "loader user")
	if batch.Status().Code != codes.Error {
		t.Fatalf("span status = %v, want error", batch.Status())
	}
}

// The mapped form reports per-key failure, and a batch where only one key
// failed is not a failed batch.
func TestMappedLoaderBatchSpanIsNotFailedByOneKey(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	ld := loader.NewMapped(gqlotel.MappedBatch("user",
		func(_ context.Context, keys []string) (map[string]*user, map[string]error, error) {
			return map[string]*user{"1": {ID: "1", Name: "n1"}}, map[string]error{"2": errors.New("gone")}, nil
		}, gqlotel.WithTracerProvider(tp)))

	s, err := graphql.NewSchema(graphql.SDL(`
		type User { id: ID! }
		type Item { owner: User }
		type Query { items: [Item!]! }
	`),
		graphql.Object[user]("User", graphql.Field("id", func(u *user) string { return u.ID })),
		graphql.Object[loadItem]("Item",
			graphql.Resolve("owner", func(ctx context.Context, it *loadItem) (*user, error) {
				return ld.Load(ctx, it.OwnerID)
			}),
		),
		graphql.Query(graphql.Resolve("items", func(context.Context, graphql.Root) ([]*loadItem, error) {
			return []*loadItem{{"1"}, {"2"}}, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	graphql.NewExecutor(s, gqlotel.New(gqlotel.WithTracerProvider(tp))...).
		Execute(context.Background(), &graphql.Request{Query: `{ items { owner { id } } }`})

	batch := named(t, sr.Ended(), "loader user")
	if batch.Status().Code == codes.Error {
		t.Fatal("one failed key marked the whole batch span as failed")
	}
	if got := attrOf(t, batch, gqlotel.AttrLoaderKeyErrors).AsInt64(); got != 1 {
		t.Fatalf("key error count = %d, want 1", got)
	}
}

// Resolver spans are where I/O is: Query.me and User.boom are resolvers,
// id and name are fields read from the value me returned. Skipping a pure
// field must not end the span its context carries -- that is its parent's,
// here the operation's, which would then end before its resolvers do.
func TestResolverSpansSkipPureFields(t *testing.T) {
	h := newHarness(t, gqlotel.WithResolverSpans(true))
	h.run(t, `{ me { id name boom } }`, "")
	spans := h.spans.Ended()
	var names []string
	for _, s := range spans {
		names = append(names, s.Name())
	}
	for _, want := range []string{"Query.me", "User.boom"} {
		named(t, spans, want)
	}
	for _, s := range spans {
		if s.Name() == "User.id" || s.Name() == "User.name" {
			t.Errorf("a pure field got a span: %v", names)
		}
	}
	if len(spans) != 3 {
		t.Errorf("spans %v, want the operation, Query.me and User.boom", names)
	}
	var op sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.Parent().SpanID() == (trace.SpanID{}) {
			op = s
		}
	}
	if op == nil {
		t.Fatalf("no root span among %v", names)
	}
	for _, s := range spans {
		if s.EndTime().After(op.EndTime()) {
			t.Errorf("%s ended after the operation span it belongs to", s.Name())
		}
	}
}

// A batch function that panics crashes the loads waiting on it, and the span
// for that flush has to say so: it ended clean, so the trace showed a healthy
// batch under a request that failed.
func TestLoaderBatchPanicMarksTheSpan(t *testing.T) {
	sr, e := newLoaderHarness(t, func(context.Context, []string) (map[string]*user, error) {
		panic("db driver crashed")
	})
	e.Execute(context.Background(), &graphql.Request{Query: `{ items { owner { id } } }`})

	batch := named(t, sr.Ended(), "loader user")
	if batch.Status().Code != codes.Error {
		t.Fatalf("span status = %v, want error", batch.Status())
	}
}

// As above, for the per-key form, which has its own wrapper.
func TestMappedLoaderBatchPanicMarksTheSpan(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	fn := gqlotel.MappedBatch("user", func(context.Context, []string) (map[string]*user, map[string]error, error) {
		panic("db driver crashed")
	}, gqlotel.WithTracerProvider(tp))
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the wrapper swallowed the panic")
			}
		}()
		_, _, _ = fn(context.Background(), []string{"1"})
	}()
	if batch := named(t, sr.Ended(), "loader user"); batch.Status().Code != codes.Error {
		t.Fatalf("span status = %v, want error", batch.Status())
	}
}
