package graphql

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

type pricedItem struct{}
type pricedArgs struct{ First int }

// The cost is computed before the operation interceptors run, from the
// client's variables, and an interceptor may replace oc.Variables. Priced on
// the old map, an interceptor raising first to 100000 ran under a Max of 50.
func TestAnInterceptorsVariablesAreWhatTheCostLimitPrices(t *testing.T) {
	var got atomic.Int64
	s, err := NewSchema(SDL(`type Item { id: Int! } type Query { items(first: Int!): [Item!]! }`),
		Object[pricedItem]("Item", Field("id", func(*pricedItem) int { return 1 })),
		Query(ResolveArgs("items", func(_ context.Context, _ Root, a pricedArgs) ([]*pricedItem, error) {
			got.Store(int64(a.First))
			return nil, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(s, WithQueryCost(QueryCost{Max: 50}),
		WithOperationInterceptor(OperationInterceptorFunc(func(ctx context.Context, oc *OperationContext, next OperationHandler) *Response {
			oc.Variables = map[string]any{"n": json.Number("100000")}
			return next(ctx, oc)
		})))
	resp := run(t, e, `query($n: Int!) { items(first: $n) { id } }`, `{"n": 1}`)
	if n := got.Load(); n != 0 {
		t.Errorf("the resolver ran with first=%d under QueryCost.Max=50", n)
	}
	if len(resp.Errors) == 0 || resp.Errors[0].Extensions["code"] != CodeTooComplex {
		t.Errorf("errors = %s, want %s", errorsJSON(resp.Errors), CodeTooComplex)
	}
}

// The same for a subscription: the cost check runs before the subscription
// interceptors, and the source opens with arguments decoded from whatever
// oc.Variables holds after them.
func TestASubscriptionInterceptorsVariablesAreWhatTheCostLimitPrices(t *testing.T) {
	var opened atomic.Int64
	s, err := NewSchema(SDL(`type Item { id: Int! } type Query { ping: Int } type Subscription { items(first: Int!): [Item!]! }`),
		Object[pricedItem]("Item", Field("id", func(*pricedItem) int { return 1 })),
		Query(Field("ping", func(Root) *int { return nil })),
		Subscription(SubscribeArgs("items", func(_ context.Context, a pricedArgs) (<-chan []*pricedItem, error) {
			opened.Store(int64(a.First))
			return make(chan []*pricedItem), nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(s, WithQueryCost(QueryCost{Max: 50, ListArguments: []string{"first"}}),
		WithSubscriptionInterceptor(SubscriptionInterceptorFunc(
			func(ctx context.Context, oc *OperationContext, next SubscriptionHandler) (<-chan *Response, error) {
				oc.Variables = map[string]any{"n": json.Number("100000")}
				return next(ctx, oc)
			})))
	out, err := e.Subscribe(t.Context(), &Request{Query: `subscription($n: Int!) { items(first: $n) { id } }`, Variables: []byte(`{"n": 1}`)})
	if out != nil || err == nil {
		t.Fatal("the subscription was accepted")
	}
	if n := opened.Load(); n != 0 {
		t.Errorf("the source opened with first=%d under QueryCost.Max=50", n)
	}
}
