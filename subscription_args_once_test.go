package graphql

import (
	"context"
	"sync/atomic"
	"testing"
)

type countedArg string

type countedArgs struct{ D countedArg }

// The subscription root field's arguments are decoded when the stream opens;
// each event's per-event root field discards them, since it yields the event
// rather than calling a resolver. Decoding them again per event spent a full
// argument decode on every event for nothing.
func TestSubscriptionEventDoesNotRedecodeRootArguments(t *testing.T) {
	var decodes atomic.Int32
	const sdl = `
scalar Counted
type Query { ping: String }
type Subscription { ticks(d: Counted!): Int! }
`
	s, err := NewSchema(SDL(sdl),
		Scalar("Counted",
			func(w *Writer, c countedArg) error { w.String(string(c)); return nil },
			func(v any) (countedArg, error) {
				decodes.Add(1)
				s, _ := v.(string)
				return countedArg(s), nil
			}),
		Args[countedArgs](),
		Query(Field("ping", func(Root) *string { return nil })),
		Subscription(SubscribeArgs("ticks", func(context.Context, countedArgs) (<-chan int, error) {
			ch := make(chan int, 3)
			for i := range 3 {
				ch <- i
			}
			close(ch)
			return ch, nil
		})),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	e := NewExecutor(s)
	out, serr := e.Subscribe(context.Background(), &Request{
		Query:     `subscription($d: Counted!) { ticks(d: $d) }`,
		Variables: []byte(`{"d": "x"}`),
	})
	if serr != nil {
		t.Fatalf("Subscribe: %v", serr)
	}
	opened := decodes.Load()
	events := 0
	for resp := range out {
		if len(resp.Errors) > 0 {
			t.Fatalf("event errors: %s", errorsJSON(resp.Errors))
		}
		events++
		resp.Release()
	}
	if events != 3 {
		t.Fatalf("events = %d, want 3", events)
	}
	if got := decodes.Load(); got != opened {
		t.Errorf("decodes = %d after 3 events, %d at open; want no decode per event", got, opened)
	}
}
