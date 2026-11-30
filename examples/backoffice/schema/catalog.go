// Package schema declares the entities velox generates the ORM and the SDL
// from. It is the only source of either: veloxgen/ and graph/ are both
// output.
//
// The entities are declared in three files by the part of the shop they
// describe; the code generated from them, and internal/service, has one
// package per entity:
//
//	catalog.go    Category, Product
//	sales.go      Customer, Order, OrderItem
//	inventory.go  Warehouse, Stock
//
// What velox would generate is not what the API should offer. Its create and
// update inputs write any column and any edge, so the entities whose rows
// carry business rules -- an order's status, an item's price, a stock count --
// get none, and their changes are hand-written operations in sdl/. The
// others keep velox's create and update, minus the edges that would let a
// client move rows between parents (noInputs).
//
// Each foreign key is a field its edge names (category_id behind category),
// so the entity carries the id and GraphQL shows the edge in its place.
package schema

import (
	"github.com/syssam/velox"
	"github.com/syssam/velox/contrib/graphql"
	"github.com/syssam/velox/schema/edge"
	"github.com/syssam/velox/schema/field"
	"github.com/syssam/velox/schema/index"
)

// Category groups products.
type Category struct{ velox.Schema }

// Fields returns the columns after the ID. The name is filterable, which is
// also what lets products filter by category: hasCategoryWith takes a
// CategoryWhereInput.
func (Category) Fields() []velox.Field {
	return []velox.Field{
		field.String("name").NotEmpty().Unique().Annotations(graphql.WhereOps()),
	}
}

// Edges returns the category's products.
func (Category) Edges() []velox.Edge {
	return []velox.Edge{
		edge.To("products", Product.Type).Annotations(noInputs),
	}
}

// Annotations gives categories a root field and velox's create and update.
func (Category) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField(), editable}
}

// Product is something the shop sells.
type Product struct{ velox.Schema }

// Fields returns the columns after the ID. Filtering is opt-in per field: a
// column is not filterable until it has WhereOps.
func (Product) Fields() []velox.Field {
	return []velox.Field{
		field.Int64("category_id").Annotations(fkOnly),
		field.String("sku").NotEmpty().Unique().Annotations(graphql.WhereOps()),
		field.String("name").NotEmpty().
			Annotations(graphql.OrderField("NAME"), graphql.WhereOps()),
		field.Int64("price_cents").NonNegative().
			Annotations(graphql.OrderField("PRICE"), graphql.WhereOps()),
	}
}

// Edges returns the product's category, and its stock and order lines,
// which belong to the product and are created through their own
// operations. Stock levels are internal: an empty list to shoppers, and
// not queried for them (authz.go).
func (Product) Edges() []velox.Edge {
	return []velox.Edge{
		edge.From("category", Category.Type).Ref("products").Unique().Required().
			Field("category_id").Annotations(graphql.WhereEdge()),
		edge.To("stocks", Stock.Type).Annotations(noInputs, requiresScopes("inventory:read")),
		edge.To("order_items", OrderItem.Type).Annotations(noInputs),
	}
}

// Indexes keys the foreign key: a category's products, and the check a
// category delete makes, read by it.
func (Product) Indexes() []velox.Index {
	return []velox.Index{index.Fields("category_id")}
}

// Annotations makes products a Relay connection: products(first, after,
// where, orderBy). It is also a federation entity, declared in
// sdl/product.graphql: velox-graphql puts no directive on a type.
func (Product) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField(), graphql.RelayConnection(), editable}
}
