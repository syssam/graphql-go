package otel_test

import (
	"context"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/syssam/graphql-go"
	gqlotel "github.com/syssam/graphql-go/ext/otel"
	"github.com/syssam/graphql-go/transport/drain"
)

// collectInts gathers every int64 sum in this package's scope into
// name -> summed value, so a test reads a metric the way a backend would.
func collectInts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != gqlotel.ScopeName {
			continue
		}
		for _, m := range sm.Metrics {
			if data, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range data.DataPoints {
					out[m.Name] += dp.Value
				}
			}
		}
	}
	return out
}

func TestObserveExecutorReportsStats(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	e := graphql.NewExecutor(newSchema(t, make(chan int)), graphql.WithConcurrentResolvers(7))

	reg, err := gqlotel.ObserveExecutor(e, gqlotel.WithMeterProvider(mp))
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.Execute(context.Background(), &graphql.Request{Query: `{ me { id } }`}).Release()
	}

	got := collectInts(t, reader)
	want := map[string]int64{
		"graphqlgo.plan_cache.count":           1,
		"graphqlgo.plan_cache.bytes":           e.Stats().PlanCacheBytes,
		"graphqlgo.plan_cache.lookups":         3,
		"graphqlgo.executor.concurrency.limit": 7,
		// No depth, complexity or cost limit: the default, and the one an
		// operator should be shown.
		"graphqlgo.executor.requests_unbounded": 1,
	}
	for name, v := range want {
		if got[name] != v {
			t.Errorf("%s = %d, want %d (all: %v)", name, got[name], v, got)
		}
	}
	if got["graphqlgo.plan_cache.bytes"] <= int64(len(`{ me { id } }`)) {
		t.Errorf("graphqlgo.plan_cache.bytes = %d, want the query text and its plan", got["graphqlgo.plan_cache.bytes"])
	}
	if _, ok := got["graphqlgo.executor.concurrency.in_use"]; !ok {
		t.Errorf("graphqlgo.executor.concurrency.in_use not reported (all: %v)", got)
	}

	if hits := pointsOf(t, reader, "graphqlgo.plan_cache.lookups"); hits[`graphqlgo.plan_cache.result=hit`] != 2 || hits[`graphqlgo.plan_cache.result=miss`] != 1 {
		t.Errorf("lookups by result = %v, want hit 2 and miss 1", hits)
	}
	if err := reg.Unregister(); err != nil {
		t.Fatal(err)
	}
	if after := collectInts(t, reader); after["graphqlgo.plan_cache.count"] != 0 {
		t.Errorf("still reporting after Unregister: %v", after)
	}
}

func TestObserveDrainReportsActiveConnections(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	d := drain.New()
	if _, err := gqlotel.ObserveDrain(d, gqlotel.WithMeterProvider(mp)); err != nil {
		t.Fatal(err)
	}
	_, leaveA, _ := d.Enter(context.Background())
	_, leaveB, _ := d.Enter(context.Background())
	defer leaveB()
	if got := collectInts(t, reader)["graphqlgo.transport.active_connections"]; got != 2 {
		t.Fatalf("active_connections = %d with two entered, want 2", got)
	}
	leaveA()
	if got := collectInts(t, reader)["graphqlgo.transport.active_connections"]; got != 1 {
		t.Fatalf("active_connections = %d after one left, want 1", got)
	}
}

// TestActiveRequestsTracksInFlight: the request interceptor counts a request
// while it runs and gives it back when it returns, including on errors.
func TestActiveRequestsTracksInFlight(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	entered := make(chan struct{})
	release := make(chan struct{})
	s, err := graphql.NewSchema(graphql.SDL(`type Query { wait: Int! bad: Int! }`),
		graphql.Query(
			graphql.Resolve("wait", func(context.Context, graphql.Root) (int, error) {
				close(entered)
				<-release
				return 1, nil
			}),
			graphql.Resolve("bad", func(context.Context, graphql.Root) (int, error) { return 0, context.Canceled }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	e := graphql.NewExecutor(s, gqlotel.New(gqlotel.WithMeterProvider(mp))...)

	var wg sync.WaitGroup
	wg.Go(func() { e.Execute(context.Background(), &graphql.Request{Query: `{ wait }`}).Release() })
	<-entered
	if got := collectInts(t, reader)["graphql.server.active_requests"]; got != 1 {
		t.Fatalf("active_requests = %d with one request running, want 1", got)
	}
	close(release)
	wg.Wait()
	e.Execute(context.Background(), &graphql.Request{Query: `{ bad }`}).Release()
	e.Execute(context.Background(), &graphql.Request{Query: `{ nope }`}).Release()
	if got := collectInts(t, reader)["graphql.server.active_requests"]; got != 0 {
		t.Fatalf("active_requests = %d with nothing running, want 0", got)
	}
}

// pointsOf returns one metric's data points keyed by their encoded attribute
// set, so a test can tell series apart instead of summing them.
func pointsOf(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			if data, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range data.DataPoints {
					out[dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
				}
			}
		}
	}
	return out
}

// TestObserveTwoExecutorsWithAttributes: two executors on one meter stay
// separate series when each is observed with its own attributes. Without them
// the counters would add together and the rest would overwrite each other.
func TestObserveTwoExecutorsWithAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	a := graphql.NewExecutor(newSchema(t, make(chan int)), graphql.WithConcurrentResolvers(7))
	b := graphql.NewExecutor(newSchema(t, make(chan int)), graphql.WithConcurrentResolvers(5))
	for name, e := range map[string]*graphql.Executor{"public": a, "admin": b} {
		if _, err := gqlotel.ObserveExecutor(e, gqlotel.WithMeterProvider(mp),
			gqlotel.WithAttributes(attribute.String("graphqlgo.executor.name", name))); err != nil {
			t.Fatal(err)
		}
	}
	a.Execute(context.Background(), &graphql.Request{Query: `{ me { id } }`}).Release()

	limits := pointsOf(t, reader, "graphqlgo.executor.concurrency.limit")
	if limits[`graphqlgo.executor.name=public`] != 7 || limits[`graphqlgo.executor.name=admin`] != 5 {
		t.Fatalf("concurrency limit by executor = %v, want public 7 and admin 5", limits)
	}
	counts := pointsOf(t, reader, "graphqlgo.plan_cache.count")
	if counts[`graphqlgo.executor.name=public`] != 1 || counts[`graphqlgo.executor.name=admin`] != 0 {
		t.Fatalf("plan cache count by executor = %v, want public 1 and admin 0", counts)
	}
	// The lookups counter is where one executor's traffic would be added to
	// another's, so its series must carry the executor attribute too.
	lookups := pointsOf(t, reader, "graphqlgo.plan_cache.lookups")
	if got := lookups[`graphqlgo.executor.name=public,graphqlgo.plan_cache.result=miss`]; got != 1 {
		t.Fatalf("public misses = %d, want 1 (all: %v)", got, lookups)
	}
	if _, ok := lookups[`graphqlgo.executor.name=admin,graphqlgo.plan_cache.result=miss`]; !ok {
		t.Fatalf("admin has no miss series of its own (all: %v)", lookups)
	}
}

func TestObserveDrainCarriesAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	d := drain.New()
	if _, err := gqlotel.ObserveDrain(d, gqlotel.WithMeterProvider(mp),
		gqlotel.WithAttributes(attribute.String("graphqlgo.transport.name", "ws"))); err != nil {
		t.Fatal(err)
	}
	_, leave, _ := d.Enter(context.Background())
	defer leave()
	got := pointsOf(t, reader, "graphqlgo.transport.active_connections")
	if got[`graphqlgo.transport.name=ws`] != 1 {
		t.Fatalf("active_connections by attributes = %v, want ws 1", got)
	}
}

// TestActiveRequestsReturnsOnCancel: a request whose context is already
// cancelled still gives its count back. A regression guard, not proof of
// WithoutCancel: the SDK does not read the context's error today.
func TestActiveRequestsReturnsOnCancel(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	e := graphql.NewExecutor(newSchema(t, make(chan int)), gqlotel.New(gqlotel.WithMeterProvider(mp))...)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.Execute(ctx, &graphql.Request{Query: `{ me { id } }`}).Release()
	points := pointsOf(t, reader, "graphql.server.active_requests")
	v, ok := points[""]
	if !ok {
		t.Fatalf("no active_requests series after a request (all: %v); the count was never recorded", points)
	}
	if v != 0 {
		t.Fatalf("active_requests = %d after a cancelled request, want 0", v)
	}
}

// A nil executor or drain was accepted and registered a callback that
// panicked at the first collection, far from the call that was wrong.
func TestObserveRefusesNil(t *testing.T) {
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader()))
	if reg, err := gqlotel.ObserveExecutor(nil, gqlotel.WithMeterProvider(mp)); err == nil || reg != nil {
		t.Errorf("ObserveExecutor(nil) = %v, %v; want an error", reg, err)
	}
	if reg, err := gqlotel.ObserveDrain(nil, gqlotel.WithMeterProvider(mp)); err == nil || reg != nil {
		t.Errorf("ObserveDrain(nil) = %v, %v; want an error", reg, err)
	}
}
