package graphql

import (
	"context"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
)

type bigRow struct{}

// A concurrent task reports what it wrote before it returns. Every checkpoint
// is before a field's value, so a list element made of one resolver field
// wrote its whole value after the last report and its buffer went back
// uncounted; nothing saw the limit pass until finishData, after every element
// had resolved. 1000 rows of 10 KiB under a 64 KiB limit resolved all 1000
// and built ~10 MB. Existing tests missed it because their rows put a pure
// field first, which gave each element a checkpoint after the bytes.
func TestAConcurrentTaskReportsItsBytesBeforeReturning(t *testing.T) {
	big := strings.Repeat("x", 10<<10)
	var resolved atomic.Int64
	rows := make([]*bigRow, 1000)
	for i := range rows {
		rows[i] = &bigRow{}
	}
	s, err := NewSchema(SDL(`type Row { big: String! } type Query { rows: [Row!]! }`),
		Object[bigRow]("Row", Resolve("big", func(context.Context, *bigRow) (string, error) {
			resolved.Add(1)
			return big, nil
		})),
		Query(Field("rows", func(Root) []*bigRow { return rows })),
	)
	if err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(s, WithConcurrentResolvers(4), WithMaxResponseBytes(64<<10))
	resp := run(t, e, `{ rows { big } }`, "")
	if len(resp.Errors) == 0 || resp.Errors[0].Extensions["code"] != CodeResponseTooLarge {
		t.Fatalf("errors = %s, want %s", errorsJSON(resp.Errors), CodeResponseTooLarge)
	}
	if n := resolved.Load(); n >= 500 {
		t.Errorf("resolved %d of 1000 x 10 KiB rows under a 64 KiB limit: nothing stopped the list in flight", n)
	}
}

type drainItem struct{}

// A concurrent list drains its source before spawning, and the drain stops
// when the request ends. It pulled a lazy source to its end regardless:
// 100 000 elements for a request cancelled at the tenth.
func TestAConcurrentListStopsDrainingWhenTheRequestEnds(t *testing.T) {
	var pulls atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := NewSchema(SDL(`type Item { r: Int! } type Query { items: [Item!]! }`),
		Object[drainItem]("Item", Resolve("r", func(context.Context, *drainItem) (int, error) { return 1, nil })),
		Query(Field("items", func(Root) iter.Seq[*drainItem] {
			return func(yield func(*drainItem) bool) {
				for i := range 100_000 {
					pulls.Add(1)
					if i == 10 {
						cancel()
					}
					if !yield(&drainItem{}) {
						return
					}
				}
			}
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp := NewExecutor(s, WithConcurrentResolvers(4)).Execute(ctx, &Request{Query: `{ items { r } }`})
	defer resp.Release()
	if n := pulls.Load(); n > 1000 {
		t.Errorf("pulled %d elements after the request was cancelled at the tenth", n)
	}
	if string(resp.Data) != "null" || len(resp.Errors) == 0 || resp.Errors[0].Extensions["code"] != CodeRequestCancelled {
		t.Errorf("data=%s errors=%s, want null data and %s", resp.Data, errorsJSON(resp.Errors), CodeRequestCancelled)
	}
}
