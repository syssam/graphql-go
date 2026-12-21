package graphql

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/syssam/graphql-go/internal/jsonw"
	"github.com/vektah/gqlparser/v2/ast"
)

// eventStream yields the events of one open subscription. ok is false once
// the source is exhausted; err is non-nil only when the context ended first.
type eventStream func(ctx context.Context) (event any, ok bool, err error)

// subscribeFunc opens the source stream for one subscription operation.
type subscribeFunc func(ctx context.Context, args any) (eventStream, error)

// errSubscriptionResolved guards the resolver of a subscription root field.
// The event is the field's value, so the per-event writer substitutes its own
// executor and this never runs; returning an error rather than a zero value
// means a future path that reaches it fails loudly instead of writing null.
var errSubscriptionResolved = errors.New("subscription root field is resolved from its event, not by a resolver")

// Subscribe binds a subscription root field to the function that opens its
// source event stream. Each value received becomes one response, with the
// value taking the place of the field's result, so the field's sub-selection
// is executed against it exactly as a query's would be.
//
// fn is called once per operation. It should return promptly and do its work
// in a goroutine feeding the channel; closing the channel ends the
// subscription. An error returned here prevents the subscription from
// starting. Its context lives as long as the stream and belongs to no one
// event, so OperationFrom(ctx).Waves() is nil and a loader.Loader used with it
// batches but caches nothing; wrap it in loader.WithScope for each unit of
// work that should share a cache. A channel carries no error of its own, so a source that can fail
// mid-stream should carry the failure in its event type.
func Subscribe[R any](name string, fn func(context.Context) (<-chan R, error), opts ...FieldSchedule) FieldOption {
	return subscribeSpec[R](name, nil, opts, func(ctx context.Context, _ any) (<-chan R, error) {
		return fn(ctx)
	})
}

// SubscribeArgs binds a subscription root field that takes arguments decoded
// into A, a struct matched to the arguments as for ResolveArgs.
func SubscribeArgs[A, R any](name string, fn func(context.Context, A) (<-chan R, error), opts ...FieldSchedule) FieldOption {
	return subscribeSpec[R](name, reflect.TypeFor[A](), opts, func(ctx context.Context, args any) (<-chan R, error) {
		return fn(ctx, *args.(*A))
	})
}

// subscribeSpec composes a subscription field as an ordinary Root field so
// that argument decoding and output shape checking are the same code, then
// adds the stream opener on top.
func subscribeSpec[R any](name string, argsType reflect.Type, opts []FieldSchedule, open func(context.Context, any) (<-chan R, error)) *fieldSpec {
	spec := newFieldSpec[Root, R](name, argsType, false, opts,
		func(context.Context, Root, any) (R, error) {
			var zero R
			return zero, errSubscriptionResolved
		})

	spec.compose = func(b *schemaBuilder, s *Schema, obj *objectType, def *ast.FieldDefinition, fd *fieldDef) error {
		if b.ast.Subscription == nil || obj.name != b.ast.Subscription.Name {
			return fmt.Errorf("field %s: Subscribe binds fields of the subscription root only", coordinate(obj.name, def.Name))
		}
		if err := composeField(spec, b, s, obj, def, fd); err != nil {
			return err
		}
		fd.subscribe = func(ctx context.Context, args any) (eventStream, error) {
			ch, err := open(ctx, args)
			if err != nil {
				return nil, err
			}
			// A nil channel never delivers, so the stream would stay open and
			// silent until the client gave up; it is a bug in the opener and
			// is refused as one.
			if ch == nil {
				return nil, fmt.Errorf("subscription %s: the source returned a nil channel and no error", coordinate(obj.name, def.Name))
			}
			return func(ctx context.Context) (any, bool, error) {
				select {
				case v, ok := <-ch:
					if !ok {
						return nil, false, nil
					}
					return v, true, nil
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}, nil
		}
		return nil
	}
	return spec
}

// SubscribeError reports that a subscription could not be started: the
// document failed to parse or validate, variables were invalid, or the
// binding's stream opener returned an error. Response holds the errors in
// the form a transport sends them, which for the streaming protocols is a
// protocol-level error rather than a payload.
type SubscribeError struct {
	Response *Response
}

func (e *SubscribeError) Error() string {
	if e.Response == nil || len(e.Response.Errors) == 0 {
		return "graphql: subscription failed to start"
	}
	return "graphql: " + e.Response.Errors[0].Message
}

// Unwrap exposes the response's errors to errors.Is and errors.As, so a
// caller reaches a *Error or a sentinel the ordinary way instead of having to
// know to walk Response.Errors by hand. It returns several because a
// subscription can be refused for more than one reason at once.
func (e *SubscribeError) Unwrap() []error {
	if e.Response == nil {
		return nil
	}
	out := make([]error, 0, len(e.Response.Errors))
	for _, err := range e.Response.Errors {
		out = append(out, err)
	}
	return out
}

func (e *Executor) subscribeError(ctx context.Context, errs ...*Error) error {
	return &SubscribeError{Response: e.requestError(ctx, errs...)}
}

// subscribeRawError refuses a subscription with an error that user code
// returned: the source opener's or an interceptor's. It reaches the presenter
// as returned, the way a resolver's error does, because wrapping it into a
// *Error first told MaskingErrorPresenter the message was meant for the
// client and dropped the error's own code and Unwrap chain. Path and
// Locations are filled in after presenting, only where the presenter left
// them empty.
func (e *Executor) subscribeRawError(ctx context.Context, err error, path Path, pos *ast.Position) error {
	p := e.presenter(ctx, err)
	if p == nil {
		p = droppedErrorStandIn(err)
	}
	if p.Path == nil {
		p.Path = path
	}
	if pos != nil && len(p.Locations) == 0 {
		p.Locations = []Location{{Line: pos.Line, Column: pos.Column}}
	}
	return &SubscribeError{Response: &Response{Errors: []*Error{p}}}
}

// Subscribe runs a subscription operation. It parses, validates and plans the
// document, opens the field's source stream, and returns a channel carrying
// one response per event. The channel is closed when the source closes or ctx
// is cancelled; cancelling ctx is how a caller unsubscribes.
//
// Responses are sent unbuffered, so a slow consumer applies backpressure to
// the source rather than accumulating events. Call Response.Release on each
// one after serializing it.
//
// On a request error nothing is started: the channel is nil and the error is
// a *SubscribeError carrying the response to send.
func (e *Executor) Subscribe(ctx context.Context, req *Request) (<-chan *Response, error) {
	if e.recover {
		return e.subscribeRecovering(ctx, req)
	}
	return e.subscribe(ctx, req)
}

func (e *Executor) subscribeRecovering(ctx context.Context, req *Request) (out <-chan *Response, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, &SubscribeError{Response: panicResponse(ctx, "graphql: panic opening a subscription", r)}
		}
	}()
	return e.subscribe(ctx, req)
}

func (e *Executor) subscribe(ctx context.Context, req *Request) (<-chan *Response, error) {
	base, errs := e.prepareOperation(req, true)
	if errs != nil {
		return nil, e.subscribeError(ctx, errs...)
	}
	// base is never executed: each event runs under a context of its own. It
	// is what the interceptors, the Authorizer and the source see, and the
	// source keeps it for as long as the stream is open, so it must not look
	// like a request to anything that scopes state to one. With no coordinator
	// a Loader caches nothing against it; a cache there answered every event
	// from what the first one loaded.
	base.hub = nil
	p := base.plan

	// The validator enforces a single root selection, but @skip and @include
	// are folded per plan variant and can leave none.
	sel := p.sel.forType(p.root)
	if len(sel.fields) != 1 {
		return nil, e.subscribeError(ctx, Errorf("Subscription must select exactly one root field, this operation selects %d.", len(sel.fields)).WithCode(CodeValidationFailed))
	}
	f := sel.fields[0]
	if f.kind != fieldNormal || f.def == nil || f.def.subscribe == nil {
		return nil, e.subscribeError(ctx, Errorf("Subscription root field %s cannot be subscribed to.", f.name).WithCode(CodeOperationResolution))
	}
	// Depth and complexity refused this subscription before its plan was
	// compiled; cost depends on the variables, so it is refused here. Left to
	// the per-event check it would open the source, run its side effects and
	// hold its goroutine, only to answer every event with an error.
	if cerr := e.rejectIfOverCost(base); cerr != nil {
		return nil, e.subscribeError(ctx, cerr)
	}
	// The stream opener runs under the base context; each event then gets its
	// own, installed below.
	ctx = withOperation(ctx, base)

	args := f.args
	if f.dynamicArgs {
		v, derr := f.decodeArgs(p.root, base.Variables)
		if derr != nil {
			return nil, e.subscribeError(ctx, derr)
		}
		args = v
	}

	// Arguments are decoded above rather than only inside the handler so an
	// interceptor refusing the subscription sees the same operation context a
	// successful one would. The handler decodes again from oc.Variables; see
	// there.
	open := SubscriptionHandler(func(ctx context.Context, oc *OperationContext) (<-chan *Response, error) {
		// Priced again for the reason the operation chain is: an interceptor
		// may have replaced oc.Variables after the check above.
		if len(e.subInterceptors) > 0 {
			oc.costOK = false
			if cerr := e.rejectIfOverCost(oc); cerr != nil {
				return nil, e.subscribeError(ctx, cerr)
			}
		}
		// Gates opening the source itself, so an unauthorized client never
		// runs its side effects or learns what it reports. Three things refuse
		// here: an Authorize error, a Deny recorded for the subscription root
		// field, and a Deny recorded for any of its argument sites -- a
		// filter the client may not use must not open a stream filtered by
		// it. The default policy denies by recording rather than by erroring,
		// so checking the error alone would let it open the source. Null,
		// Zero and Redact on the root still open: they shape what an event
		// says, not whether the client may subscribe. Fields below the root
		// are left to the per-event re-authorization in runOperation, which
		// re-evaluates on every event so a mid-stream revocation takes effect
		// without tearing the stream down.
		d, err := e.authorize(ctx, p, oc.Variables)
		if err != nil {
			return nil, e.subscribeError(ctx, authorizerError(ctx, err))
		}
		if f.authIdx >= 0 {
			if o := d.Outcome(int(f.authIdx)); o.act == actionDeny {
				return nil, e.subscribeError(ctx, o.denial().WithPath(Path{{Key: f.alias}}))
			}
			for i := f.authIdx + 1; i <= f.authIdx+f.argSiteCount(); i++ {
				if o := d.Outcome(int(i)); o.act == actionDeny {
					return nil, e.subscribeError(ctx, o.denial().WithPath(Path{{Key: f.alias}}))
				}
			}
		}
		// The Authorizer above read oc.Variables, which an interceptor may have
		// replaced, so the source must be opened with arguments decoded from
		// that same map: args from the early decode would let an interceptor
		// show the policy one input and hand the source another. The early
		// decode stays as validation so a bad argument is refused before any
		// interceptor runs.
		args := args
		if f.dynamicArgs {
			v, derr := f.decodeArgs(p.root, oc.Variables)
			if derr != nil {
				return nil, e.subscribeError(ctx, derr)
			}
			args = v
		}
		stream, serr := f.def.subscribe(ctx, args)
		if serr != nil {
			return nil, e.subscribeRawError(ctx, serr, Path{{Key: f.alias}}, f.ast.Position)
		}
		out := make(chan *Response)
		go e.pump(ctx, oc, f, stream, out)
		return out, nil
	})
	for i := len(e.subInterceptors) - 1; i >= 0; i-- {
		next, si := open, e.subInterceptors[i]
		open = func(ctx context.Context, oc *OperationContext) (<-chan *Response, error) {
			return si.InterceptSubscription(ctx, oc, next)
		}
	}
	out, err := open(ctx, base)
	if err != nil {
		return nil, e.interceptorRefusal(ctx, err)
	}
	return out, nil
}

// interceptorRefusal is the error Subscribe returns for one that came out of
// the interceptor chain. A refusal the engine raised below the interceptors is
// a *SubscribeError already, presented once, and passes through. Anything
// else is an interceptor's own -- a rate limiter's, or whatever its backend
// said -- and is presented here like every other request error, so that it
// reaches a client through the ErrorPresenter and Subscribe keeps its
// promise that every error is a *SubscribeError.
func (e *Executor) interceptorRefusal(ctx context.Context, err error) error {
	if _, ok := errors.AsType[*SubscribeError](err); ok {
		return err
	}
	return e.subscribeRawError(ctx, err, nil, nil)
}

// pump drains the source stream, executing the selection once per event.
func (e *Executor) pump(ctx context.Context, base *OperationContext, f *planField, stream eventStream, out chan<- *Response) {
	defer close(out)
	for {
		event, ok, err := stream(ctx)
		if err != nil || !ok {
			return
		}
		// The per-event context goes into ctx as well as into the chain. A
		// resolver reaches its operation through OperationFrom(ctx), so
		// passing only the chain argument would leave every event resolving
		// against the base: one shared DataLoader cache for the life of the
		// subscription, no wave coordinator to batch into, and extensions
		// written where no response ever reads them.
		oc := e.eventContext(base, f, event)
		// The timeout bounds each event, never the stream: a stream is
		// expected to outlive any per-operation deadline.
		evCtx, cancel := ctx, context.CancelFunc(nil)
		if e.timeoutCause != nil {
			evCtx, cancel = context.WithTimeoutCause(ctx, e.operationTimeout, e.timeoutCause)
		}
		resp := e.runEvent(evCtx, oc)
		if cancel != nil {
			cancel()
		}
		select {
		case out <- resp:
		case <-ctx.Done():
			resp.Release()
			return
		}
	}
}

// runEvent recovers as Execute does: pump's goroutine has nothing above it,
// so a panic in an interceptor or presenter would end the process.
func (e *Executor) runEvent(ctx context.Context, oc *OperationContext) (resp *Response) {
	if e.recover {
		defer func() {
			if r := recover(); r != nil {
				resp = panicResponse(ctx, "graphql: subscription event panic", r)
			}
		}()
	}
	return e.opChain(withOperation(ctx, oc), oc)
}

// eventContext builds the operation context for one event. Each event gets a
// fresh wave coordinator and value map: request-scoped extension state such
// as a DataLoader cache must not outlive the event that populated it, or a
// long-lived subscription would serve stale data forever.
func (e *Executor) eventContext(base *OperationContext, f *planField, event any) *OperationContext {
	oc := &OperationContext{
		Operation:     base.Operation,
		Doc:           base.Doc,
		RawQuery:      base.RawQuery,
		OperationName: base.OperationName,
		Variables:     base.Variables,
		Stats:         OperationStats{Start: time.Now(), CacheHit: base.Stats.CacheHit, PlanUncacheable: base.Stats.PlanUncacheable},
		plan:          base.plan,
		entry:         base.entry,
		event:         &subEvent{field: f, value: event},
		// The variables are the base's, so its cost is every event's. Left
		// unset, oc.Cost() hands each event's interceptors the no-model
		// fallback, and a rate limiter undercharges every event.
		costOK:    base.costOK,
		costValue: base.costValue,
	}
	oc.startWaves()
	return oc
}

// subEvent carries one event into the operation chain, so that interceptors,
// limits and cost accounting see every event as its own operation.
type subEvent struct {
	field *planField
	value any
}

// runSubscriptionEvent writes one event as a response. It substitutes the
// root field's executor with one that yields the event and then runs the
// ordinary object writer, so null bubbling, error paths and the sub-selection
// behave exactly as they do for a query.
//
// Substituting the executor also bypasses field interceptors and field
// directives on the subscription root field itself: there is no per-event
// resolver call for them to wrap. Both still observe every field beneath it.
// A FieldObserver still sees the root field, once per event, because it runs
// in callLeaf/callResolve before dispatch to f.exec -- the substituted
// executor -- rather than being that executor.
func (e *Executor) runSubscriptionEvent(ctx context.Context, oc *OperationContext, decision *Decision) *Response {
	src := oc.event.field
	event := oc.event.value
	fd := src.def

	f := *src
	// The arguments were decoded when the stream opened, and the substituted
	// executor below yields the event without reading them, so decoding them
	// again would spend a full argument decode on every event for nothing.
	f.dynamicArgs, f.freshArgs = false, false
	if fd.leaf {
		writeAny, typ := fd.writeAny, fd.typ
		f.exec.writeLeaf = func(_ context.Context, w *jsonw.Writer, _, _ any, _ *FieldContext) error {
			return writeAny(w, event, typ)
		}
		// Redact resolves through resolveAny rather than writeLeaf, so it
		// needs its own event-yielding substitute; without this a redacted
		// subscription root field would fall through to fd.anyResolve's
		// errSubscriptionResolved stub.
		f.exec.resolveAny = func(context.Context, any, any, *FieldContext) (any, error) {
			return event, nil
		}
	} else {
		f.exec.resolve = func(context.Context, any, any, *FieldContext) (any, error) { return event, nil }
	}
	sel := &selectionSet{fields: []*planField{&f}}

	w := e.newResponseWriter()
	st := &execState{e: e, vars: oc.Variables, decision: decision}
	ok := st.writeObject(ctx, w, oc.plan.root, sel, &Root{}, nil, true)
	st.finishData(ctx, w, ok)
	st.reportActualCost(e, oc)
	return e.finishResponse(oc, w, st)
}
