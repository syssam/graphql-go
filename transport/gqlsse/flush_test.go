package gqlsse_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/transport/gqlsse"
)

// endlessTicks is a subscription that never ends on its own: only its context
// stops it.
func endlessTicks(t *testing.T) *graphql.Executor {
	t.Helper()
	s, err := graphql.NewSchema(graphql.SDL(`
		type Query { ping: String! }
		type Subscription { tick: String! }
	`),
		graphql.Query(graphql.Field("ping", func(graphql.Root) string { return "pong" })),
		graphql.Subscription(graphql.Subscribe("tick", func(ctx context.Context) (<-chan string, error) {
			out := make(chan string)
			go func() {
				defer close(out)
				for {
					select {
					case out <- "x":
					case <-ctx.Done():
						return
					}
					time.Sleep(time.Millisecond)
				}
			}()
			return out, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	return graphql.NewExecutor(s)
}

// failingFlusher is a ResponseWriter whose writes succeed and whose flushes
// fail, the shape of a connection that buffers small events and reports the
// peer gone only when asked to push them out.
type failingFlusher struct{ *httptest.ResponseRecorder }

func (failingFlusher) FlushError() error { return errors.New("peer gone") }

// noFlusher hides the recorder's Flush, so the ResponseController reports
// http.ErrNotSupported.
type noFlusher struct{ http.ResponseWriter }

// A failed flush ends the stream, as it does on gqlfiber's SSE, where it is the
// only disconnect signal there is. gqlsse only logged it and went on, relying
// on net/http cancelling the request context, which a ResponseWriter of
// someone else's need not do. A writer that cannot flush at all is not a
// failure: the events still reach it, only later.
func TestAFailedFlushEndsTheStream(t *testing.T) {
	h := gqlsse.New(endlessTicks(t))
	newReq := func(query string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"query":"`+query+`"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "text/event-stream")
		return r
	}

	t.Run("subscription", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.ServeHTTP(failingFlusher{httptest.NewRecorder()}, newReq("subscription { tick }"))
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the stream went on after its flush failed")
		}
	})

	t.Run("a writer that cannot flush", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(noFlusher{rec}, newReq("{ ping }"))
		if body := rec.Body.String(); !strings.Contains(body, `"pong"`) || !strings.Contains(body, "event: complete") {
			t.Errorf("body = %q, want next and complete", body)
		}
	})
}
