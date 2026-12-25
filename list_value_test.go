package graphql

import (
	"context"
	"testing"
)

type lvLine struct {
	SKU  string
	Note [32]int64
}

type lvNamed interface{ SKUName() string }

func (l *lvLine) SKUName() string { return l.SKU }

// A field under a list held by value gets the element's address in the
// resolver's own slice, nested lists included. It used to get a copy made by
// boxing the element and a second made taking that one's address.
func TestAListHeldByValueIsNotCopied(t *testing.T) {
	flat := []lvLine{{SKU: "a"}, {SKU: "b"}}
	grid := [][]lvLine{{{SKU: "c"}}, nil, {{SKU: "d"}}}
	var got []*lvLine
	s, err := NewSchema(SDL(`type Line { sku: String! } type Query { flat: [Line!]! grid: [[Line!]!]! none: [Line!] }`),
		Object[lvLine]("Line", Field("sku", func(l *lvLine) string { got = append(got, l); return l.SKU })),
		Query(
			Field("flat", func(Root) []lvLine { return flat }),
			Field("grid", func(Root) [][]lvLine { return grid }),
			Field("none", func(Root) []lvLine { return nil }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp := run(t, NewExecutor(s), `{ flat { sku } grid { sku } none { sku } }`, "")
	defer resp.Release()
	const want = `{"flat":[{"sku":"a"},{"sku":"b"}],"grid":[[{"sku":"c"}],[],[{"sku":"d"}]],"none":null}`
	if len(resp.Errors) > 0 || string(resp.Data) != want {
		t.Fatalf("data = %s, errors = %v, want %s", resp.Data, resp.Errors, want)
	}
	for i, p := range []*lvLine{&flat[0], &flat[1], &grid[0][0], &grid[2][0]} {
		if i >= len(got) || got[i] != p {
			t.Fatalf("element %d reached its field as a copy", i)
		}
	}
}

// An object bound to a Go interface has elements that can be nil themselves,
// which the address of one never is.
func TestANilElementOfAnInterfaceBoundObjectIsNull(t *testing.T) {
	s, err := NewSchema(SDL(`type Line { sku: String! } type Query { lines: [Line] }`),
		Object[lvNamed]("Line", Field("sku", func(l lvNamed) string { return l.SKUName() })),
		Query(Resolve("lines", func(context.Context, Root) ([]lvNamed, error) {
			return []lvNamed{nil, &lvLine{SKU: "a"}}, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp := run(t, NewExecutor(s), `{ lines { sku } }`, "")
	defer resp.Release()
	if want := `{"lines":[null,{"sku":"a"}]}`; len(resp.Errors) > 0 || string(resp.Data) != want {
		t.Fatalf("data = %s, errors = %v, want %s", resp.Data, resp.Errors, want)
	}
}

// BenchmarkListHeldByValue writes a hundred elements of a list held by value.
func BenchmarkListHeldByValue(b *testing.B) {
	lines := make([]lvLine, 100)
	s, err := NewSchema(SDL(`type Line { sku: String! } type Query { lines: [Line!]! }`),
		Object[lvLine]("Line", Field("sku", func(l *lvLine) string { return l.SKU })),
		Query(Field("lines", func(Root) []lvLine { return lines })),
	)
	if err != nil {
		b.Fatal(err)
	}
	e := NewExecutor(s)
	b.ReportAllocs()
	for b.Loop() {
		run(b, e, `{ lines { sku } }`, "").Release()
	}
}
