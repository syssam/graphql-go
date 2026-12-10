package gqlfiber

import (
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// rawExchange writes request to a fresh connection and returns everything the
// server sent back, so a test can see what Fiber wrote ahead of the handler.
func rawExchange(t *testing.T, base, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(conn)
	return string(b)
}

// With fiber.Config{StreamRequestBody: true} fasthttp hands a large body over
// unread, and Fiber's BodyRaw buffers it then: past BodyLimit it writes 413
// itself and returns its error text standing in for the body. The handler
// read that text as JSON and answered 400 under Fiber's status line, the body
// "Request Entity Too Large{"errors":...}". The stream is read here instead,
// bounded by the smaller of WithMaxBodyBytes and BodyLimit, so an oversized
// body is the same clean 413 the net/http handlers give, whichever limit it
// crossed and however it was framed.
func TestAStreamedBodyIsBoundedLikeABufferedOne(t *testing.T) {
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: 1024})
	app.All("/graphql", New(newTestExecutor(t)))
	app.All("/sse", SSE(newTestExecutor(t)))
	base := startFiber(t, app)

	small := fiber.New(fiber.Config{StreamRequestBody: true})
	small.All("/graphql", New(newTestExecutor(t), WithMaxBodyBytes(100)))
	small.All("/sse", SSE(newTestExecutor(t), WithMaxBodyBytes(100)))
	smallBase := startFiber(t, small)

	body := `{"query":"{ hello }"}` + strings.Repeat(" ", 4000)
	framings := map[string]func(path string) string{
		"content-length": func(path string) string {
			return fmt.Sprintf("POST %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", path, len(body), body)
		},
		"chunked": func(path string) string {
			return fmt.Sprintf("POST %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", path, len(body), body)
		},
	}
	for _, tc := range []struct {
		name, base string
		limit      int
	}{
		{"over BodyLimit", base, 1024},
		{"over WithMaxBodyBytes", smallBase, 100},
	} {
		for _, path := range []string{"/graphql", "/sse"} {
			for framing, req := range framings {
				t.Run(tc.name+" "+path+" "+framing, func(t *testing.T) {
					got := rawExchange(t, tc.base, req(path))
					if !strings.HasPrefix(got, "HTTP/1.1 413 ") {
						t.Fatalf("want 413, got:\n%s", got)
					}
					want := fmt.Sprintf("\r\n\r\n{\"errors\":[{\"message\":\"request body exceeds %d bytes.\"}]}", tc.limit)
					if !strings.HasSuffix(strings.TrimRight(got, "\n"), want) {
						t.Errorf("want the body to be exactly the envelope, got:\n%s", got)
					}
				})
			}
		}
	}

	// A streamed body under both limits is read whole and runs.
	t.Run("under both limits", func(t *testing.T) {
		const q = `{"query":"{ hello }"}`
		got := rawExchange(t, base, fmt.Sprintf("POST /graphql HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", len(q), q))
		if !strings.HasPrefix(got, "HTTP/1.1 200 ") || !strings.Contains(got, `{"data":{"hello":"world"}}`) {
			t.Errorf("want 200 with data, got:\n%s", got)
		}
	})
}
