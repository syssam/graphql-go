package otel_test

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/syssam/graphql-go"
	gqlotel "github.com/syssam/graphql-go/ext/otel"
)

const deprecatedMetric = "graphqlgo.field.deprecated.resolutions"

type legacyItem struct{ N int }

// newDeprecatedExecutor serves a list whose elements carry one deprecated
// field, old, beside a current one, n, and a deprecated resolver, legacy.
// old takes an argument so a test can show its value is not a dimension. reader is nil for a test that does not
// read metrics.
func newDeprecatedExecutor(t testing.TB, reader sdkmetric.Reader, items int, opts ...gqlotel.Option) *graphql.Executor {
	t.Helper()
	list := make([]*legacyItem, items)
	for i := range list {
		list[i] = &legacyItem{N: i}
	}
	s, err := graphql.NewSchema(graphql.SDL(`
		type Item { n: Int! old(scale: Int! = 1): Int! @deprecated(reason: "use n") }
		type Query { items: [Item!]! legacy: Int @deprecated }`),
		graphql.Object[legacyItem]("Item",
			graphql.Field("n", func(i *legacyItem) int { return i.N }),
			graphql.FieldArgs("old", func(i *legacyItem, a struct{ Scale int }) int { return i.N * a.Scale })),
		graphql.Query(
			graphql.Field("items", func(graphql.Root) []*legacyItem { return list }),
			graphql.Resolve("legacy", func(context.Context, graphql.Root) (*int, error) { return nil, nil })),
	)
	if err != nil {
		t.Fatal(err)
	}
	if reader != nil {
		opts = append([]gqlotel.Option{gqlotel.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))}, opts...)
	}
	return graphql.NewExecutor(s, gqlotel.New(opts...)...)
}

// deprecatedCounts reads the deprecated-field counter, one entry per series
// keyed "Object.field", and fails if a series carries any attribute beyond
// those two: every other dimension would be one a client could vary.
func deprecatedCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != deprecatedMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s is %T, want a monotonic Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				if dp.Attributes.Len() != 2 {
					t.Errorf("series carries %d attributes, want 2: %v", dp.Attributes.Len(), dp.Attributes.ToSlice())
				}
				obj, _ := dp.Attributes.Value(gqlotel.AttrFieldObject)
				field, _ := dp.Attributes.Value(gqlotel.AttrFieldName)
				counts[obj.AsString()+"."+field.AsString()] += dp.Value
			}
		}
	}
	return counts
}

func execute(t testing.TB, e *graphql.Executor, query string) {
	t.Helper()
	resp := e.Execute(context.Background(), &graphql.Request{Query: query})
	defer resp.Release()
	if len(resp.Errors) > 0 {
		t.Fatal(resp.Errors)
	}
}

// Each resolution of a deprecated field adds one, under its parent type and
// field name. A current field beside it, an alias and an argument value make
// no series of their own, and a request that selects no deprecated field, or
// skips the one it names, adds nothing.
func TestDeprecatedFieldResolutionsAreCounted(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	e := newDeprecatedExecutor(t, reader, 3, gqlotel.WithDeprecatedFieldMetrics(true))

	execute(t, e, `{ items { n } }`)
	execute(t, e, `query($no: Boolean = true) { items { old @skip(if: $no) } }`)
	if got := deprecatedCounts(t, reader); len(got) != 0 {
		t.Fatalf("requests that resolve no deprecated field counted %v", got)
	}

	execute(t, e, `{ items { n old a: old(scale: 2) b: old(scale: 3) } legacy }`)
	got := deprecatedCounts(t, reader)
	if len(got) != 2 || got["Item.old"] != 9 || got["Query.legacy"] != 1 {
		t.Fatalf("counts = %v, want Item.old 9 (three selections on three items) and Query.legacy 1", got)
	}
}

// The counter installs a FieldObserver, which every field pays for in time,
// so it is not there unless asked for.
func TestDeprecatedFieldMetricsAreOptIn(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	e := newDeprecatedExecutor(t, reader, 3)
	execute(t, e, `{ items { old } legacy }`)
	if got := deprecatedCounts(t, reader); len(got) != 0 {
		t.Fatalf("counted %v without WithDeprecatedFieldMetrics", got)
	}
}

// Field spans and the counter share one observer, so installing it for the
// counter must not start spans nobody asked for, and asking for resolver
// spans as well must still leave pure fields without one.
func TestDeprecatedFieldMetricsShareTheFieldObserver(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  []gqlotel.Option
		spans []string
	}{
		{"counter only", nil, nil},
		{"with resolver spans", []gqlotel.Option{gqlotel.WithResolverSpans(true)}, []string{"Query.legacy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			sr := tracetest.NewSpanRecorder()
			opts := append([]gqlotel.Option{
				gqlotel.WithDeprecatedFieldMetrics(true),
				gqlotel.WithTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))),
			}, tc.opts...)
			e := newDeprecatedExecutor(t, reader, 2, opts...)
			execute(t, e, `{ items { old } legacy }`)
			if got := deprecatedCounts(t, reader); got["Item.old"] != 2 || got["Query.legacy"] != 1 {
				t.Fatalf("counts = %v, want Item.old 2 and Query.legacy 1", got)
			}
			var got []string
			for _, span := range sr.Ended() {
				if n := span.Name(); n == "Query.legacy" || n == "Query.items" || n == "Item.old" {
					got = append(got, n)
				}
			}
			if !slices.Equal(got, tc.spans) {
				t.Fatalf("field spans = %v, want %v", got, tc.spans)
			}
		})
	}
}

// allocsPerItem is what one more list element costs a request, in
// allocations, for query over an executor built with opts.
func allocsPerItem(t *testing.T, query string, opts ...gqlotel.Option) float64 {
	t.Helper()
	measure := func(n int) float64 {
		e := newDeprecatedExecutor(t, sdkmetric.NewManualReader(), n, opts...)
		req := &graphql.Request{Query: query}
		e.Execute(context.Background(), req).Release()
		return testing.AllocsPerRun(50, func() { e.Execute(context.Background(), req).Release() })
	}
	return (measure(110) - measure(10)) / 100
}

// Counting allocates nothing per resolution: a current field costs the
// observer's two interface calls and a bool test, and a deprecated one adds
// an Add with an attribute set built the first time that field is seen.
func TestDeprecatedFieldMetricsAllocateNothingPerField(t *testing.T) {
	if testing.Short() {
		t.Skip("allocation measurement")
	}
	for _, query := range []string{`{ items { n } }`, `{ items { old } }`} {
		bare := allocsPerItem(t, query)
		counted := allocsPerItem(t, query, gqlotel.WithDeprecatedFieldMetrics(true))
		t.Logf("%s: allocs per item bare %.2f, counted %.2f", query, bare, counted)
		if counted-bare > 0.05 {
			t.Errorf("%s: counting costs %.2f allocations per item; want 0", query, counted-bare)
		}
	}
}
