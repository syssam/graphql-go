package graphql

import (
	"context"
	"strings"
	"testing"
)

const costDirectiveDecls = `
directive @cost(weight: Int!) on ARGUMENT_DEFINITION | ENUM | FIELD_DEFINITION | INPUT_FIELD_DEFINITION | OBJECT | SCALAR
directive @listSize(assumedSize: Int, slicingArguments: [String!], sizedFields: [String!], requireOneSlicingArgument: Boolean = true) on FIELD_DEFINITION
`

type cdAddress struct{ Street string }

type cdUser struct{ ID ID }

type cdEdge struct {
	Node   *cdUser
	Cursor string
}

type cdConn struct {
	Edges []cdEdge
	Total int
}

type cdPage struct {
	First *int
	Limit *int
}

// costDirectiveSchema builds the schema the directive tests share. sdl is
// the declarations, so a test can spell the directives another way.
func costDirectiveSchema(t *testing.T, decls string, cost, listSize string) *Schema {
	t.Helper()
	r := strings.NewReplacer("@cost", "@"+cost, "@listSize", "@"+listSize)
	sdl := decls + r.Replace(`
		type Address @cost(weight: 5) { street: String! }
		type User {
			id: ID!
			address: Address!
			home: Address! @cost(weight: 2)
			heavy: String! @cost(weight: 7)
			all: [User!]! @listSize(assumedSize: 3)
			none: [User!]! @listSize(assumedSize: 0)
			friends(limit: Int, first: Int): [User!]! @listSize(slicingArguments: ["limit", "first"])
		}
		type UserEdge { node: User! cursor: String! }
		type UserConnection { edges: [UserEdge!]! total: Int! }
		type Query {
			me: User!
			users(first: Int, limit: Int): [User!]! @listSize(slicingArguments: ["limit"])
			conn(first: Int, limit: Int): UserConnection! @listSize(slicingArguments: ["first"], sizedFields: ["edges"])
		}
	`)
	users := func(context.Context, *cdUser) ([]*cdUser, error) { return nil, nil }
	s, err := NewSchema(SDL(sdl),
		Object[cdAddress]("Address", Field("street", func(a *cdAddress) string { return a.Street })),
		Object[cdUser]("User",
			Field("id", func(u *cdUser) ID { return u.ID }),
			Field("address", func(*cdUser) *cdAddress { return &cdAddress{} }),
			Field("home", func(*cdUser) *cdAddress { return &cdAddress{} }),
			Field("heavy", func(*cdUser) string { return "" }),
			Resolve("all", users),
			Resolve("none", users),
			ResolveArgs("friends", func(context.Context, *cdUser, cdPage) ([]*cdUser, error) { return nil, nil }),
		),
		Object[cdEdge]("UserEdge",
			Field("node", func(e *cdEdge) *cdUser { return e.Node }),
			Field("cursor", func(e *cdEdge) string { return e.Cursor }),
		),
		Object[cdConn]("UserConnection",
			Field("edges", func(c *cdConn) []cdEdge { return c.Edges }),
			Field("total", func(c *cdConn) int { return c.Total }),
		),
		Query(
			Field("me", func(Root) *cdUser { return &cdUser{ID: "1"} }),
			ResolveArgs("users", func(context.Context, Root, cdPage) ([]*cdUser, error) { return nil, nil }),
			ResolveArgs("conn", func(context.Context, Root, cdPage) (*cdConn, error) { return &cdConn{}, nil }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func directiveSchema(t *testing.T) *Schema {
	t.Helper()
	return costDirectiveSchema(t, costDirectiveDecls, "cost", "listSize")
}

func TestCostDirectiveWeighsAField(t *testing.T) {
	s := directiveSchema(t)
	if got := connCost(t, s, QueryCost{}, `{ me { heavy } }`); got != 8 {
		t.Fatalf("cost = %d, want 1 + 7 = 8", got)
	}
}

// QueryCost.FieldWeight is the operator's and the directive is the schema
// author's: a deployment that has set a weight keeps it.
func TestFieldWeightWinsOverTheCostDirective(t *testing.T) {
	s := directiveSchema(t)
	cfg := QueryCost{FieldWeight: map[string]int{"User.heavy": 2}}
	if got := connCost(t, s, cfg, `{ me { heavy } }`); got != 3 {
		t.Fatalf("cost = %d, want 1 + 2 = 3", got)
	}
}

func TestCostDirectiveWeighsActualCost(t *testing.T) {
	s := directiveSchema(t)
	resp := run(t, NewExecutor(s, WithQueryCost(QueryCost{Report: true, Actual: true})), `{ me { heavy } }`, "")
	cost, _ := resp.Extensions["cost"].(map[string]any)
	if cost == nil || cost["actualQueryCost"] != 8 {
		t.Fatalf("extensions.cost = %v, want actualQueryCost 8", resp.Extensions["cost"])
	}
}

// @cost on an object type weighs every field that returns it, as Apollo's
// type Address @cost(weight: 5) does, and the field's own @cost wins.
func TestCostDirectiveOnAnObjectWeighsTheFieldsReturningIt(t *testing.T) {
	s := directiveSchema(t)
	if got := connCost(t, s, QueryCost{}, `{ me { address { street } } }`); got != 7 {
		t.Fatalf("cost = %d, want 1 + 5 + 1 = 7", got)
	}
	if got := connCost(t, s, QueryCost{}, `{ me { home { street } } }`); got != 4 {
		t.Fatalf("cost = %d, want 1 + 2 + 1 = 4", got)
	}
}

func TestListSizeAssumedSizeReplacesTheDefault(t *testing.T) {
	s := directiveSchema(t)
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ me { all { id } } }`); got != 5 {
		t.Fatalf("cost = %d, want 1 + (1 + 1*3) = 5", got)
	}
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ me { none { id } } }`); got != 2 {
		t.Fatalf("cost = %d, want 1 + 1 + 0 = 2", got)
	}
}

func TestListSizeSlicingArgumentsReplaceTheGlobalOnes(t *testing.T) {
	s := directiveSchema(t)
	cfg := QueryCost{DefaultListSize: 10}
	if got := connCost(t, s, cfg, `{ users(limit: 4) { id } }`); got != 5 {
		t.Fatalf("limit: 4 cost %d, want 1 + 4 = 5", got)
	}
	// first is a global list argument but not one this field slices by.
	if got := connCost(t, s, cfg, `{ users(first: 4) { id } }`); got != 11 {
		t.Fatalf("first: 4 cost %d, want 1 + 10 = 11", got)
	}
	// Several supplied: the largest, as with the global arguments.
	if got := connCost(t, s, cfg, `{ me { friends(limit: 2, first: 6) { id } } }`); got != 8 {
		t.Fatalf("limit: 2, first: 6 cost %d, want 1 + (1 + 6) = 8", got)
	}
}

// sizedFields sends the connection's page size to the named list below it
// and nowhere else, without QueryCost.Connections.
func TestListSizeSizedFieldsPricesOnlyTheNamedList(t *testing.T) {
	s := directiveSchema(t)
	q := `{ conn(first: 3) { total edges { cursor node { id } } } }`
	// conn 1 + total 1 + edges (1 + 3 * (cursor 1 + node 1 + id 1))
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, q); got != 12 {
		t.Fatalf("cost = %d, want 12", got)
	}
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ conn { edges { cursor } } }`); got != 12 {
		t.Fatalf("no page size cost = %d, want 1 + (1 + 10*1) = 12", got)
	}
	// limit is not a slicing argument of conn.
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ conn(limit: 3) { edges { cursor } } }`); got != 12 {
		t.Fatalf("limit: 3 cost = %d, want 12", got)
	}
}

// The directives describe a cost model; without one configured, the
// fallback oc.Cost() reports stays what it was.
func TestCostDirectivesNeedWithQueryCost(t *testing.T) {
	s := directiveSchema(t)
	var got int
	e := NewExecutor(s, WithOperationInterceptor(OperationInterceptorFunc(
		func(ctx context.Context, oc *OperationContext, next OperationHandler) *Response {
			got = oc.Cost()
			return next(ctx, oc)
		})))
	run(t, e, `{ me { heavy all { id } } }`, "")
	if got != 4 {
		t.Fatalf("oc.Cost() = %d, want 1 + 1 + (1 + 1*1) = 4", got)
	}
}

func TestCostDirectivesUnderFederationSpellings(t *testing.T) {
	link := `directive @link(url: String!, as: String, for: String, import: [String]) repeatable on SCHEMA
`
	ns := link + `extend schema @link(url: "https://specs.apollo.dev/federation/v2.9", import: ["@key"])
directive @federation__cost(weight: Int!) on FIELD_DEFINITION | OBJECT
directive @federation__listSize(assumedSize: Int, slicingArguments: [String!], sizedFields: [String!], requireOneSlicingArgument: Boolean = true) on FIELD_DEFINITION
`
	s := costDirectiveSchema(t, ns, "federation__cost", "federation__listSize")
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ me { heavy all { id } } }`); got != 12 {
		t.Fatalf("namespaced cost = %d, want 1 + 7 + (1 + 3) = 12", got)
	}
	renamed := link + `extend schema @link(url: "https://specs.apollo.dev/federation/v2.9", import: [{name: "@cost", as: "@price"}])
directive @price(weight: Int!) on FIELD_DEFINITION | OBJECT
directive @listSize(assumedSize: Int, slicingArguments: [String!], sizedFields: [String!], requireOneSlicingArgument: Boolean = true) on FIELD_DEFINITION
`
	s = costDirectiveSchema(t, renamed, "price", "listSize")
	if got := connCost(t, s, QueryCost{}, `{ me { heavy } }`); got != 8 {
		t.Fatalf("renamed cost = %d, want 8", got)
	}
}

// IBM's specification declares weight as a String holding a number.
func TestCostDirectiveAcceptsAStringWeight(t *testing.T) {
	decls := strings.Replace(costDirectiveDecls, "weight: Int!", "weight: String!", 1)
	sdl := decls + `type Query { a: String! @cost(weight: "7") }`
	s, err := NewSchema(SDL(sdl), Query(Field("a", func(Root) string { return "" })))
	if err != nil {
		t.Fatal(err)
	}
	if got := connCost(t, s, QueryCost{}, `{ a }`); got != 7 {
		t.Fatalf("cost = %d, want 7", got)
	}
}

// A directive of the same name with another shape is someone else's, and is
// neither read nor refused.
func TestAForeignCostDirectiveIsIgnored(t *testing.T) {
	sdl := `directive @cost(complexity: Int) on FIELD_DEFINITION
directive @listSize(max: Int) on FIELD_DEFINITION
type Query { a: [String!]! @cost(complexity: 9) @listSize(max: 2) }`
	s, err := NewSchema(SDL(sdl), Query(Field("a", func(Root) []string { return nil })))
	if err != nil {
		t.Fatal(err)
	}
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ a }`); got != 1 {
		t.Fatalf("cost = %d, want 1", got)
	}
}

func TestMalformedCostDirectivesAreBuildErrors(t *testing.T) {
	cases := map[string]struct{ sdl, want string }{
		"fractional weight": {`type Query { a: String! @cost(weight: "1.5") }`, `Query.a: @cost(weight:)`},
		"word weight":       {`type Query { a: String! @cost(weight: "x") }`, `Query.a: @cost(weight:)`},
		"enum weight":       {`type Query { a: String! @cost(weight: HIGH) }`, `Query.a: @cost(weight:)`},
		"huge weight":       {`type Query { a: String! @cost(weight: 99999999999) }`, `Query.a: @cost(weight:)`},
		"interface field": {`interface N { a: String! @cost(weight: 2) } type Query implements N { a: String! }`,
			`N.a: @cost is not allowed on an interface field`},
		"negative size":   {`type Query { a: [String!]! @listSize(assumedSize: -1) }`, `Query.a: @listSize(assumedSize:)`},
		"string size":     {`type Query { a: [String!]! @listSize(assumedSize: "3") }`, `Query.a: @listSize(assumedSize:)`},
		"missing arg":     {`type Query { a: [String!]! @listSize(slicingArguments: ["first"]) }`, `"first" is not an argument of Query.a`},
		"non-int arg":     {`type Query { a(first: String): [String!]! @listSize(slicingArguments: ["first"]) }`, `"first" is not an Int argument`},
		"nested path":     {`type Query { a(first: Int): [String!]! @listSize(slicingArguments: ["p.first"]) }`, `"p.first" is not an argument of Query.a`},
		"not strings":     {`type Query { a(first: Int): [String!]! @listSize(slicingArguments: [1]) }`, `Query.a: @listSize(slicingArguments:)`},
		"sized not field": {`type Query { a: Q2! @listSize(sizedFields: ["edges"]) } type Q2 { b: String! }`, `"edges" is not a field of Q2`},
		"sized not list":  {`type Query { a: Q2! @listSize(sizedFields: ["b"]) } type Q2 { b: String! }`, `"b" of Q2 is not a list`},
		"require type":    {`type Query { a: [String!]! @listSize(requireOneSlicingArgument: 3) }`, `Query.a: @listSize(requireOneSlicingArgument:)`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			decls := costDirectiveDecls
			if strings.Contains(c.sdl, `weight: "`) {
				decls = strings.Replace(decls, "weight: Int!", "weight: String!", 1)
			}
			_, err := NewSchema(SDL(decls+c.sdl), Options())
			if err == nil {
				t.Fatal("NewSchema succeeded")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error does not mention %q:\n%v", c.want, err)
			}
		})
	}
}

type cdPet interface{ cdPet() }

type cdCat struct{}

type cdDog struct{}

func (cdCat) cdPet() {}
func (cdDog) cdPet() {}

type cdKidsArgs struct{ N *int }

// An implementing field without @listSize takes the interface field's, and
// a field returning an interface weighs what its costliest member's @cost
// says.
func TestCostDirectivesThroughAnInterface(t *testing.T) {
	sdl := costDirectiveDecls + `
		interface Pet { name: String! kids(n: Int): [Pet!]! @listSize(slicingArguments: ["n"]) }
		type Cat implements Pet @cost(weight: 4) { name: String! kids(n: Int): [Pet!]! }
		type Dog implements Pet { name: String! kids(n: Int): [Pet!]! }
		type Query { cat: Cat! }
	`
	kids := func(context.Context, *cdCat, cdKidsArgs) ([]cdPet, error) { return nil, nil }
	s, err := NewSchema(SDL(sdl),
		Interface[cdPet]("Pet"),
		Object[cdCat]("Cat", Field("name", func(*cdCat) string { return "" }), ResolveArgs("kids", kids)),
		Object[cdDog]("Dog", Field("name", func(*cdDog) string { return "" }),
			ResolveArgs("kids", func(context.Context, *cdDog, cdKidsArgs) ([]cdPet, error) { return nil, nil })),
		Query(Field("cat", func(Root) *cdCat { return &cdCat{} })),
	)
	if err != nil {
		t.Fatal(err)
	}
	// cat 4 + kids (max(Cat 4, Dog 1) + 2 * name 1)
	if got := connCost(t, s, QueryCost{DefaultListSize: 10}, `{ cat { kids(n: 2) { name } } }`); got != 10 {
		t.Fatalf("cost = %d, want 4 + 4 + 2 = 10", got)
	}
}
