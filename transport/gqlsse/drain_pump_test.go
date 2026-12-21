package gqlsse_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/transport/drain"
	"github.com/syssam/graphql-go/transport/gqlsse"
)

type slowEvent struct{}

// A drain is a promise that the work it tracked has finished, which for a
// subscription includes the event its pump is writing. The handler left the
// drain on its way out, before the pump had finished that event, so Shutdown
// returned with a resolver still running -- one about to touch a database
// pool the caller closes next.
func TestDrainWaitsForTheEventInFlight(t *testing.T) {
	started := make(chan struct{})
	var finished atomic.Bool
	s, err := graphql.NewSchema(graphql.SDL(`
type Event { slow: String }
type Query { ping: String }
type Subscription { events: Event! }
`),
		graphql.Object[slowEvent]("Event", graphql.Resolve("slow", func(context.Context, *slowEvent) (*string, error) {
			close(started)
			// Ignores its context, as a resolver mid-write to a database does.
			time.Sleep(300 * time.Millisecond)
			finished.Store(true)
			return nil, nil
		})),
		graphql.Query(graphql.Field("ping", func(graphql.Root) *string { return nil })),
		graphql.Subscription(graphql.Subscribe("events", func(context.Context) (<-chan *slowEvent, error) {
			ch := make(chan *slowEvent, 1)
			ch <- &slowEvent{}
			return ch, nil
		})),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	d := drain.New()
	srv, client := newServer(t, graphql.NewExecutor(s), gqlsse.WithCSRFPrevention(false), gqlsse.WithDrain(d))
	resp := post(t, client, srv.URL, `{"query":"subscription { events { slow } }"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if !finished.Load() {
		t.Fatal("Shutdown returned while the subscription's pump was still writing an event")
	}
}
