package graphql

import (
	"context"
	"errors"
	"testing"
)

// A subscription refused by its own source or by an interceptor reaches the
// ErrorPresenter as the error that was returned, not wrapped into a *Error
// first. Wrapping told MaskingErrorPresenter the message was meant for the
// client, so a database error opening the stream went out verbatim, and it
// dropped the error's own code, its locations and its Unwrap chain.
func TestSubscribeOpenErrorReachesThePresenterRaw(t *testing.T) {
	dbErr := errors.New("pq: connection refused to 10.0.0.7")

	t.Run("masked source error", func(t *testing.T) {
		src, e := newSubExecutor(t, WithErrorPresenter(MaskingErrorPresenter))
		src.openErr = dbErr
		got := subscribeRefusal(t, e)
		if got.Message != internalMessage {
			t.Errorf("message = %q, want the mask %q", got.Message, internalMessage)
		}
		if got.Path.String() != "messages" {
			t.Errorf("path = %q, want messages", got.Path.String())
		}
		if len(got.Locations) != 1 || got.Locations[0].Line != 1 || got.Locations[0].Column != 16 {
			t.Errorf("locations = %v, want the field's position 1:16", got.Locations)
		}
	})

	t.Run("source *Error keeps its code and chain", func(t *testing.T) {
		src, e := newSubExecutor(t, WithErrorPresenter(func(ctx context.Context, err error) *Error {
			if !errors.Is(err, dbErr) {
				t.Errorf("presenter cannot find the cause in %v", err)
			}
			return DefaultErrorPresenter(ctx, err)
		}))
		se := Errorf("stream unavailable").WithCode("UNAVAILABLE")
		se.Err = dbErr
		src.openErr = se
		got := subscribeRefusal(t, e)
		if got.Message != "stream unavailable" || got.Extensions["code"] != "UNAVAILABLE" {
			t.Errorf("got %q code %v, want the source's own message and code", got.Message, got.Extensions["code"])
		}
	})

	t.Run("masked interceptor error", func(t *testing.T) {
		_, e := newSubExecutor(t,
			WithErrorPresenter(MaskingErrorPresenter),
			WithSubscriptionInterceptor(SubscriptionInterceptorFunc(
				func(context.Context, *OperationContext, SubscriptionHandler) (<-chan *Response, error) {
					return nil, dbErr
				})))
		got := subscribeRefusal(t, e)
		if got.Message != internalMessage {
			t.Errorf("message = %q, want the mask %q", got.Message, internalMessage)
		}
	})
}

func subscribeRefusal(t *testing.T, e *Executor) *Error {
	t.Helper()
	out, err := e.Subscribe(context.Background(), &Request{Query: `subscription { messages { id } }`})
	if out != nil {
		t.Fatal("wanted no stream")
	}
	var se *SubscribeError
	if !errors.As(err, &se) || se.Response == nil || len(se.Response.Errors) != 1 {
		t.Fatalf("error %v is not a *SubscribeError with one error", err)
	}
	return se.Response.Errors[0]
}

// A source that returns (nil, nil) is refused: a nil channel never delivers,
// and the stream used to stay open and silent until the client gave up.
func TestSubscribeRefusesANilSourceChannel(t *testing.T) {
	s, err := NewSchema(SDL(`type Query { a: Int } type Subscription { s: Int! }`),
		Query(Field("a", func(Root) *int { return nil })),
		Subscription(Subscribe("s", func(context.Context) (<-chan int, error) { return nil, nil })),
	)
	if err != nil {
		t.Fatal(err)
	}
	out, serr := NewExecutor(s).Subscribe(t.Context(), &Request{Query: `subscription { s }`})
	var se *SubscribeError
	if out != nil || !errors.As(serr, &se) {
		t.Fatalf("Subscribe = %v, %v; want no stream and a *SubscribeError", out, serr)
	}
	if got := se.Response.Errors[0]; got.Path.String() != "s" {
		t.Errorf("error %s, want one at path s", errorsJSON(se.Response.Errors))
	}
}
