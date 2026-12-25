package codegen

import (
	"context"
	"strings"
	"testing"
)

// FieldNamed says which Go field or method answers and AutoBind reads the
// rest off the type, as it does for @goField(name:).

const namedSource = `package ent

import "context"

type Line struct{ SKU string }

type Lines []*Line

type Order struct {
	UUID   string
	Raw    []Line
	Named  Lines
	Hidden []Line ` + "`json:\"-\"`" + `
}

func (o *Order) Items() []Line { return o.Raw }

func (o *Order) Found(ctx context.Context, n int) ([]*Line, error) { return nil, nil }

func (o *Order) Title() string { return "" }

func (o *Order) Aliased() Lines { return nil }

func (o *Order) First() *Line { return nil }

func (o *Order) Many() (int, int, int) { return 0, 0, 0 }
`

const namedSDL = `type Order { id: ID! raw: [Line!]! items: [Line!]! named: [Line!]! hidden: [Line!]! found(n: Int!): [Line!]! title: String aliased: [Line!]! party: Party }
interface Party { sku: String! }
type Line implements Party { sku: String! }
type Query { order: Order }
`

func namedManifest(fields map[string]string) *Manifest {
	out := map[string]FieldBinding{}
	for f, name := range fields {
		out[f] = FieldBinding{Kind: FieldNamed, GoName: name}
	}
	return &Manifest{Types: []TypeBinding{{Name: "Order", Fields: out}}}
}

func TestAFieldBoundByNameAloneIsReadOffTheGoType(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	// Each SDL field is spelled so that nothing but the entry finds it.
	sdl := namedSDL
	for _, f := range []string{"id:", "raw:", "items:", "named:", "hidden:", "found(", "title:", "aliased:", "party:"} {
		sdl = strings.Replace(sdl, " "+f, " x"+f, 1)
	}
	dir := writeEntModule(t, sdl, namedSource)
	out := autoGenerate(t, dir, Config{Manifest: namedManifest(map[string]string{
		"xid": "UUID", "xraw": "Raw", "xitems": "Items", "xnamed": "Named", "xhidden": "Hidden", "xfound": "Found", "xtitle": "Title", "xaliased": "Aliased", "xparty": "First",
	})})
	for _, want := range []string{
		`graphql.Field("xid", func(v *ent.Order) graphql.ID { return graphql.ID(v.UUID) })`,
		`graphql.Field("xraw", func(v *ent.Order) []ent.Line { return v.Raw })`,
		`graphql.Field("xitems", func(v *ent.Order) []ent.Line { return v.Items() })`,
		// Assignable and not identical: the compiler's to judge, as before.
		`graphql.Field("xnamed", func(v *ent.Order) []*ent.Line { return v.Named })`,
		// Named outright, a field its tag hides from discovery is read.
		`graphql.Field("xhidden", func(v *ent.Order) []ent.Line { return v.Hidden })`,
		`return v.Found(ctx, a.N)`,
		`graphql.Field("xaliased", func(v *ent.Order) []*ent.Line { return v.Aliased() })`,
		`graphql.Field("xparty", func(v *ent.Order) any { return v.First() })`,
		`graphql.Field("xtitle", func(v *ent.Order) string { return v.Title() })`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("generated code is missing:\n  %s", want)
		}
	}
	if t.Failed() {
		t.Fatalf("generated:\n%s", out)
	}
	buildModule(t, dir)
}

// What could only be a compile error in generated code is refused, all of it
// at once, saying what the type has.
func TestAFieldBoundByANameThatCannotAnswerIsRefused(t *testing.T) {
	t.Parallel()
	dir := writeEntModule(t, namedSDL, namedSource)
	_, err := Render(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema.graphql"}, Output: "graph", Package: "hello/graph", AutoBind: []string{"./ent"},
		Manifest: namedManifest(map[string]string{"raw": "Rows", "items": "Title", "found": "Raw", "title": "Many", "hidden": "Found"}),
	})
	if err == nil {
		t.Fatal("no refusal")
	}
	for _, want := range []string{
		"Order.raw: ent.Order has no field or method Rows",
		"Order.items: ent.Order.Title returns string, and the field needs []*ent.Line",
		"Order.found: the field takes arguments, and ent.Order.Raw is a struct field",
		"Order.title: ent.Order.Many cannot be called for it",
		"Order.hidden: ent.Order.Found cannot be called for it",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q:\n%v", want, err)
		}
	}
}

// With no AutoBind, or a type it did not read, there is nothing to look in
// and the name is a struct field, as it always was.
func TestAFieldBoundByNameIsAStructFieldWhereNothingIsRead(t *testing.T) {
	t.Parallel()
	man := namedManifest(map[string]string{"title": "Heading"})
	man.Types[0].Go = GoType{PkgPath: "example.com/app/ent", Name: "Order"}
	out := readFile(t, generate(t, namedSDL, Config{Manifest: man})+"/graph/generated.go")
	if !strings.Contains(out, `func(v *ent.Order) *string { return v.Heading }`) {
		t.Errorf("not read as a struct field:\n%s", out)
	}
	_, err := generateWith(t, namedSDL, Config{Manifest: namedManifest(map[string]string{"title": ""})})
	if err == nil || !strings.Contains(err.Error(), "Order.title") || !strings.Contains(err.Error(), "GoName") {
		t.Errorf("err = %v, want a refusal of an empty GoName", err)
	}
}
