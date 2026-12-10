package fed_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/syssam/graphql-go/fed"
)

// A router sends every representation it needs in one _entities call, so a
// per-representation resolver is the canonical N+1. A DataLoader inside one
// does not help: Load blocks, and the representations are resolved in turn.
// BatchResolver receives every representation of its type at once.
func TestBatchResolverIsCalledOncePerType(t *testing.T) {
	var mu sync.Mutex
	var calls [][]string
	e := newSubgraph(t,
		fed.BatchResolver("User", func(_ context.Context, reps []fed.Representation) ([]*user, error) {
			ids := make([]string, len(reps))
			out := make([]*user, len(reps))
			for i, r := range reps {
				ids[i], _ = r["id"].(string)
				out[i] = users[ids[i]]
			}
			mu.Lock()
			calls = append(calls, ids)
			mu.Unlock()
			return out, nil
		}),
		fed.Resolver("Product", resolveProduct),
	)
	resp := entities(t, e,
		`[{"__typename":"User","id":"1"},{"__typename":"Product","sku":"abc"},{"__typename":"User","id":"404"},{"__typename":"Nope"},{"__typename":"User","id":"2"}]`,
		`... on User { id name } ... on Product { sku }`)
	if len(resp.Errors) > 0 {
		t.Fatalf("errors: %v", resp.Errors)
	}
	// The ids read differently backwards, so a batch handed over or handed
	// back in the wrong order shows in both assertions.
	want := `{"_entities":[{"id":"1","name":"Ada"},{"sku":"abc"},null,null,{"id":"2","name":"Grace"}]}`
	if got := string(resp.Data); got != want {
		t.Fatalf("data mismatch\n got: %s\nwant: %s", got, want)
	}
	if len(calls) != 1 || strings.Join(calls[0], ",") != "1,404,2" {
		t.Fatalf("batch calls = %v, want one call with 1,404,2 in request order", calls)
	}
}

// A failing batch fails each of its own representations, at its own index,
// and a batch of another type is untouched. The errors come out in document
// order, so two failing batches report the same way every run, whatever order
// the batches were gathered in.
func TestEachFailingBatchFailsOnlyItsOwnRepresentations(t *testing.T) {
	e := newSubgraph(t,
		fed.BatchResolver("User", func(context.Context, []fed.Representation) ([]*user, error) {
			return nil, errors.New("users are down")
		}),
		fed.BatchResolver("Product", func(context.Context, []fed.Representation) ([]*product, error) {
			return nil, errors.New("products are down")
		}),
	)
	for range 50 {
		resp := entities(t, e,
			`[{"__typename":"Product","sku":"abc"},{"__typename":"User","id":"1"},{"__typename":"Product","sku":"def"}]`,
			`... on User { id }`)
		if got := fmt.Sprint(resp.Errors); got != "[_entities[0]: products are down _entities[1]: users are down _entities[2]: products are down]" {
			t.Fatalf("errors = %s", got)
		}
		if got := string(resp.Data); got != `{"_entities":[null,null,null]}` {
			t.Fatalf("data = %s", got)
		}
	}
}

func TestBatchResolverMustAnswerEveryRepresentation(t *testing.T) {
	e := newSubgraph(t,
		fed.BatchResolver("User", func(context.Context, []fed.Representation) ([]*user, error) {
			return []*user{users["1"]}, nil
		}),
		fed.Resolver("Product", resolveProduct),
	)
	resp := entities(t, e, `[{"__typename":"User","id":"1"},{"__typename":"User","id":"2"}]`, `... on User { id }`)
	if len(resp.Errors) != 2 || !strings.Contains(resp.Errors[0].Message, "returned 1 results for 2 representations") {
		t.Fatalf("errors = %v, want one per representation of the batch", resp.Errors)
	}
}

func TestABatchResolverErrorLeavesOtherEntityTypesAlone(t *testing.T) {
	e := newSubgraph(t,
		fed.BatchResolver("User", func(context.Context, []fed.Representation) ([]*user, error) {
			return nil, errors.New("datastore unavailable")
		}),
		fed.Resolver("Product", resolveProduct),
	)
	resp := entities(t, e, `[{"__typename":"User","id":"1"},{"__typename":"Product","sku":"abc"}]`,
		`... on User { id } ... on Product { sku }`)
	if got := string(resp.Data); got != `{"_entities":[null,{"sku":"abc"}]}` {
		t.Errorf("data = %s", got)
	}
	if len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "datastore unavailable") {
		t.Errorf("errors = %v", resp.Errors)
	}
}
