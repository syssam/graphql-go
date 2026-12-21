// Package gqlfiber serves GraphQL through Fiber v3.
//
// Fiber is built on fasthttp, not net/http, so this is a native
// implementation rather than a wrapper: requests are parsed through the rules
// in internal/httpreq and responses are written straight into the fasthttp
// response buffer.
//
// Routing a request through middleware/adaptor instead costs 22 allocations
// per request in-process and 26 end to end -- very nearly the whole of what
// fasthttp was saving over net/http, which is all 26 of it on a small response
// and 26 of 30 on a 100-user list. Rebuilding the synthetic *http.Request
// accounts for 8 of the 22; half of them are the io.Pipe, channels and
// goroutine the adaptor sets up per request so that it can react to a Flush or
// a Hijack that a GraphQL response never performs. The adaptor also cannot
// carry a WebSocket at all, and hands the wrapped handler a request context
// that does not cancel when the client disconnects. See docs/benchmarks.md for
// the measurement and its caveats.
//
// The handlers from New and SSE never return an error, because by the time
// anything can go wrong a GraphQL response envelope is already on the wire
// and handing Fiber an error would invite the application's error handler to
// write a second body over it. WS is the exception: a refused upgrade -- a
// plain HTTP request, or an unauthorized Origin -- is rejected before any
// GraphQL response exists, so there is nothing to protect and the refusal is
// Fiber's own (fiber.ErrUpgradeRequired, or a 403), shaped like every other
// rejected request in the application.
//
// The body limit is the one place where an option means something different
// here than under net/http: see WithMaxBodyBytes.
package gqlfiber

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"

	graphql "github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/ext/apq"
	"github.com/syssam/graphql-go/internal/gqlwsproto"
	"github.com/syssam/graphql-go/internal/httpreq"
	"github.com/syssam/graphql-go/transport/drain"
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

// ConnectFunc authenticates a WebSocket connection from its connection_init
// payload. The returned context is the parent of every operation on that
// connection, so a token decoded here is available to every resolver.
// Returning an error closes the connection with StatusForbidden.
type ConnectFunc = gqlwsproto.ConnectFunc

// config holds the settings of every constructor in this package.
type config struct {
	maxBody     int64
	batchMax    int
	csrf        bool
	csrfHeaders []string
	apq         apq.Cache

	keepAlive    time.Duration
	maxStreamAge time.Duration

	initTimeout  time.Duration
	pingInterval time.Duration
	maxSubs      int
	readLimit    int64
	writeTimeout time.Duration
	onConnect    ConnectFunc

	maxAge      time.Duration
	maxAgeGrace time.Duration
	maxIdle     time.Duration

	originPatterns     []string
	insecureSkipOrigin bool

	logger *slog.Logger
	drain  *drain.Drain
}

// HTTPOption configures New.
//
// The three option types are closed: each has one unexported method, so only
// this package can implement them, and an option a transport has no use for
// does not compile there -- WithPingInterval passed to New is a type error,
// as it is with gqlhttp. An option that applies to several transports returns
// a type implementing each of their interfaces: RequestOption, StreamOption or
// CommonOption.
type HTTPOption interface{ applyHTTP(*config) }

// SSEOption configures SSE. See HTTPOption.
type SSEOption interface{ applySSE(*config) }

// WSOption configures WS. See HTTPOption.
type WSOption interface{ applyWS(*config) }

// RequestOption is an option of the two handlers that read a request body,
// New and SSE.
type RequestOption struct{ f func(*config) }

// StreamOption is an option of the two long-lived transports, SSE and WS.
type StreamOption struct{ f func(*config) }

// CommonOption is an option of every constructor in this package.
type CommonOption struct{ f func(*config) }

type (
	httpOption func(*config)
	sseOption  func(*config)
	wsOption   func(*config)
)

func (o httpOption) applyHTTP(c *config) { o(c) }
func (o sseOption) applySSE(c *config)   { o(c) }
func (o wsOption) applyWS(c *config)     { o(c) }

// A zero RequestOption, StreamOption or CommonOption, the only kind a caller
// can write by hand, does nothing.
func (o RequestOption) apply(c *config) {
	if o.f != nil {
		o.f(c)
	}
}

func (o RequestOption) applyHTTP(c *config) { o.apply(c) }
func (o RequestOption) applySSE(c *config)  { o.apply(c) }

func (o StreamOption) applySSE(c *config) {
	if o.f != nil {
		o.f(c)
	}
}
func (o StreamOption) applyWS(c *config) { o.applySSE(c) }

func (o CommonOption) applyHTTP(c *config) {
	if o.f != nil {
		o.f(c)
	}
}
func (o CommonOption) applySSE(c *config) { o.applyHTTP(c) }
func (o CommonOption) applyWS(c *config)  { o.applyHTTP(c) }

// WithMaxBodyBytes limits the size of request bodies. The default is 1 MiB.
// Zero is a limit of zero bytes, refusing every non-empty body, not the
// absence of one -- unlike WithReadLimit, where zero is no limit.
//
// Unlike its gqlhttp namesake this does not bound the wire read, unless
// fiber.Config.StreamRequestBody is set. Otherwise fasthttp has already read
// the whole body before a handler runs, so n is checked against a body that
// is by then fully in memory. fiber.Config.BodyLimit is what bounds the read
// from the socket, at 4 MiB by default -- set the two together, or a hardened
// n here promises a bound the server does not have. A streamed body is read
// under the smaller of n and BodyLimit, and a body over either is answered
// 413 by this package.
// The body is read as sent: a Content-Encoding one is not decompressed, as it
// is not by gqlhttp.
func WithMaxBodyBytes(n int64) RequestOption {
	return RequestOption{f: func(c *config) { c.maxBody = n }}
}

// WithBatching accepts JSON arrays of requests with at most maxEntries entries,
// executed sequentially. Batching is disabled by default.
func WithBatching(maxEntries int) HTTPOption {
	return httpOption(func(c *config) { c.batchMax = maxEntries })
}

// WithCSRFPrevention controls the check that rejects requests a browser could
// send cross-origin without a CORS preflight. When enabled (the default),
// such requests must carry one of the given headers, or DefaultCSRFHeaders
// when none are given.
func WithCSRFPrevention(enabled bool, headers ...string) RequestOption {
	return RequestOption{f: func(c *config) {
		c.csrf = enabled
		if len(headers) > 0 {
			c.csrfHeaders = slices.Clone(headers)
		}
	}}
}

// resolvePersisted adapts the cache to the WebSocket protocol's hook, and
// returns nil when no cache is configured so the protocol pays nothing.
func (c *config) resolvePersisted() func(*graphql.Request) (*graphql.Response, bool) {
	if c.apq == nil {
		return nil
	}
	return func(r *graphql.Request) (*graphql.Response, bool) {
		resp := apq.Resolve(c.apq, r)
		return resp, apq.IsRetryHandshake(resp)
	}
}

// WithPersistedQueries enables automatic persisted queries backed by cache,
// for example apq.NewCache(1000). Disabled by default. It applies to
// New, SSE and WS alike. On WS a miss on a subscribe message reaches the
// client as an ordinary result carrying PersistedQueryNotFound,
// so it retries with the full query text.
func WithPersistedQueries(cache apq.Cache) CommonOption {
	return CommonOption{f: func(c *config) { c.apq = cache }}
}

// WithKeepAlive sets how often a comment line is sent on an idle SSE stream,
// so that proxies and load balancers do not treat a quiet subscription as a
// dead connection. The default is 15s; zero disables it.
func WithKeepAlive(d time.Duration) SSEOption { return sseOption(func(c *config) { c.keepAlive = d }) }

// WithMaxStreamAge ends an SSE subscription stream after d, give or take 10%
// so that streams opened together do not all end together, without a
// complete event -- so the client reconnects rather than treating the
// subscription as finished for good. It does not apply to a single-result
// query or mutation, however long that takes. Zero means no limit, the default.
func WithMaxStreamAge(d time.Duration) SSEOption {
	return sseOption(func(c *config) { c.maxStreamAge = d })
}

// WithInitTimeout bounds how long a WebSocket client may take to send
// connection_init before the connection is closed. The default is 10s; zero
// disables it.
func WithInitTimeout(d time.Duration) WSOption {
	return wsOption(func(c *config) { c.initTimeout = d })
}

// WithPingInterval sets how often the server sends a protocol ping on an idle
// WebSocket connection, so that a subscription producing nothing is
// distinguishable from a dead peer. The default is 20s; zero disables it.
func WithPingInterval(d time.Duration) WSOption {
	return wsOption(func(c *config) { c.pingInterval = d })
}

// WithMaxSubscriptions caps the operations one WebSocket connection may run
// at once. Beyond the cap a subscribe is answered with an error message and
// the connection stays open. The default is 100; zero means unlimited.
//
// An operation the client has completed keeps its place until it has stopped,
// which is when its resolvers return. One subscribed meanwhile is accepted and
// waits for that place, so completing and resubscribing cannot run more than
// the cap at a time.
func WithMaxSubscriptions(n int) WSOption { return wsOption(func(c *config) { c.maxSubs = n }) }

// WithReadLimit caps the size of a single WebSocket client message. The
// default is 1 MiB; zero or less means no limit, as it does on gqlws.
func WithReadLimit(n int64) WSOption { return wsOption(func(c *config) { c.readLimit = n }) }

// WithWriteTimeout bounds how long one WebSocket write may take before the
// connection is torn down. The default is 10s; zero disables it.
//
// fasthttp/websocket accepts no context per message, so a deadline is the
// only bound available; gqlws.WithWriteTimeout is the same bound expressed
// as a context. It is deliberately not derived from
// WithPingInterval: a ping asks whether the peer is alive, a write deadline
// whether it is accepting bytes, and a peer can answer pings while its
// receive window stays full. Because gqlwsproto serializes writes, one peer
// stalled here blocks every subscription sharing its connection.
//
// It also bounds the handshake: the 101 response is a write to the same peer
// asking the same question, so it is held to the same deadline.
//
// On an SSE stream it bounds each write the same way, for the same peer: one
// that stops reading parks the stream in a write where it sees neither a
// drain nor its context. That is every stream SSE opens, a query's or a
// mutation's single result included, and a large payload is written in pieces
// with the deadline set again before each, so a slow reader of a large
// response is not cut off for being slow.
func WithWriteTimeout(d time.Duration) StreamOption {
	return StreamOption{f: func(c *config) { c.writeTimeout = d }}
}

// WithOriginPatterns authorizes cross-origin WebSocket connections from hosts
// matching these patterns, which are matched with path.Match against the
// Origin's host, case-insensitively; a pattern containing "://" is matched
// against scheme and host instead. The request host is always authorized, so
// same-origin clients need no configuration.
func WithOriginPatterns(patterns ...string) WSOption {
	return wsOption(func(c *config) { c.originPatterns = patterns })
}

// WithInsecureSkipOriginCheck disables origin verification for WebSocket
// upgrades. A browser can then open a connection from any site, carrying the
// user's cookies, with no CORS preflight in the way; prefer
// WithOriginPatterns.
func WithInsecureSkipOriginCheck() WSOption {
	return wsOption(func(c *config) { c.insecureSkipOrigin = true })
}

// WithOnConnect registers the authentication hook run on connection_init.
func WithOnConnect(fn ConnectFunc) WSOption { return wsOption(func(c *config) { c.onConnect = fn }) }

// WithLogger sets the logger for transport-level failures such as write
// errors. The default is slog.Default.
func WithLogger(l *slog.Logger) CommonOption {
	return CommonOption{f: func(c *config) { c.logger = l }}
}

// WithDrain registers WebSocket connections and SSE subscription streams with
// d, so d.Shutdown winds them down as gqlws.WithDrain and gqlsse.WithDrain do.
// New does not take it: Fiber's own Shutdown already waits for a plain
// HTTP request.
func WithDrain(d *drain.Drain) StreamOption { return StreamOption{f: func(c *config) { c.drain = d }} }

// WithMaxConnectionAge drains a WebSocket connection once it has been open
// this long, give or take 10% so that connections opened together do not
// drain together: new operations are refused, subscriptions end without
// complete, queries and mutations in flight finish, and the connection
// closes with StatusGoingAway. It lets a load balancer spread long-lived
// connections again. grace, when positive, bounds how long the drain waits
// for those operations before closing anyway; zero waits for them. Zero age
// means no limit, the default. An operation sent while that drain waits gets a
// terminal error rather than a retry, which with a long-running query in
// flight happens on every rotation, not only at shutdown.
func WithMaxConnectionAge(age, grace time.Duration) WSOption {
	return wsOption(func(c *config) { c.maxAge, c.maxAgeGrace = age, grace })
}

// WithMaxConnectionIdle closes a WebSocket connection with
// StatusNormalClosure once it has had no operation in flight for this long,
// counted from the handshake or from the last operation ending.
// Subscriptions count as in flight; pings do not. Zero means no limit, the
// default.
func WithMaxConnectionIdle(d time.Duration) WSOption {
	return wsOption(func(c *config) { c.maxIdle = d })
}

// defaultConfig holds the defaults shared by every constructor here, which
// are the defaults of gqlhttp, gqlsse and gqlws.
func defaultConfig() *config {
	return &config{
		maxBody:      1 << 20,
		csrf:         true,
		csrfHeaders:  slices.Clone(DefaultCSRFHeaders),
		keepAlive:    15 * time.Second,
		initTimeout:  10 * time.Second,
		pingInterval: 20 * time.Second,
		maxSubs:      100,
		readLimit:    1 << 20,
		writeTimeout: 10 * time.Second,
	}
}

// newConfig applies opts over defaultConfig, each through apply: one of
// HTTPOption.applyHTTP, SSEOption.applySSE or WSOption.applyWS.
func newConfig[O any](apply func(O, *config), opts []O) *config {
	c := defaultConfig()
	for _, o := range opts {
		apply(o, c)
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	return c
}

// requestContext derives a cancellable context for one request.
//
// Fiber's Ctx documents itself as a context that can never be cancelled: its
// Done() is always nil. The executor uses cancellation for teardown --
// Subscribe's channel closes on it, and in-flight resolvers unwind through it
// -- so handing it Fiber's own context would leave a cancelled operation's
// goroutines with nothing to unwind them.
//
// What this cancels on is the handler returning, not the client
// disconnecting: Context() is context.Background() unless a middleware set
// one, so it carries no disconnect signal. A streaming transport learns the
// client left from its own read or write failing, and calls cancel then; this
// helper only guarantees that the operation is torn down by the time the
// handler is done.
//
// The parent is Context() rather than RequestCtx() so that values a
// middleware attached with SetContext reach the resolvers, and so that
// nothing holds a pooled *fasthttp.RequestCtx past the handler.
func requestContext(c fiber.Ctx) (context.Context, context.CancelFunc) {
	return context.WithCancel(c.Context())
}
