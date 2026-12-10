package gqlfiber

import (
	"bufio"
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"github.com/syssam/graphql-go"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A RequestCtx built by hand -- the way fasthttp's own tests and some
// embedding servers drive a handler -- has no connection. The write deadline
// lives on the connection, and arming it dereferenced nil inside the stream
// writer: recoverStream caught the panic, so the process survived, but the
// response ended with no event at all.
func TestSSEStreamsWithoutAConnection(t *testing.T) {
	s, err := graphql.NewSchema(graphql.SDL(`type Query { hello: String! } type Subscription { tick: Int! }`),
		graphql.Query(graphql.Field("hello", func(graphql.Root) string { return "world" })),
		graphql.Subscription(graphql.Subscribe("tick", func(ctx context.Context) (<-chan int, error) {
			ch := make(chan int, 1)
			ch <- 1
			close(ch)
			return ch, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"%7Bhello%7D", "subscription%7Btick%7D"} {
		t.Run(q, func(t *testing.T) {
			var logs lockedBuf
			app := fiber.New()
			app.All("/sse", SSE(graphql.NewExecutor(s), WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))))
			var fctx fasthttp.RequestCtx
			fctx.Request.SetRequestURI("/sse?query=" + q)
			fctx.Request.Header.SetMethod(http.MethodGet)
			fctx.Request.Header.Set("Accept", "text/event-stream")
			fctx.Request.Header.Set("X-Requested-With", "1")
			if fctx.Conn() != nil {
				t.Fatal("expected a RequestCtx with no connection")
			}
			app.Handler()(&fctx)
			var out bytes.Buffer
			bw := bufio.NewWriter(&out)
			if err := fctx.Response.Write(bw); err != nil {
				t.Fatalf("writing the response: %v", err)
			}
			_ = bw.Flush()
			if strings.Contains(logs.String(), "panic") {
				t.Fatalf("the stream writer panicked:\n%s", logs.String())
			}
			if !strings.Contains(out.String(), "event: next") || !strings.Contains(out.String(), "event: complete") {
				t.Errorf("want next and complete, got %q", out.String())
			}
		})
	}
}
