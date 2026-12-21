package otel_test

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/syssam/graphql-go"
	gqlotel "github.com/syssam/graphql-go/ext/otel"
)

type unsampledItem struct{ A, B string }

// allocsPerElement is what one more list element costs a request, in
// allocations, with every field traced under the given sampler.
func allocsPerElement(t *testing.T, sampler sdktrace.Sampler) float64 {
	t.Helper()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler))
	exec := func(n int) *graphql.Executor {
		items := make([]*unsampledItem, n)
		for i := range items {
			items[i] = &unsampledItem{A: "a", B: "b"}
		}
		s, err := graphql.NewSchema(graphql.SDL(`type Item { a: String! b: String! } type Query { items: [Item!]! }`),
			graphql.Object[unsampledItem]("Item",
				graphql.Field("a", func(i *unsampledItem) string { return i.A }),
				graphql.Field("b", func(i *unsampledItem) string { return i.B })),
			graphql.Query(graphql.Field("items", func(graphql.Root) []*unsampledItem { return items })),
		)
		if err != nil {
			t.Fatal(err)
		}
		return graphql.NewExecutor(s, gqlotel.New(gqlotel.WithTracerProvider(tp), gqlotel.WithFieldSpans(true))...)
	}
	measure := func(e *graphql.Executor) float64 {
		req := &graphql.Request{Query: `{ items { a b } }`}
		e.Execute(context.Background(), req).Release()
		return testing.AllocsPerRun(50, func() { e.Execute(context.Background(), req).Release() })
	}
	small, large := measure(exec(10)), measure(exec(110))
	return (large - small) / 100
}

// An unsampled span records nothing, so nothing should be built for it: the
// field path materialized and formatted, the attribute slice, the operation's
// attributes and the error loop. Each field of each element paid for them
// whether or not anything would ever read them.
func TestUnsampledSpansBuildNoAttributes(t *testing.T) {
	if testing.Short() {
		t.Skip("allocation measurement")
	}
	sampled := allocsPerElement(t, sdktrace.AlwaysSample())
	unsampled := allocsPerElement(t, sdktrace.NeverSample())
	t.Logf("allocs per element: sampled %.1f, unsampled %.1f", sampled, unsampled)
	// Three per traced field are the span's own start: its name, its context
	// and the span. Before the guard it was seven, with the path and its
	// attributes on top.
	if unsampled > 6.5 {
		t.Errorf("an unsampled request pays %.1f allocations per element; want at most 6 (three per traced field)", unsampled)
	}
}

// requestAllocs is what one request for { me { id } } costs, field spans off,
// under the given sampler and, when traced is false, with no ext/otel at all.
func requestAllocs(t *testing.T, sampler sdktrace.Sampler, traced bool) float64 {
	t.Helper()
	var opts []graphql.ExecutorOption
	if traced {
		opts = gqlotel.New(gqlotel.WithTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler))))
	}
	e := graphql.NewExecutor(newSchema(t, nil), opts...)
	req := &graphql.Request{Query: `query Q { me { id } }`, OperationName: "Q"}
	e.Execute(context.Background(), req).Release()
	return testing.AllocsPerRun(100, func() { e.Execute(context.Background(), req).Release() })
}

// The operation's attributes, its renamed span and its outcome are per
// request, not per field, and an unsampled request builds none of them.
func TestUnsampledOperationBuildsNoAttributes(t *testing.T) {
	if testing.Short() {
		t.Skip("allocation measurement")
	}
	bare := requestAllocs(t, nil, false)
	unsampled := requestAllocs(t, sdktrace.NeverSample(), true)
	t.Logf("allocs per request: bare %.0f, unsampled %.0f", bare, unsampled)
	// 12 when measured: the request and operation spans' starts and the
	// interceptor chain. Building the attributes regardless made it 16.
	if unsampled-bare > 13 {
		t.Errorf("an unsampled request pays %.0f allocations over an untraced one; want at most 13", unsampled-bare)
	}
}
