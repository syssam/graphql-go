package schema

import (
	"github.com/syssam/velox"
	"github.com/syssam/velox/contrib/graphql"
	"github.com/syssam/velox/schema/edge"
	"github.com/syssam/velox/schema/field"
	"github.com/syssam/velox/schema/index"
	"github.com/syssam/velox/schema/mixin"
)

// Customer places orders.
type Customer struct{ velox.Schema }

// Fields returns the columns after the ID. The email is personal data:
// masked for anyone without the scope (authz.go).
func (Customer) Fields() []velox.Field {
	return []velox.Field{
		field.String("name").NotEmpty(),
		field.String("email").NotEmpty().Unique().
			Annotations(requiresScopes("customer:pii")),
	}
}

// Edges returns the customer's orders.
func (Customer) Edges() []velox.Edge {
	return []velox.Edge{
		edge.To("orders", Order.Type).Annotations(noInputs),
	}
}

// Annotations gives customers a root field and velox's create and update.
// Customer is a federation entity too, declared in sdl/customer.graphql.
func (Customer) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField(), editable}
}

// Order has no velox mutations. It is created by placeOrder and moves
// through its states by payOrder, shipOrder and cancelOrder (sdl/order.graphql),
// each of which checks the state it moves from.
type Order struct{ velox.Schema }

// Mixin adds created_at and updated_at.
func (Order) Mixin() []velox.Mixin {
	return []velox.Mixin{mixin.Time{}}
}

// Fields returns the columns after the ID and the mixin's.
func (Order) Fields() []velox.Field {
	return []velox.Field{
		field.Int64("customer_id").Annotations(fkOnly),
		field.Int64("warehouse_id").Annotations(fkOnly),
		field.Enum("status").Values("PENDING", "PAID", "SHIPPED", "CANCELLED").Default("PENDING").
			Annotations(graphql.WhereOps()),
	}
}

// Edges returns the customer, the warehouse the items were taken from,
// which is where a cancellation puts them back, and the order's lines.
func (Order) Edges() []velox.Edge {
	return []velox.Edge{
		edge.From("customer", Customer.Type).Ref("orders").Unique().Required().
			Field("customer_id").Annotations(graphql.WhereEdge()),
		edge.From("warehouse", Warehouse.Type).Ref("orders").Unique().Required().Field("warehouse_id"),
		edge.To("items", OrderItem.Type),
	}
}

// Indexes keys both foreign keys. customer_id is also the column a
// customer's every order read is narrowed by (internal/service/readrules.go).
func (Order) Indexes() []velox.Index {
	return []velox.Index{index.Fields("customer_id"), index.Fields("warehouse_id")}
}

// Annotations makes orders a Relay connection; Order is a federation
// entity too, declared in sdl/order.graphql.
// totalCents is computed, not stored: its resolver sums every item.
func (Order) Annotations() []velox.Annotation {
	return []velox.Annotation{
		graphql.QueryField(),
		graphql.RelayConnection(),
		graphql.Resolvers(
			graphql.Map("totalCents", "Int!").
				WithComment("Sum of quantity times unit price over the items."),
		),
	}
}

// OrderItem has no mutations: a line is written by placeOrder, at the price
// the product had then, and never edited.
type OrderItem struct{ velox.Schema }

// Fields returns the columns after the ID.
func (OrderItem) Fields() []velox.Field {
	return []velox.Field{
		field.Int64("order_id").Annotations(fkOnly),
		field.Int64("product_id").Annotations(fkOnly),
		field.Int64("quantity").Positive(),
		field.Int64("unit_price_cents").NonNegative(),
	}
}

// Edges returns the order the line is in and the product it is of.
func (OrderItem) Edges() []velox.Edge {
	return []velox.Edge{
		edge.From("order", Order.Type).Ref("items").Unique().Required().Field("order_id"),
		edge.From("product", Product.Type).Ref("order_items").Unique().Required().Field("product_id"),
	}
}

// Indexes keys both foreign keys: an order's lines, and a product's.
func (OrderItem) Indexes() []velox.Index {
	return []velox.Index{index.Fields("order_id"), index.Fields("product_id")}
}

// Annotations gives order lines a root field.
func (OrderItem) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField()}
}
