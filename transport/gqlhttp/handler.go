// Package gqlhttp serves GraphQL over HTTP following the GraphQL over HTTP
// specification: GET and POST requests, content negotiation between
// application/graphql-response+json and application/json, and CSRF
// prevention for requests browsers can send without a preflight.
package gqlhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"

	"github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/ext/apq"
	"github.com/syssam/graphql-go/internal/httpreq"
)

// Media types negotiated by the handler.
const (
	MediaTypeGraphQLResponse = httpreq.MediaTypeGraphQLResponse
	MediaTypeJSON            = httpreq.MediaTypeJSON
)

// DefaultCSRFHeaders are the headers whose presence marks a request as one
// that required a CORS preflight. Any of them satisfies the CSRF check.
//
// Each transport package holds its own copy, and a handler copies it when it is
// built: these were one backing array shared with every other transport, so
// setting an element here changed the check in all of them, including
// handlers already serving. Reassigning the variable before building a handler
// still sets that package's default.
var DefaultCSRFHeaders = slices.Clone(httpreq.DefaultCSRFHeaders)

// Handler serves GraphQL requests over HTTP.
type Handler struct {
	exec        *graphql.Executor
	maxBody     int64
	batchMax    int
	csrf        bool
	csrfHeaders []string
	apq         apq.Cache
	logger      *slog.Logger
}

// Option configures a Handler.
type Option func(*Handler)

// WithMaxBodyBytes limits the size of request bodies. The default is 1 MiB.
// Zero is a limit of zero bytes, refusing every non-empty body, not the
// absence of one -- unlike gqlws.WithReadLimit, where zero is no limit.
func WithMaxBodyBytes(n int64) Option { return func(h *Handler) { h.maxBody = n } }

// WithBatching accepts JSON arrays of requests with at most maxEntries entries,
// executed sequentially. Batching is disabled by default.
func WithBatching(maxEntries int) Option { return func(h *Handler) { h.batchMax = maxEntries } }

// WithCSRFPrevention controls the check that rejects requests a browser could
// send cross-origin without a CORS preflight. When enabled (the default),
// such requests must carry one of the given headers, or DefaultCSRFHeaders
// when none are given.
func WithCSRFPrevention(enabled bool, headers ...string) Option {
	return func(h *Handler) {
		h.csrf = enabled
		if len(headers) > 0 {
			h.csrfHeaders = slices.Clone(headers)
		}
	}
}

// WithPersistedQueries enables automatic persisted queries backed by cache,
// for example apq.NewCache(1000). Disabled by default.
func WithPersistedQueries(cache apq.Cache) Option { return func(h *Handler) { h.apq = cache } }

// WithLogger sets the logger for transport-level failures such as write
// errors. The default is slog.Default.
func WithLogger(l *slog.Logger) Option { return func(h *Handler) { h.logger = l } }

// New creates a handler executing requests with exec.
func New(exec *graphql.Executor, opts ...Option) *Handler {
	h := &Handler{
		exec:        exec,
		maxBody:     1 << 20,
		csrf:        true,
		csrfHeaders: slices.Clone(DefaultCSRFHeaders),
	}
	for _, o := range opts {
		o(h)
	}
	if h.logger == nil {
		h.logger = slog.Default()
	}
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer here is chosen by Accept: the media type, and with it the
	// status of a request error. A cache keyed on the URL alone would hand one
	// client the answer negotiated for another.
	w.Header().Add("Vary", "Accept")
	mediaType, ok := httpreq.Negotiate(httpreq.Accept(r.Header))
	if !ok {
		h.writeError(w, mediaType, http.StatusNotAcceptable, "Accept header does not allow %s or %s.", MediaTypeGraphQLResponse, MediaTypeJSON)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		h.writeError(w, mediaType, http.StatusMethodNotAllowed, "Method %s is not allowed; use GET or POST.", r.Method)
		return
	}

	src := httpreq.FromRequest(w, r)

	var ct httpreq.ContentType
	if h.csrf && httpreq.Forgeable(src, &ct, h.csrfHeaders) {
		h.writeError(w, mediaType, http.StatusForbidden,
			"This request could be forged cross-site. Send a non-simple Content-Type or one of the headers %s.", strings.Join(h.csrfHeaders, ", "))
		return
	}

	var (
		reqs     []*graphql.Request
		batch    bool
		resolved bool
	)
	switch r.Method {
	case http.MethodGet:
		req, err := httpreq.ParseGET(src, h.apq != nil)
		if err != nil {
			h.writeError(w, mediaType, http.StatusBadRequest, "%v", err)
			return
		}
		if resp := h.resolvePersisted(req); resp != nil {
			h.writeGraphQLError(w, mediaType, resp)
			return
		}
		if req.Query == "" {
			h.writeError(w, mediaType, http.StatusBadRequest, "%v", httpreq.ErrMissingQueryParam)
			return
		}
		// Refused here, before any interceptor runs, on the text as received.
		// QueryOnly, which ParseGET set, has the executor refuse again on the
		// operation it is about to run, which is a different one when a
		// RequestInterceptor replaced the text. Neither check covers for the
		// other: without this one a plain GET mutation reaches every request
		// interceptor first, and without that one a swapped-in mutation
		// executes.
		kind, kerr := h.exec.OperationKind(req.Query, req.OperationName)
		if kerr == nil && kind != ast.Query {
			h.refuseOverGET(w, mediaType, kind)
			return
		}
		reqs = []*graphql.Request{req}
		// Resolved above, before the kind check; resolving again would
		// present the resolved text to a safelist, which refuses text.
		resolved = true
	case http.MethodPost:
		var status int
		var err error
		reqs, batch, status, err = h.parsePOST(src, &ct)
		if err != nil {
			h.writeError(w, mediaType, status, "%v", err)
			return
		}
	}

	ctx := r.Context()
	if !batch {
		resp, malformed := h.execute(ctx, reqs[0], resolved)
		if reqs[0].QueryOnly && httpreq.QueryOnlyRefused(resp) {
			h.refuseOverGET(w, mediaType, ast.Mutation)
			return
		}
		status := http.StatusOK
		switch {
		case malformed:
			status = http.StatusBadRequest
		case mediaType == MediaTypeGraphQLResponse && resp.HasRequestErrors() && !apq.IsRetryHandshake(resp):
			status = httpreq.ErrorStatus(resp)
		}
		h.writeResponse(w, mediaType, status, func(out io.Writer) error {
			_, err := resp.WriteTo(out)
			return err
		})
		resp.Release()
		return
	}

	// Batches are always 200: each entry carries its own errors.
	h.writeResponse(w, mediaType, http.StatusOK, func(out io.Writer) error {
		return httpreq.WriteBatch(out, len(reqs), func(i int, entry io.Writer) error {
			resp, _ := h.execute(ctx, reqs[i], false)
			defer resp.Release()
			_, err := resp.WriteTo(entry)
			return err
		}, func(i int, err error) {
			h.logger.Warn("gqlhttp: serializing batch entry", "entry", i, "error", err)
		})
	})
}

// refuseOverGET answers a GET that named anything but a query. RFC 9110
// requires Allow on a 405, and it names POST alone although this URL serves
// GET: POST is the method that would take the operation refused, and listing
// GET would invite the client to send the same request again. graphql-http
// answers this refusal the same way.
func (h *Handler) refuseOverGET(w http.ResponseWriter, mediaType string, kind ast.Operation) {
	w.Header().Set("Allow", http.MethodPost)
	h.writeError(w, mediaType, http.StatusMethodNotAllowed, "%v", httpreq.NotQueryOverGET(kind))
}

// execute resolves a persisted query, if enabled, and runs the request. The
// second result marks a malformed request rather than a GraphQL request error:
// a body carrying no query never became an operation, so it is 400 whatever
// media type was negotiated, the same answer graphql-http gives and the same
// one httpreq composes when persisted queries are off and the missing query is
// caught while parsing. resolved says the caller already resolved it.
func (h *Handler) execute(ctx context.Context, req *graphql.Request, resolved bool) (*graphql.Response, bool) {
	if !resolved {
		if resp := h.resolvePersisted(req); resp != nil {
			return resp, false
		}
	}
	if req.Query == "" {
		return &graphql.Response{Errors: []*graphql.Error{graphql.Errorf("%v", httpreq.ErrMissingQuery)}}, true
	}
	return h.exec.Execute(ctx, req), false
}

func (h *Handler) resolvePersisted(req *graphql.Request) *graphql.Response {
	if h.apq == nil {
		return nil
	}
	return apq.Resolve(h.apq, req)
}

// writeGraphQLError sends a response carrying only errors, with the status the
// negotiated media type calls for: a client sending application/json gets 200.
// A persisted-query retry handshake is 200 under both media types, because the
// client has to read it and retry rather than report a failed request.
func (h *Handler) writeGraphQLError(w http.ResponseWriter, mediaType string, resp *graphql.Response) {
	status := http.StatusOK
	if mediaType == MediaTypeGraphQLResponse && resp.HasRequestErrors() && !apq.IsRetryHandshake(resp) {
		status = httpreq.ErrorStatus(resp)
	}
	h.writeResponse(w, mediaType, status, func(out io.Writer) error {
		_, err := resp.WriteTo(out)
		return err
	})
}

// parsePOST reads and decodes the body. The returned status applies when err
// is non-nil.
func (h *Handler) parsePOST(src httpreq.Source, ct *httpreq.ContentType) (reqs []*graphql.Request, batch bool, status int, err error) {
	if err := httpreq.RequireJSONBody(src, ct); err != nil {
		return nil, false, http.StatusUnsupportedMediaType, err
	}

	body, status, err := httpreq.ReadBody(src, h.maxBody)
	if err != nil {
		return nil, false, status, err
	}

	trimmed := httpreq.TrimJSONSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if h.batchMax <= 0 {
			return nil, false, http.StatusBadRequest, errors.New("batching is not enabled on this server.")
		}
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, false, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err)
		}
		if len(items) > h.batchMax {
			return nil, false, http.StatusBadRequest, fmt.Errorf("batch of %d exceeds the limit of %d.", len(items), h.batchMax)
		}
		reqs = make([]*graphql.Request, 0, len(items))
		for i, item := range items {
			req, err := httpreq.Decode(item, h.apq != nil)
			if err != nil {
				return nil, false, http.StatusBadRequest, fmt.Errorf("batch entry %d: %w", i, err)
			}
			reqs = append(reqs, req)
		}
		return reqs, true, 0, nil
	}

	req, err := httpreq.Decode(trimmed, h.apq != nil)
	if err != nil {
		return nil, false, http.StatusBadRequest, err
	}
	return []*graphql.Request{req}, false, 0, nil
}

func (h *Handler) writeResponse(w http.ResponseWriter, mediaType string, status int, write func(io.Writer) error) {
	w.Header().Set("Content-Type", mediaType+"; charset=utf-8")
	w.WriteHeader(status)
	wroteNothing, err := httpreq.WriteBody(w, write)
	if err == nil {
		return
	}
	h.logger.Warn("gqlhttp: writing response", "error", err)
	if wroteNothing {
		// The status is already on the wire and cannot be taken back, but the
		// body is still empty: an empty 200 is indistinguishable from success.
		_, _ = io.WriteString(w, httpreq.FallbackBody)
	}
}

// writeError sends a transport-level error as a GraphQL response envelope.
func (h *Handler) writeError(w http.ResponseWriter, mediaType string, status int, format string, args ...any) {
	resp := &graphql.Response{Errors: []*graphql.Error{graphql.Errorf(format, args...)}}
	h.writeResponse(w, mediaType, status, func(out io.Writer) error {
		_, err := resp.WriteTo(out)
		return err
	})
}
