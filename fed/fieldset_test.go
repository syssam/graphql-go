package fed_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/syssam/graphql-go/fed"
)

// fieldSetSDL is a subgraph whose @requires and @provides take the given
// field sets: Product.shippingCost requires from Product, and
// Review.product provides into Product.
func fieldSetSDL(requires, provides string) string {
	return `
interface Item { weight: Float! }
type Box implements Item { weight: Float! depth: Int! }
type Dimensions { width: Int! height: Int! }
type User @key(fields: "id") { id: ID! }
type Product @key(fields: "sku") {
  sku: String!
  weight: Float! @external
  size: Dimensions! @external
  parts: [Box!]! @external
  contents: Item! @external
  price(currency: String): Int! @external
  shippingCost: Float! @requires(fields: ` + strconv.Quote(requires) + `)
}
type Review @key(fields: "id") {
  id: ID!
  body: String! @provides(fields: "x")
  product: Product! @provides(fields: ` + strconv.Quote(provides) + `)
  products: [Product!]! @provides(fields: "weight")
}
type Query { review: Review }
`
}

func subgraphErr(sdl string) error {
	_, _, err := fed.Subgraph(sdl, fed.Resolver("User", resolveUser), fed.Resolver("Product", resolveUser), fed.Resolver("Review", resolveUser))
	return err
}

// A @requires or @provides naming a field its type does not have is a typo
// the router finds at the first fetch, as a null or an error, or composition
// finds in another pipeline. The SDL is in hand at start-up, so it is checked
// with the rules @key already follows, less the ones only a key has.
func TestSubgraphChecksRequiresAndProvidesFieldSets(t *testing.T) {
	for _, tc := range []struct {
		name               string
		requires, provides string
		want               []string // empty: accepted
	}{
		{name: "valid", requires: "weight", provides: "weight"},
		{name: "nested", requires: "size { width height }", provides: "size { width }"},
		{name: "a list", requires: "parts { weight depth }", provides: "parts { depth }"},
		{name: "an interface with a fragment", requires: "contents { weight ... on Box { depth } }", provides: "contents { __typename }"},
		{name: "arguments in requires", requires: `price(currency: "EUR")`, provides: "weight"},

		{name: "requires typo", requires: "wieght", provides: "weight", want: []string{"@requires", "Product.shippingCost", "wieght"}},
		{name: "provides typo", requires: "weight", provides: "wieght", want: []string{"@provides", "Review.product", "wieght"}},
		{name: "nested typo", requires: "size { widht }", provides: "weight", want: []string{"Dimensions", "widht"}},
		{name: "fragment typo", requires: "contents { ... on Box { dpeth } }", provides: "weight", want: []string{"Box", "dpeth"}},
		{name: "unknown fragment type", requires: "contents { ... on Crate { depth } }", provides: "weight", want: []string{"Crate"}},
		{name: "named fragment", requires: "...F", provides: "weight", want: []string{"@requires", "fragment"}},
		{name: "alias", requires: "w: weight", provides: "weight", want: []string{"@requires", "alias"}},
		{name: "directive", requires: "weight", provides: "weight @skip(if: true)", want: []string{"@provides", "@skip"}},
		{name: "composite without selection", requires: "size", provides: "weight", want: []string{"@requires", "size {"}},
		{name: "leaf with selection", requires: "weight { x }", provides: "weight", want: []string{"@requires", "weight"}},
		{name: "arguments in provides", requires: "weight", provides: `price(currency: "EUR")`, want: []string{"@provides", "argument"}},
		{name: "declared arguments in provides", requires: "weight", provides: "price", want: []string{"@provides", "arguments"}},
		{name: "malformed", requires: "size {", provides: "weight", want: []string{"@requires", "Product.shippingCost"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// body provides from a String, which has no fields to provide;
			// every case but that one's own leaves it out.
			sdl := strings.Replace(fieldSetSDL(tc.requires, tc.provides), ` @provides(fields: "x")`, "", 1)
			err := subgraphErr(sdl)
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatalf("a valid field set was rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want an error naming %q", tc.want)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("err = %v, want one naming %q", err, tc.want)
				}
			}
		})
	}
}

// @provides names fields of the type the field returns, so a field returning
// a scalar or an enum has nothing to provide (PROVIDES_ON_NON_OBJECT_FIELD),
// and the error says that rather than what the field set selects.
func TestSubgraphRejectsProvidesOnALeafField(t *testing.T) {
	for _, tc := range []struct{ name, sdl, want string }{
		{"a scalar", fieldSetSDL("weight", "weight"), "String"},
		{"an enum", strings.Replace(fieldSetSDL("weight", "weight"), "body: String!", "body: Mood!", 1) + "enum Mood { GLAD }", "Mood"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := subgraphErr(tc.sdl)
			for _, w := range []string{"@provides", "Review.body", tc.want, "only a field returning an object"} {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Fatalf("err = %v, want one naming %q", err, w)
				}
			}
		})
	}
}

// A @requires with no fields argument does not compose; one under another
// spelling is the same directive and checked the same.
func TestSubgraphChecksRequiresUnderEverySpelling(t *testing.T) {
	for _, tc := range []struct{ name, sdl, want string }{
		{"no fields", `type Product @key(fields: "sku") { sku: String! weight: Float! @external cost: Float! @requires }`, "fields"},
		{"namespaced", `extend schema @link(url: "https://specs.apollo.dev/federation/v2.3")
type Product @federation__key(fields: "sku") { sku: String! weight: Float! @federation__external cost: Float! @federation__requires(fields: "wieght") }`, "wieght"},
		{"renamed", `extend schema @link(url: "https://specs.apollo.dev/federation/v2.3", import: ["@key", "@external", {name: "@requires", as: "@needs"}])
type Product @key(fields: "sku") { sku: String! weight: Float! @external cost: Float! @needs(fields: "wieght") }`, "wieght"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := fed.Subgraph(tc.sdl+"\ntype Query { hello: String }", fed.Resolver("Product", resolveUser))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Product.cost") {
				t.Fatalf("err = %v, want one naming Product.cost and %q", err, tc.want)
			}
		})
	}
}
