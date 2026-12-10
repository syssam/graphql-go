package gqlfiber

import (
	"bytes"
	"io"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/syssam/graphql-go/internal/httpreq"
)

// source adapts a Fiber request to the shared rule set, so that the CSRF
// check, the body limit and JSON decoding are the ones gqlhttp and gqlsse
// already apply rather than a second implementation.
type source struct{ c fiber.Ctx }

func newSource(c fiber.Ctx) httpreq.Source { return source{c: c} }

func (s source) Method() string            { return s.c.Method() }
func (s source) Header(name string) string { return s.c.Get(name) }

// Repeated counts the header in the request as it arrived. fasthttp keeps one
// Content-Type, the last, so nothing it parsed can say there were two.
func (s source) Repeated(name string) bool {
	raw := s.c.Request().Header.RawHeaders()
	want := []byte(name)
	seen := false
	for len(raw) > 0 {
		line := raw
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line, raw = raw[:i], raw[i+1:]
		} else {
			raw = nil
		}
		colon := bytes.IndexByte(line, ':')
		if colon < 0 || !bytes.EqualFold(bytes.TrimSpace(line[:colon]), want) {
			continue
		}
		if seen {
			return true
		}
		seen = true
	}
	return false
}

// QueryParam copies, and parses as net/http does. The query string lives in
// the pooled fasthttp buffer, which another connection overwrites once the
// handler returns, but the query text reaches the plan cache and is kept for
// the process lifetime -- together with the parsed document's offsets into
// the same memory; converting to a string is the copy. Header and Body need
// none: their consumers decode them before the handler returns.
func (s source) QueryParam(name string) string {
	return httpreq.QueryValue(string(s.c.Request().URI().QueryString()), name)
}

// Body enforces the limit as a length check when fasthttp has already read
// the whole body, which it does unless fiber.Config.StreamRequestBody is set;
// then fiber.Config.BodyLimit is what bounded the wire read, 4 MiB by default.
//
// A streamed body is read here, through a reader capped one byte past the
// limit. Fiber's BodyRaw would buffer it under BodyLimit, and past that write
// a 413 of its own and return its error text standing in for the body, which
// then failed to decode under a 400 written over Fiber's status. The handlers
// pass the smaller of the two limits (see bodyLimit), so a body over either
// is this package's 413.
//
// It is the body as sent. Fiber's Body() decompresses by Content-Encoding,
// which the net/http handlers never do -- compression is the surrounding
// server's business -- so the same request had two answers, and a decode that
// failed came back as Fiber's error text standing in for the body, with
// Fiber's status already written to the response.
func (s source) Body(limit int64) ([]byte, error) {
	req := s.c.Request()
	if req.IsBodyStream() {
		b, err := io.ReadAll(io.LimitReader(req.BodyStream(), limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > limit {
			return nil, httpreq.ErrBodyTooLarge
		}
		return b, nil
	}
	b := s.c.BodyRaw()
	if int64(len(b)) > limit {
		return nil, httpreq.ErrBodyTooLarge
	}
	return b, nil
}

// bodyLimit is the limit a request's body is read under: the handler's own,
// or fiber.Config.BodyLimit when that is smaller and the body is streamed. A
// buffered body never exceeds BodyLimit -- fasthttp refused it while reading
// -- so only a stream needs the second bound, and only then is the
// application's Config copied to find it.
func bodyLimit(c fiber.Ctx, n int64) int64 {
	if !c.Request().IsBodyStream() {
		return n
	}
	if app := int64(c.App().Config().BodyLimit); app > 0 && app < n {
		return app
	}
	return n
}

// accept is the request's Accept header with every line it was sent on
// joined, which RFC 9110 5.3 makes the same list. c.Get reads one.
func accept(c fiber.Ctx) string {
	values := c.Request().Header.PeekAll(fiber.HeaderAccept)
	switch len(values) {
	case 0:
		return ""
	case 1:
		return string(values[0])
	}
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = string(v)
	}
	return strings.Join(parts, ", ")
}
