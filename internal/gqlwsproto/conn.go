package gqlwsproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vektah/gqlparser/v2/ast"

	"github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/internal/jitter"
)

// Serve runs the protocol over sock until the connection ends. ctx is the
// connection's context, not any request's: the connection outlives the
// handshake.
func Serve(ctx context.Context, sock Socket, cfg Config) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	streams, stopStreams := context.WithCancel(context.Background())
	defer stopStreams()

	c := &conn{
		cfg:         cfg,
		sock:        sock,
		ctx:         ctx,
		cancel:      cancel,
		life:        ctx,
		cancelLife:  cancel,
		subs:        make(map[string]*operation),
		streams:     streams,
		stopStreams: stopStreams,
	}
	if cfg.MaxSubs > 0 {
		c.slots = make(chan struct{}, cfg.MaxSubs)
	}
	var aged <-chan time.Time
	if cfg.MaxConnectionAge > 0 {
		t := time.NewTimer(jitter.Spread(cfg.MaxConnectionAge))
		defer t.Stop()
		aged = t.C
	}
	served, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		c.watch(parent, served, aged)
	}()
	// Deferred so that a panic out of serve -- a panicking OnConnect, which
	// net/http recovers -- still releases the watcher instead of leaving it
	// parked until the caller's context ends.
	defer func() {
		close(served)
		// The watcher may still owe the socket its 1001 close; returning first
		// would let the driver's own teardown race it. No test catches this
		// deterministically (removing the wait failed 3 of 50 runs), so keep it
		// on this reasoning rather than on a green suite.
		<-watched
	}()
	c.serve()
}

// watch ends the connection from outside the read loop, which is the only way
// to reach a Read that ignores its context. It watches parent rather than the
// connection's own context, which Serve cancels on its way out: only a cancel
// from the caller -- a drain giving up -- should close the socket.
func (c *conn) watch(parent context.Context, served <-chan struct{}, aged <-chan time.Time) {
	select {
	case <-c.cfg.Closing:
		c.drain(parent, served, "The server is shutting down.", nil)
	case <-aged:
		var grace <-chan time.Time
		if g := c.cfg.MaxConnectionAgeGrace; g > 0 {
			t := time.NewTimer(g)
			defer t.Stop()
			grace = t.C
		}
		c.drain(parent, served, "The connection has reached its maximum age.", grace)
	case <-parent.Done():
		c.close(StatusGoingAway, "Going away")
	case <-served:
		// No read is cancellable, so a cancel never ends the read loop by
		// itself. But the loop can end for its own reason -- the client
		// leaving, a pong that failed to write -- as the caller cancels, and
		// select picks between ready cases at random. The re-check keeps the
		// outcome off that draw: a caller's cancel always attempts 1001, which
		// on a socket already gone costs only a debug log.
		if parent.Err() != nil {
			c.close(StatusGoingAway, "Going away")
		}
	}
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// drain refuses new operations, ends subscriptions, waits for the rest, and
// closes. The close is what ends the read loop.
//
// A drain that gives up cancels parent, and by then this goroutine is parked
// here rather than in watch's select, so the wait must watch parent too: an
// operation that ignores cancellation would otherwise hold the socket open
// for as long as it runs.
func (c *conn) drain(parent context.Context, served <-chan struct{}, reason string, grace <-chan time.Time) {
	c.mu.Lock()
	c.draining = true
	c.drainReason = reason
	c.mu.Unlock()
	c.stopStreams()
	waited := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-parent.Done():
		c.close(StatusGoingAway, "Going away")
		return
	case <-grace:
		c.close(StatusGoingAway, "Going away")
		return
	}
	select {
	case <-served:
		return // the connection ended on its own meanwhile
	default:
	}
	c.close(StatusGoingAway, "Going away")
}

// conn is one WebSocket connection. Operations run on their own goroutines so
// that the read loop stays responsive: a client must be able to send complete
// to cancel a subscription that is producing continuously.
type conn struct {
	cfg    Config
	sock   Socket
	ctx    context.Context
	cancel context.CancelFunc
	// life is the connection's own lifetime, Serve's context, and every
	// write runs under it. ctx becomes the OnConnect hook's context after the
	// handshake, and that one can end on its own -- a token expiring -- which
	// must reach the client as a 1001 close. coder/websocket drops the socket
	// without a close frame when a write's context is cancelled mid-write, so
	// a write under ctx racing the expiry turned that 1001 into an abnormal
	// closure (TestHookExpiryCancelsNoWrite).
	life context.Context
	// cancelLife ends life. Only teardown calls it, after every operation has
	// finished, to release a ping write stalled on a dead peer.
	cancelLife context.CancelFunc

	// stopOnDone unregisters the close that fires when the connection context
	// ends; nil until the handshake succeeds.
	stopOnDone func() bool

	writeMu sync.Mutex

	mu   sync.Mutex
	subs map[string]*operation

	// draining is set under mu, beside every wg.Add, so an operation either
	// starts before the drain waits or is refused.
	draining bool

	// drainReason is what a refused operation is told; set with draining.
	drainReason string

	// idle closes the connection once it has had no operation in flight for
	// MaxConnectionIdle; nil without that limit. Stopped and reset under mu.
	idle *time.Timer

	// idleDeadline is when the idle timer is next due; set under mu wherever
	// it is armed, so a callback that fired before a Reset can tell.
	idleDeadline time.Time

	// streams parents every subscription and is cancelled by the drain;
	// queries and mutations do not derive from it, so they run to the end.
	streams     context.Context
	stopStreams context.CancelFunc

	// slots holds one token per operation running, MaxSubs of them; nil
	// without that limit. subs cannot count this: a complete gives an id back
	// at once, while the operation it named runs until its resolvers return.
	slots chan struct{}

	wg sync.WaitGroup

	// pinged is closed when the ping goroutine has returned; nil when there
	// is none. Not in wg: a drain waits on wg for operations, and the pings
	// run for as long as the connection does.
	pinged chan struct{}
}

func (c *conn) serve() {
	if !c.handshake() {
		return
	}
	defer func() {
		// Teardown deletes every operation; marking draining first keeps
		// those deletions from re-arming the idle timer. No test covers this:
		// without it the timer can still fire after serve returns, and its
		// close on a socket already gone costs only a debug log.
		c.mu.Lock()
		c.draining = true
		if c.idle != nil {
			c.idle.Stop()
		}
		c.mu.Unlock()
		// First, so cancelAll's own cancel does not send 1001 on a
		// connection that is already ending for some other reason.
		c.stopOnDone()
		c.cancelAll()
		c.wg.Wait()
		// The ping goroutine writes too, and the drivers close the descriptor
		// the moment Serve returns. It is waited for here rather than in
		// stopPing, which runs first. Its write runs under life, which the
		// handshake does not replace and cancelAll does not reach, so life is
		// cancelled first: a ping stalled on a half-closed socket otherwise
		// held Serve for the driver's write timeout, or forever with none.
		// Every operation has finished by now, so nothing else writes under
		// it.
		c.cancelLife()
		if c.pinged != nil {
			<-c.pinged
		}
	}()

	stopPing := c.startPings()
	defer stopPing()

	for {
		msg, err := c.read(c.ctx)
		if err != nil {
			// A read failure is the end of the connection: either the client
			// closed it or the frame was unusable, and close already ran.
			return
		}
		if !c.dispatch(msg) {
			return
		}
	}
}

// handshake runs the connection_init exchange. It reports whether the
// connection is established; on failure it has already closed.
func (c *conn) handshake() bool {
	// The timeout closes the connection rather than bounding the read: a read
	// aborted by its own context leaves coder/websocket no way to send a close
	// frame, so the client would see an abnormal closure instead of 4408.
	//
	// Zero disables it, as zero does for every other limit here:
	// time.AfterFunc(0, ...) would fire at once and close every connection.
	var deadline *initDeadline
	if c.cfg.InitTimeout > 0 {
		deadline = newInitDeadline(c.cfg.InitTimeout, func() {
			c.close(StatusInitTimeout, "Connection initialisation timeout")
		})
		defer deadline.stop()
	}

	ctx := c.ctx
	for {
		msg, err := c.read(ctx)
		if err != nil {
			return false
		}
		switch msg.Type {
		case TypeConnectionInit:
			opCtx := c.ctx
			if c.cfg.OnConnect != nil {
				hookCtx := c.ctx
				if c.cfg.DecorateContext != nil {
					hookCtx = c.cfg.DecorateContext(c.ctx)
				}
				next, cerr := c.cfg.OnConnect(hookCtx, msg.Payload)
				if cerr != nil {
					c.close(StatusForbidden, cerr.Error())
					return false
				}
				if next != nil {
					opCtx = next
					if c.cfg.ClearContext != nil {
						opCtx = c.cfg.ClearContext(next)
					}
				}
			}
			// Decided before the ack is written, not when handshake returns:
			// a timer firing in between -- while the ack write blocks on a
			// slow client, say -- closed an authenticated connection 4408.
			// And a timer that already fired, during a slow OnConnect, has
			// closed the socket, so there is no connection to acknowledge.
			if !deadline.ack() {
				return false
			}
			// The hook's context parents every operation, so a token decoded
			// there reaches every resolver on this connection.
			c.ctx, c.cancel = context.WithCancel(opCtx)
			if err := c.write(c.life, OutMessage{Type: TypeConnectionAck}); err != nil {
				c.cancel()
				return false
			}
			// A hook's context can end on its own, as an expiring token would.
			// No read is cancellable, so without this the client would sit on
			// an open socket that neither pings nor serves operations. 1001
			// makes graphql-ws clients retry, and so re-authenticate.
			// Registered only after the ack, so no handshake failure leaves it
			// behind for serve's defer to miss.
			c.stopOnDone = context.AfterFunc(c.ctx, func() {
				c.close(StatusGoingAway, "Going away")
			})
			if d := c.cfg.MaxConnectionIdle; d > 0 {
				c.mu.Lock()
				c.idleDeadline = time.Now().Add(d)
				c.idle = time.AfterFunc(d, c.closeIfIdle)
				c.mu.Unlock()
			}
			return true
		case TypePing:
			if err := c.write(ctx, OutMessage{Type: TypePong, Payload: msg.Payload}); err != nil {
				return false
			}
		case TypePong:
			// Unsolicited pongs are allowed and carry no state.
		default:
			c.close(StatusUnauthorized, "Unauthorized")
			return false
		}
	}
}

// initDeadline is the connection_init timeout. Stopping the timer is not
// enough on its own: Stop cannot recall a callback that has already started,
// so the callback and the ack decide under one lock which of them won.
type initDeadline struct {
	mu      sync.Mutex
	acked   bool
	expired bool
	timer   *time.Timer
}

func newInitDeadline(d time.Duration, expire func()) *initDeadline {
	g := &initDeadline{}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.timer = time.AfterFunc(d, func() { g.fire(expire) })
	return g
}

// fire runs expire unless the connection was acknowledged first. expire runs
// under mu so an ack cannot slip in between the check and the close.
func (g *initDeadline) fire(expire func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.acked {
		return
	}
	g.expired = true
	expire()
}

// ack reports whether the connection may be acknowledged, and if so makes
// the timeout a no-op from here on. A nil deadline (no timeout) always may.
func (g *initDeadline) ack() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.expired {
		return false
	}
	g.acked = true
	g.timer.Stop()
	return true
}

func (g *initDeadline) stop() { g.timer.Stop() }

// dispatch handles one post-handshake message, reporting whether the
// connection should continue.
func (c *conn) dispatch(msg InMessage) bool {
	switch msg.Type {
	case TypePing:
		return c.write(c.life, OutMessage{Type: TypePong, Payload: msg.Payload}) == nil
	case TypePong:
		return true
	case TypeConnectionInit:
		c.close(StatusTooManyInitRequests, "Too many initialisation requests")
		return false
	case TypeSubscribe:
		return c.subscribe(msg)
	case TypeComplete:
		// The client is unsubscribing. The protocol has no acknowledgement:
		// a complete travels in each direction independently.
		c.stop(msg.ID)
		return true
	default:
		c.close(StatusBadRequest, fmt.Sprintf("Invalid message type %q", msg.Type))
		return false
	}
}

// operation is one running subscribe. The protocol names it by an id the
// client may reuse the moment it has completed it, while the goroutine serving
// the first use is still running, so everything that goroutine does to the id
// afterwards is checked against the operation that registered it: retiring an
// id by name alone deleted whichever operation held it now.
type operation struct {
	cancel context.CancelFunc
}

func (c *conn) subscribe(msg InMessage) bool {
	if msg.ID == "" {
		c.close(StatusBadRequest, "Subscribe message is missing an id")
		return false
	}

	var payload SubscribePayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		c.close(StatusBadRequest, "Invalid subscribe payload")
		return false
	}
	// Before anything is resolved or answered for the id: a persisted-query
	// miss is sent as next and complete, and under a live id those would tell
	// the client its running subscription had ended. Only this loop registers
	// an id, so one that is free here is still free when it is registered.
	if c.holds(msg.ID) {
		c.close(StatusSubscriberExists, fmt.Sprintf("Subscriber for %s already exists", msg.ID))
		return false
	}
	req := &graphql.Request{
		Query:         payload.Query,
		OperationName: payload.OperationName,
		Variables:     payload.Variables,
		Extensions:    payload.Extensions,
	}
	// Resolved here, where the request is still being read rather than run,
	// which is where the HTTP handlers resolve it too. A miss returns before
	// the id is registered or a subscription slot is taken.
	if c.cfg.ResolvePersisted != nil {
		if resp, retry := c.cfg.ResolvePersisted(req); resp != nil {
			if !retry {
				// A refusal never ran, so it ends the operation the way a
				// request error from the executor does.
				c.finishWithErrors(nil, msg.ID, resp.Errors)
				return true
			}
			c.persistedResult(msg.ID, resp)
			return true
		}
	}

	// After resolution, which may be what supplies the text. Without this an
	// absent or null payload ran as an empty document and the client was told
	// "Must provide operation name if query contains multiple operations",
	// where the HTTP handlers answer the same request as a missing query. It
	// ends the operation, not the connection: the frame itself was well formed.
	if req.Query == "" {
		return c.writeError(msg.ID, graphql.Errorf("%s", errMissingQuery)) == nil
	}

	ctx, cancel := context.WithCancel(c.ctx)

	c.mu.Lock()
	// The watcher sets draining asynchronously, so a subscribe read just after
	// Closing closed would otherwise be accepted and then silently cancelled.
	// That window is too narrow to test deterministically (removing the
	// channel check failed 0 of 50 runs); keep it on this reasoning.
	if c.draining || closed(c.cfg.Closing) {
		reason := c.drainReason
		if !c.draining {
			reason = "The server is shutting down."
		}
		c.mu.Unlock()
		cancel()
		return c.writeError(msg.ID, graphql.Errorf("%s", reason)) == nil
	}
	// Over the cap the connection survives: one client asking for too much at
	// once is a fault of that operation, not of the connection.
	if c.cfg.MaxSubs > 0 && len(c.subs) >= c.cfg.MaxSubs {
		c.mu.Unlock()
		cancel()
		return c.writeError(msg.ID, graphql.Errorf("This connection allows at most %d operations at a time.", c.cfg.MaxSubs)) == nil
	}
	op := &operation{cancel: cancel}
	c.subs[msg.ID] = op
	// Redundant with closeIfIdle's own re-check under mu, on purpose: Stop is
	// too late for a timer that fired while this subscribe waited for the
	// lock, and the re-check is what catches that. Either alone keeps a busy
	// connection open, so breaking just this Stop leaves every test green;
	// breaking both fails TestMaxConnectionIdleWaitsForOperations.
	//
	// The re-check half is tested directly now (see closeIfIdle). This half
	// is not, and cannot be through behaviour: without it the timer fires, the
	// re-check sees a live subscription and returns, and nothing a client or
	// this package can observe differs. That is the reason it has no test, not
	// an oversight -- do not add one asserting on the timer's internal state,
	// which would pin the implementation without guarding anything.
	if c.idle != nil && len(c.subs) == 1 {
		c.idle.Stop()
	}
	c.wg.Add(1)
	c.mu.Unlock()

	go func() {
		defer c.wg.Done()
		defer cancel()
		// Not acquired means ctx ended first: the client completed the
		// operation, which retired it, or the connection is going.
		if !c.acquire(ctx) {
			return
		}
		defer c.release()
		c.run(ctx, op, msg.ID, req)
	}()
	return true
}

// holds reports whether id names an operation the client has not completed.
func (c *conn) holds(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.subs[id]
	return ok
}

// acquire takes a slot for an operation about to run, waiting for one when
// MaxSubs operations already hold theirs, and reports false if ctx ended
// first. An operation waits here only behind ones the client has completed
// and that have not stopped yet: at most MaxSubs ids are registered, so every
// other slot belongs to an id already given back. Waiting rather than refusing
// is what keeps "complete, then subscribe again under the same id" working at
// the cap, where the first operation's goroutine may not have left yet.
func (c *conn) acquire(ctx context.Context) bool {
	if c.slots == nil {
		return true
	}
	select {
	case c.slots <- struct{}{}:
		return true
	default:
	}
	select {
	case c.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *conn) release() {
	if c.slots != nil {
		<-c.slots
	}
}

// run executes one operation and streams its results.
func (c *conn) run(ctx context.Context, op *operation, id string, req *graphql.Request) {
	kind, kerr := c.cfg.Exec.OperationKind(req.Query, req.OperationName)
	if kerr != nil || kind != ast.Subscription {
		c.runOnce(ctx, op, id, req)
		return
	}

	// A subscription also ends when the connection drains; a query or
	// mutation above does not, so a client learns its result.
	ctx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	defer context.AfterFunc(c.streams, cancelStream)()
	events, err := c.cfg.Exec.Subscribe(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			// Accepted just before a drain and cancelled by it: a terminal
			// error here would tell the client not to resubscribe.
			return
		}
		if se, ok := errors.AsType[*graphql.SubscribeError](err); ok {
			c.finishWithErrors(op, id, se.Response.Errors)
			return
		}
		// Subscribe returns nothing but a *SubscribeError, whose errors have
		// been through the executor's presenter. Anything else has not, so its
		// text is logged and not sent.
		c.cfg.Logger.Warn("gqlwsproto: opening subscription", "id", id, "error", err)
		c.finishWithErrors(op, id, []*graphql.Error{internalError()})
		return
	}

	for resp := range events {
		// The protocol says nothing more may be sent for an id the client has
		// completed. Checking here narrows that to the one event that was
		// already mid-write, which no design can avoid.
		if ctx.Err() != nil {
			resp.Release()
			return
		}
		err := c.writeNext(id, resp)
		resp.Release()
		if err != nil {
			// Stop consuming so the executor's pump is not left producing
			// into a connection that can no longer take it; returning cancels
			// the operation.
			c.forget(op, id)
			return
		}
	}
	if ctx.Err() != nil {
		// Cancelled by a client complete or by the connection ending; the
		// protocol expects no further message for this id.
		return
	}
	c.finish(op, id, OutMessage{ID: id, Type: TypeComplete})
}

// persistedResult sends a persisted-query resolution as an ordinary result
// for the operation. Deliberately not through runOnce: that routes a response
// carrying request errors to finishWithErrors, and PersistedQueryNotFound
// reaching the client as an error message would end the operation for good
// where the protocol expects the client to retry with the full query text.
func (c *conn) persistedResult(id string, resp *graphql.Response) {
	if err := c.writeNext(id, resp); err != nil {
		return
	}
	// Through finish like every other terminal message, so a failed write is
	// logged rather than dropped. There is no operation to retire: a persisted
	// result returns before the id is ever registered.
	c.finish(nil, id, OutMessage{ID: id, Type: TypeComplete})
}

// runOnce serves a query or mutation as one next followed by complete.
func (c *conn) runOnce(ctx context.Context, op *operation, id string, req *graphql.Request) {
	resp := c.cfg.Exec.Execute(ctx, req)
	defer resp.Release()

	// Completed by the client while it ran, or the connection is ending. The
	// protocol expects nothing more for this id, and the client may already
	// have given it to another operation, which a result or an error sent now
	// would be read as belonging to.
	if ctx.Err() != nil {
		c.forget(op, id)
		return
	}
	// An operation that never ran is a protocol error, not a payload: the
	// spec reserves the error message for exactly this.
	if resp.HasRequestErrors() {
		c.finishWithErrors(op, id, resp.Errors)
		return
	}
	if err := c.writeNext(id, resp); err != nil {
		c.forget(op, id)
		return
	}
	if ctx.Err() != nil {
		return
	}
	c.finish(op, id, OutMessage{ID: id, Type: TypeComplete})
}

// finish sends a terminal message and retires the id, so that the client may
// immediately reuse it. An operation that no longer holds its id sends
// nothing: the client completed it, and a terminal message now would end
// whatever the client has started under that id since. op is nil for a
// message about an id that was never registered.
func (c *conn) finish(op *operation, id string, msg OutMessage) {
	if op != nil && !c.forget(op, id) {
		return
	}
	if err := c.write(c.life, msg); err != nil {
		c.cfg.Logger.Debug("gqlwsproto: writing terminal message", "id", id, "error", err)
	}
}

// finishWithErrors ends an operation with an error message, which the
// protocol treats as terminal: no complete follows it.
func (c *conn) finishWithErrors(op *operation, id string, errs []*graphql.Error) {
	payload, err := json.Marshal(errs)
	if err != nil {
		c.cfg.Logger.Warn("gqlwsproto: serializing errors", "id", id, "error", err)
		payload = []byte(`[{"message":"Internal server error."}]`)
	}
	c.finish(op, id, OutMessage{ID: id, Type: TypeError, Payload: payload})
}

func (c *conn) writeError(id string, e *graphql.Error) error {
	payload, err := json.Marshal([]*graphql.Error{e})
	if err != nil {
		return err
	}
	return c.write(c.life, OutMessage{ID: id, Type: TypeError, Payload: payload})
}

// fallbackPayload is what a next carries when the response it was for will
// not serialize: the envelope the HTTP and SSE handlers send for the same
// failure (httpreq.FallbackBody, repeated here because this package depends on
// nothing but the root one; TestTheFallbacksAreTheHTTPHandlers holds the two
// equal).
const fallbackPayload = `{"errors":[{"message":"internal system error"}]}`

// errMissingQuery refuses a subscribe that names no query once persisted
// queries have had their turn, in httpreq.ErrMissingQuery's words, repeated for
// the same reason and held equal by TestTheMissingQueryIsTheHTTPHandlers.
const errMissingQuery = `request is missing the "query" member.`

// internalError is the error sent for a failure whose own text is not for a
// client: httpreq.InternalError's, repeated for the same reason and held equal
// by the same test.
func internalError() *graphql.Error {
	return graphql.Errorf("internal system error").WithCode(graphql.CodeInternal)
}

// writeNext frames one result. It deliberately writes under the connection
// context rather than the operation's: coder/websocket tears down the whole
// connection when a write context is cancelled mid-frame, so passing the
// operation context here would let one client unsubscribing at the wrong
// moment drop every other subscription sharing the connection.
//
// A response that will not serialize -- an extension value encoding/json
// refuses -- is sent as fallbackPayload, so the only error returned is a
// failed write. Returning the serialization error instead read as one: the
// operation was retired without a next, an error or a complete, and a query's
// client waited for an answer that was never coming.
func (c *conn) writeNext(id string, resp *graphql.Response) error {
	payload, err := resp.MarshalJSON()
	if err != nil {
		c.cfg.Logger.Warn("gqlwsproto: serializing response", "id", id, "error", err)
		payload = []byte(fallbackPayload)
	}
	return c.write(c.life, OutMessage{ID: id, Type: TypeNext, Payload: payload})
}

// stop cancels whichever operation holds id without sending anything, for a
// client's complete.
func (c *conn) stop(id string) {
	c.mu.Lock()
	op, ok := c.subs[id]
	delete(c.subs, id)
	if ok {
		c.resetIdleLocked()
	}
	c.mu.Unlock()
	if ok {
		op.cancel()
	}
}

// forget retires id if op still holds it, and reports whether it did. It
// leaves the context alone; the operation's deferred cancel handles that.
func (c *conn) forget(op *operation, id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.subs[id] != op {
		return false
	}
	delete(c.subs, id)
	c.resetIdleLocked()
	return true
}

// resetIdleLocked starts the idle period again when the last operation has
// ended. A complete for an id that was never running changes nothing, so it
// cannot keep an idle connection alive.
func (c *conn) resetIdleLocked() {
	if c.idle != nil && len(c.subs) == 0 && !c.draining {
		c.idleDeadline = time.Now().Add(c.cfg.MaxConnectionIdle)
		c.idle.Reset(c.cfg.MaxConnectionIdle)
	}
}

// closeIfIdle runs when the idle period ends. An operation may have started
// since the timer fired, so it checks again under the lock, and marks the
// connection draining so a subscribe racing the close is refused.
//
// The deadline check covers an operation that started and also ended while
// this callback waited for the lock: its forget re-armed the timer, so the
// connection is no longer idle for the full period, and closing here could
// cut off the query's complete.
//
// That reads like an interleaving only real timing can produce, and it is not:
// what the callback sees once it holds mu is the whole of it, so a test that
// takes mu itself, starts this function, re-arms the deadline the way forget
// does and then unlocks drives exactly this case with no timer and nothing to
// flake. All three conditions are covered that way
// (TestCloseIfIdleDoesNotCutOffAnOperationThatReArmedTheDeadline and its
// neighbours); removing any one of them fails a test.
func (c *conn) closeIfIdle() {
	c.mu.Lock()
	if len(c.subs) > 0 || c.draining || time.Now().Before(c.idleDeadline) {
		c.mu.Unlock()
		return
	}
	c.draining = true
	c.drainReason = "The connection was idle."
	c.mu.Unlock()
	c.close(StatusNormalClosure, "Idle timeout")
}

// cancelAll is deliberately redundant with c.cancel: every subscription's
// context is already derived from c.ctx (see subscribe), so cancelling the
// connection alone frees them all. This loop cancels each one explicitly too,
// so that either mechanism failing on its own still leaves the other to
// release every subscription. Do not remove this loop on the grounds that
// c.cancel() already covers it -- that grounds is exactly what makes the
// removal unsafe.
//
// Breaking just this loop passes every *end-to-end* test, because the context
// tree compensates. The loop has a contract of its own that does not, though:
// every cancel registered in c.subs is called and c.subs is emptied, whether
// or not those contexts descend from c.ctx.
// TestCancelAllCallsEveryRegisteredCancel asserts that by registering cancels
// the connection context cannot reach, so this half is no longer carried on
// the reasoning above.
func (c *conn) cancelAll() {
	c.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(c.subs))
	for id, op := range c.subs {
		cancels = append(cancels, op.cancel)
		delete(c.subs, id)
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	c.cancel()
}

// startPings keeps an idle connection observably alive. It returns a stop
// function rather than relying on the connection context, so the ticker is
// released as soon as serve returns. The goroutine closes c.pinged on its way
// out, which serve's teardown waits for.
func (c *conn) startPings() func() {
	if c.cfg.PingInterval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	c.pinged = make(chan struct{})
	var once sync.Once
	go func() {
		defer close(c.pinged)
		t := time.NewTicker(c.cfg.PingInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if err := c.write(c.life, OutMessage{Type: TypePing}); err != nil {
					return
				}
			case <-done:
				return
			case <-c.ctx.Done():
				return
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

// read decodes one client message. A frame that is not usable ends the
// connection with StatusBadRequest, because the protocol has no way to report
// a malformed message against an operation.
func (c *conn) read(ctx context.Context) (InMessage, error) {
	// The read never ends by cancellation, only by the socket closing, which
	// every path that ends a connection does -- a cancelled connection context
	// included, through the close handshake registers on it. coder/websocket closes
	// the connection without a frame when a read's context is cancelled, so
	// reading under a cancellable context let a drain that gave up drop the
	// connection before watch could send 1001. The values are kept.
	data, err := c.sock.Read(context.WithoutCancel(ctx))
	if err != nil {
		if errors.Is(err, ErrBinaryFrame) {
			c.close(StatusBadRequest, "Messages must be text frames")
		}
		return InMessage{}, err
	}
	var msg InMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		c.close(StatusBadRequest, "Invalid JSON message")
		return InMessage{}, err
	}
	if msg.Type == "" {
		c.close(StatusBadRequest, "Message is missing a type")
		return InMessage{}, errors.New("gqlwsproto: message without a type")
	}
	return msg, nil
}

// write sends one message. The lock is the protocol's own: fasthttp/websocket
// corrupts the stream under concurrent writers, and concurrent operations all
// write here.
func (c *conn) write(ctx context.Context, msg OutMessage) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.sock.Write(ctx, b)
}

func (c *conn) close(code int, reason string) {
	if err := c.sock.Close(code, closeReason(reason)); err != nil {
		c.cfg.Logger.Debug("gqlwsproto: closing connection", "code", code, "error", err)
	}
}

// closeReason fits reason into the 123 bytes RFC 6455 allows, cutting on a
// rune boundary: the reason must be UTF-8, and a peer receiving an invalid one
// fails the connection instead of reading why it closed.
func closeReason(reason string) string {
	const limit = 123
	if len(reason) <= limit {
		return reason
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut]
}
