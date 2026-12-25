package codegen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A struct holding its children by value, []Line, answers a list of objects as
// []*Line does. AutoBind compared the two spellings and sent the field to the
// Resolver, where gqlgen binds it.

const valueListSDL = `type Order {
  id: ID!
  lines: [Line!]!
  notes: [Line]
  grid: [[Line!]!]!
  ptrs: [Line!]!
  tags: [String]
  codes: [String!]!
  method: [Line!]!
  found(n: Int!): [Line]
  either: [Line!]!
  shadowed: [Line!]!
  parties: [Party!]!
}
type Line implements Party { sku: String! }
interface Party { sku: String! }
type Query { order: Order }
`

const valueListSource = `package ent

import "context"

type Line struct{ SKU string }

type Order struct {
	ID    string
	Lines []Line
	Notes []Line
	Grid  [][]Line
	Ptrs  []*Line
	Tags  []string
	Codes []string

	// Raw carries the field's json tag and Shadowed() its name: the method
	// answered before a value list could, and still does.
	Raw []Line ` + "`json:\"shadowed\"`" + `

	Parties []Line
	Tagged  []Line ` + "`json:\"either\"`" + `
}

func (o *Order) Method() []Line { return o.Lines }

func (o *Order) Found(ctx context.Context, n int) ([]Line, error) { return o.Lines[:min(n, len(o.Lines))], ctx.Err() }

// Either is a method beside a field whose tag names it, both by value.
func (o *Order) Either() []Line { return nil }

func (o *Order) Shadowed() []*Line { return o.Ptrs }
`

func TestAutoBindBindsAListOfObjectsHeldByValue(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir := writeEntModule(t, valueListSDL, valueListSource)
	out := autoGenerate(t, dir, Config{})
	for _, want := range []string{
		`graphql.Field("lines", func(v *ent.Order) []ent.Line { return v.Lines })`,
		`graphql.Field("notes", func(v *ent.Order) []ent.Line { return v.Notes })`,
		`graphql.Field("grid", func(v *ent.Order) [][]ent.Line { return v.Grid })`,
		`graphql.Field("ptrs", func(v *ent.Order) []*ent.Line { return v.Ptrs })`,
		`graphql.Field("codes", func(v *ent.Order) []string { return v.Codes })`,
		`graphql.Field("shadowed", func(v *ent.Order) []*ent.Line { return v.Shadowed() })`,
		`graphql.Field("method", func(v *ent.Order) []ent.Line { return v.Method() })`,
		`func(ctx context.Context, v *ent.Order, a OrderFoundArgs) ([]ent.Line, error) {
				return v.Found(ctx, a.N)
`,
		// A field before a method, as everywhere else in the order.
		`graphql.Field("either", func(v *ent.Order) []ent.Line { return v.Tagged })`,
		// Unchanged: a scalar element that may be null needs *string, and an
		// interface's elements are not the object's pointer.
		`OrderTags(ctx context.Context, obj *ent.Order) ([]*string, error)`,
		`OrderParties(ctx context.Context, obj *ent.Order) ([]any, error)`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("generated code is missing:\n  %s", want)
		}
	}
	if t.Failed() {
		t.Fatalf("generated:\n%s", out)
	}

	writeUnder(t, dir, "graph/exec_test.go", `package graph

import (
	"context"
	"testing"

	"github.com/syssam/graphql-go"
	"hello/ent"
)

type stub struct{ Resolver }

var order *ent.Order

func (stub) Order(context.Context) (*ent.Order, error) { return order, nil }

func TestValueLists(t *testing.T) {
	s, err := NewSchema(stub{})
	if err != nil {
		t.Fatal(err)
	}
	e := graphql.NewExecutor(s)
	for _, c := range []struct {
		order *ent.Order
		want  string
	}{
		{&ent.Order{}, `+"`"+`{"order":{"lines":[],"notes":null,"grid":[],"method":[],"found":null}}`+"`"+`},
		{&ent.Order{
			Lines: []ent.Line{{SKU: "a"}, {SKU: "b"}},
			Notes: []ent.Line{},
			Grid:  [][]ent.Line{{{SKU: "c"}}, nil},
		}, `+"`"+`{"order":{"lines":[{"sku":"a"},{"sku":"b"}],"notes":[],"grid":[[{"sku":"c"}],[]],"method":[{"sku":"a"},{"sku":"b"}],"found":[{"sku":"a"}]}}`+"`"+`},
	} {
		order = c.order
		resp := e.Execute(context.Background(), &graphql.Request{Query: "{ order { lines { sku } notes { sku } grid { sku } method { sku } found(n: 1) { sku } } }"})
		if len(resp.Errors) > 0 || string(resp.Data) != c.want {
			t.Errorf("data = %s, errors = %v, want %s", resp.Data, resp.Errors, c.want)
		}
		resp.Release()
	}
}
`)
	buildModule(t, dir)
	cmd := exec.Command("go", "test", "-count=1", "./graph")
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, b)
	}
}

// A field that starts binding leaves the Resolver method written for it
// unasked, and the module still compiles. The generate and the check name the
// field, -orphans fails on the method, and a forced resolver keeps it.
func TestAValueListThatStartsBindingNamesTheResolverItReplaces(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	const sdl = "type Order { id: ID! lines: [Line!]! }\ntype Line { sku: String! }\ntype Query { order: Order }\n"
	const line = "package ent\n\ntype Line struct{ SKU string }\n\n"
	dir := writeEntModule(t, sdl, line+"type Order struct{ ID string }\n")
	cfg := Config{Scaffold: map[string]string{"graph": "impl.R"}}
	if out := autoGenerate(t, dir, cfg); !strings.Contains(out, "r.OrderLines(ctx, v)") {
		t.Fatalf("lines is not a resolver to begin with:\n%s", out)
	}
	writeUnder(t, dir, "ent/product.go", line+"type Order struct {\n\tID    string\n\tLines []Line\n}\n")

	var notes []string
	cfg.Dir, cfg.SchemaGlobs, cfg.Output, cfg.Package = dir, []string{"schema.graphql"}, "graph", "hello/graph"
	cfg.AutoBind = []string{"./ent"}
	cfg.Notef = func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	const change = "Order.lines: resolver OrderLines → field Lines"
	if err := Check(context.Background(), cfg, CheckOptions{}); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), change) {
		t.Errorf("check: %v\nwant ErrStale naming %q", err, change)
	}

	forced := cfg
	forced.Manifest = &Manifest{Types: []TypeBinding{{Name: "Order", Fields: map[string]FieldBinding{"lines": {Kind: FieldResolver}}}}}
	if err := Check(context.Background(), forced, CheckOptions{Orphans: true}); err != nil {
		t.Errorf("a forced resolver is not kept as it was: %v", err)
	}

	notes = nil
	if err := Generate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(notes, "\n"); !strings.Contains(all, change) {
		t.Errorf("generate does not say %q; notes:\n%s", change, all)
	}
	// Nothing calls OrderLines, so its panic is no longer an answer a query
	// can get: it is an orphan and not a stub still to write.
	for _, n := range notes {
		if strings.Contains(n, "still hold the panic") && (strings.Contains(n, "Order.lines") || !strings.Contains(n, "Query.order")) {
			t.Errorf("the stub note is not of Query.order alone: %s", n)
		}
	}
	if err := Check(context.Background(), cfg, CheckOptions{Stubs: true}); !errors.Is(err, ErrStubs) || strings.Contains(err.Error(), "Order.lines") || !strings.Contains(err.Error(), "Query.order") {
		t.Errorf("check -stubs: %v, want Query.order alone", err)
	}
	if err := Check(context.Background(), cfg, CheckOptions{Orphans: true}); !errors.Is(err, ErrOrphans) || !strings.Contains(err.Error(), "OrderLines") {
		t.Errorf("check -orphans: %v, want ErrOrphans naming OrderLines", err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "impl", "graph.resolvers.go"))
	if err != nil || !strings.Contains(string(src), "OrderLines") {
		t.Errorf("the author's method was touched: %v\n%s", err, src)
	}
	buildModule(t, dir)
}

// Value says the same outright, for a manifest and for the fields key.
func TestAManifestBindsAListOfObjectsHeldByValue(t *testing.T) {
	t.Parallel()
	dir := generate(t, "type Order { lines: [Line!]! tags: [String] }\ntype Line { sku: String! }\ntype Query { order: Order }\n", Config{
		Manifest: &Manifest{Types: []TypeBinding{{
			Name: "Order", Go: GoType{PkgPath: "example.com/app/ent", Name: "Order"},
			Fields: map[string]FieldBinding{
				"lines": {Kind: FieldStruct, Value: true},
				"tags":  {Kind: FieldStruct, Value: true},
			},
		}}},
	})
	out, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`func(v *ent.Order) []model.Line { return v.Lines }`,
		`func(v *ent.Order) []*string { return v.Tags }`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("generated code is missing:\n  %s\n%s", want, out)
		}
	}
}
