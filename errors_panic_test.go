package graphql

import (
	"context"
	"errors"
	"testing"
)

// A presenter tells a recovered panic from any other error by ErrPanic, not by
// the unexported type's name, which a presenter in another module could only
// match as a string.
func TestErrorPresenterSeesErrPanic(t *testing.T) {
	const sdl = `type Query { boom: String fail: String }`
	s, err := NewSchema(SDL(sdl), Query(
		Resolve("boom", func(context.Context, Root) (*string, error) { panic("resolver boom") }),
		Resolve("fail", func(context.Context, Root) (*string, error) { return nil, errors.New("plain") }),
	))
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	panics := map[string]bool{}
	e := NewExecutor(s, WithErrorPresenter(func(ctx context.Context, err error) *Error {
		out := DefaultErrorPresenter(ctx, err)
		panics[out.Message] = errors.Is(err, ErrPanic)
		return out
	}))
	resp := run(t, e, `{ boom fail }`, "")
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %s; want two", errorsJSON(resp.Errors))
	}
	if !panics[internalMessage] {
		t.Errorf("errors.Is(err, ErrPanic) = false for a recovered panic; presented %v", panics)
	}
	if panics["plain"] {
		t.Error("errors.Is(err, ErrPanic) = true for an ordinary resolver error")
	}
}

// And for an Authorizer that panics, whose error reaches the presenter behind
// the wrapper that keeps its cause out of the response.
func TestErrorPresenterSeesErrPanicFromAnAuthorizer(t *testing.T) {
	var presented error
	e := NewExecutor(shapeSchema(t),
		WithAuthorizer(AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error { panic("policy boom") })),
		WithErrorPresenter(func(ctx context.Context, err error) *Error {
			presented = err
			return DefaultErrorPresenter(ctx, err)
		}),
	)
	run(t, e, `{ me { salary } }`, "")
	if !errors.Is(presented, ErrPanic) {
		t.Fatalf("errors.Is(%v, ErrPanic) = false for a panicking Authorizer", presented)
	}
}
