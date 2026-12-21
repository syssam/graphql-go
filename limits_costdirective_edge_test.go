package graphql

import (
	"context"
	"strings"
	"testing"
)

type cdeArgs struct{ N *int }

type cdeFirst struct{ First *int }

// A field returning an interface weighs its costliest member, and a member
// with no @cost weighs the default of one. Starting the search at one made a
// union of zero-weight members weigh one, where the members say zero.
func TestReturnWeightOfZeroWeightMembers(t *testing.T) {
	for _, tc := range []struct {
		name, dog string
		want      int
	}{
		{"every member zero", "@cost(weight: 0)", 1},
		{"zero and unannotated", "", 2},
		{"zero and three", "@cost(weight: 3)", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sdl := costDirectiveDecls + `
				interface Pet { name: String! }
				type Cat implements Pet @cost(weight: 0) { name: String! }
				type Dog implements Pet ` + tc.dog + ` { name: String! }
				type Query { pet: Pet! }
			`
			s, err := NewSchema(SDL(sdl),
				Interface[cdPet]("Pet"),
				Object[cdCat]("Cat", Field("name", func(*cdCat) string { return "" })),
				Object[cdDog]("Dog", Field("name", func(*cdDog) string { return "" })),
				Query(Field("pet", func(Root) cdPet { return &cdCat{} })),
			)
			if err != nil {
				t.Fatal(err)
			}
			if got := connCost(t, s, QueryCost{}, `{ pet { name } }`); got != tc.want {
				t.Fatalf("cost = %d, want pet's weight + name 1 = %d", got, tc.want)
			}
		})
	}
}

// sizedFields sends the page size to the named lists below a field. When that
// field is itself a list, its own length was priced at one: the page size is
// the named lists', so nothing priced how many connections there are. It is
// the default list size, which errs high, as every other unknown length does.
func TestListSizeSizedFieldsOnAListReturningField(t *testing.T) {
	sdl := costDirectiveDecls + `
		type UserEdge { cursor: String! }
		type UserConnection { edges: [UserEdge!]! }
		type Query { conns(first: Int): [UserConnection!]! @listSize(slicingArguments: ["first"], sizedFields: ["edges"]) }
	`
	s, err := NewSchema(SDL(sdl),
		Object[cdEdge]("UserEdge", Field("cursor", func(e *cdEdge) string { return e.Cursor })),
		Object[cdConn]("UserConnection", Field("edges", func(c *cdConn) []cdEdge { return c.Edges })),
		Query(ResolveArgs("conns", func(context.Context, Root, cdeFirst) ([]*cdConn, error) { return nil, nil })),
	)
	if err != nil {
		t.Fatal(err)
	}
	// conns 1 + 10 connections * edges (1 + 3 * cursor 1)
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ conns(first: 3) { edges { cursor } } }`); got != 41 {
		t.Fatalf("cost = %d, want 1 + 10 * (1 + 3) = 41", got)
	}
}

// A field with no @listSize of its own inherits the one its interfaces
// declare. Two that disagree left the answer to the order of the implements
// clause, so the schema says which by declaring it on the field.
func TestListSizeInheritedFromDisagreeingInterfaces(t *testing.T) {
	build := func(b string) error {
		sdl := costDirectiveDecls + `
			interface A { kids(n: Int): [T!]! @listSize(assumedSize: 2) }
			interface B { kids(n: Int): [T!]! ` + b + ` }
			type T implements A & B { kids(n: Int): [T!]! }
			type Query { t: T! }
		`
		_, err := NewSchema(SDL(sdl),
			Object[cdUser]("T", ResolveArgs("kids", func(context.Context, *cdUser, cdeArgs) ([]*cdUser, error) { return nil, nil })),
			Query(Field("t", func(Root) *cdUser { return &cdUser{} })),
		)
		return err
	}
	if err := build(`@listSize(assumedSize: 7)`); err == nil || !strings.Contains(err.Error(), "T.kids") {
		t.Fatalf("NewSchema = %v; want an error naming T.kids", err)
	}
	if err := build(`@listSize(assumedSize: 2)`); err != nil {
		t.Fatalf("NewSchema refused interfaces that agree: %v", err)
	}
	if err := build(``); err != nil {
		t.Fatalf("NewSchema refused one interface declaring @listSize: %v", err)
	}
}
