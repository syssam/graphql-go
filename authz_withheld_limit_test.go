package graphql

import (
	"context"
	"iter"
	"testing"

	"github.com/syssam/graphql-go/internal/jsonw"
)

type withheldRow struct{ n int }

// withheldSchema serves a lazy list whose only selected field is guarded, so
// every element is written by enforceAuth and never reaches a resolver.
func withheldSchema(t *testing.T, yielded *int, onYield func(int)) *Schema {
	t.Helper()
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION
type Row { secret: String @requiresScopes(scopes: [["admin"]]) }
type Query { rows: [Row!]! }
`
	s, err := NewSchema(SDL(sdl),
		Query(Field("rows", func(Root) iter.Seq[*withheldRow] {
			return func(yield func(*withheldRow) bool) {
				for i := range 50_000 {
					*yielded++
					if onYield != nil {
						onYield(i)
					}
					if !yield(&withheldRow{n: i}) {
						return
					}
				}
			}
		})),
		Object[withheldRow]("Row", Field("secret", func(*withheldRow) *string { return nil })),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return s
}

func withholdEvery(o Outcome) ExecutorOption {
	return WithAuthorizer(AuthorizerFunc(func(_ context.Context, shape *AuthShape, d *Decision) error {
		for i := range shape.sites {
			if err := d.Set(i, o); err != nil {
				return err
			}
		}
		return nil
	}))
}

var withheldOutcomes = []struct {
	name string
	o    Outcome
}{
	{"Null", Null()},
	{"Zero", Zero()},
	{"nullable Deny", Deny("admin", "Row.secret")},
}

// A field the policy withholds is written without resolving anything, and
// that write must still stop at the response limit: otherwise a list of
// withheld fields is drained to its end however far past the limit it runs.
func TestWithheldFieldsStopAtTheResponseLimit(t *testing.T) {
	for _, tc := range withheldOutcomes {
		t.Run(tc.name, func(t *testing.T) {
			var yielded int
			e := NewExecutor(withheldSchema(t, &yielded, nil),
				withholdEvery(tc.o), WithMaxResponseBytes(1024))
			resp := e.Execute(context.Background(), &Request{Query: `{ rows { secret } }`})
			defer resp.Release()
			if len(resp.Errors) == 0 {
				t.Fatal("the response limit was not reported")
			}
			if yielded > 1000 {
				t.Errorf("the iterator yielded %d of 50000 elements under a 1 KiB limit; want it stopped near the limit", yielded)
			}
		})
	}
}

// And at cancellation: a withheld field is no reason to keep writing a
// response nobody is waiting for. The unguarded case is here because the
// field-level check alone never stopped it either: a cancelled nullable field
// is nulled and the list goes on to its next element.
func TestWithheldFieldsStopAtCancellation(t *testing.T) {
	cases := append([]struct {
		name string
		o    Outcome
	}{{"unguarded", Outcome{}}}, withheldOutcomes...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var yielded int
			e := NewExecutor(withheldSchema(t, &yielded, func(i int) {
				if i == 10 {
					cancel()
				}
			}), withholdEvery(tc.o))
			if tc.name == "unguarded" {
				e.authorizer = nil
			}
			resp := e.Execute(ctx, &Request{Query: `{ rows { secret } }`})
			defer resp.Release()
			if yielded > 100 {
				t.Errorf("the iterator yielded %d of 50000 elements after cancellation at 10; want it stopped", yielded)
			}
		})
	}
}

type withheldObj struct{}

// An element the ObjectAuthorizer decided Null or Deny is written without
// reaching any checkpoint of its own, so the loop over a guarded list has to
// report to the response limit itself. LimitExceeded only reads a trip that
// some OverLimit call made, and a list of such elements makes none.
func TestWithheldListElementsStopAtTheResponseLimit(t *testing.T) {
	const sdl = `
directive @authorizeObject on OBJECT
type Obj @authorizeObject { v: String }
type Query { rows: [Obj] }
`
	for _, tc := range []struct {
		name string
		o    Outcome
	}{{"Null", Null()}, {"Deny", Deny("access", "Obj")}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewSchema(SDL(sdl),
				Object[withheldObj]("Obj", Field("v", func(*withheldObj) *string { return nil })),
				Query(Field("rows", func(Root) []*withheldObj {
					rows := make([]*withheldObj, 50_000)
					for i := range rows {
						rows[i] = &withheldObj{}
					}
					return rows
				})),
			)
			if err != nil {
				t.Fatalf("NewSchema: %v", err)
			}
			e := NewExecutor(s, WithObjectAuthorizer(constantObjectPolicy(tc.o)), WithMaxResponseBytes(1024))
			oc, errs := e.prepareOperation(&Request{Query: `{ rows { v } }`}, false)
			if errs != nil {
				t.Fatalf("prepare: %s", errorsJSON(errs))
			}
			w := e.newResponseWriter()
			defer jsonw.Put(w)
			st := &execState{e: e, vars: oc.Variables}
			st.writeObject(withOperation(context.Background(), oc), w, oc.plan.root, oc.plan.sel, &Root{}, nil, false)
			if !w.LimitExceeded() {
				t.Fatalf("a %d-byte list of withheld elements did not trip a 1 KiB limit", len(w.Bytes()))
			}
		})
	}
}

type withheldAfter struct{}

// A cancellation reached first at a withheld field is still reported. Without
// the check the field is written as if nothing had happened, and a request
// that ended reads as one that succeeded.
func TestWithheldFieldReportsCancellation(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION
type Row { x: String secret: String @requiresScopes(scopes: [["admin"]]) }
type Query { b: Row }
`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := NewSchema(SDL(sdl),
		Query(Field("b", func(Root) *withheldAfter { return &withheldAfter{} })),
		Object[withheldAfter]("Row",
			Resolve("x", func(context.Context, *withheldAfter) (*string, error) {
				cancel()
				return nil, nil
			}),
			Field("secret", func(*withheldAfter) *string { return nil }),
		),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	resp := NewExecutor(s, withholdEvery(Null())).Execute(ctx, &Request{Query: `{ b { x secret } }`})
	defer resp.Release()
	if len(resp.Errors) == 0 || resp.Errors[0].Extensions["code"] != CodeRequestCancelled {
		t.Fatalf("errors = %s; want the cancellation reported", errorsJSON(resp.Errors))
	}
}
