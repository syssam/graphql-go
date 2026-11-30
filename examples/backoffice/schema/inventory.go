package schema

import (
	"github.com/syssam/velox"
	"github.com/syssam/velox/contrib/graphql"
	"github.com/syssam/velox/dialect/sqlschema"
	"github.com/syssam/velox/schema/edge"
	"github.com/syssam/velox/schema/field"
	"github.com/syssam/velox/schema/index"
)

// Warehouse holds stock and fulfils orders.
type Warehouse struct{ velox.Schema }

// Fields returns the columns after the ID.
func (Warehouse) Fields() []velox.Field {
	return []velox.Field{
		field.String("name").NotEmpty().Unique(),
	}
}

// Edges returns the warehouse's stock rows and the orders taken from it.
func (Warehouse) Edges() []velox.Edge {
	return []velox.Edge{
		edge.To("stocks", Stock.Type).Annotations(noInputs),
		edge.To("orders", Order.Type).Annotations(noInputs),
	}
}

// Annotations gives warehouses a root field and velox's create and update.
func (Warehouse) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField(), editable}
}

// Stock is how many of one product one warehouse holds. createStock opens
// the row; after that the count only moves by adjustStock, placeOrder and
// cancelOrder, none of which can take it below zero.
type Stock struct{ velox.Schema }

// Fields returns the columns after the ID.
func (Stock) Fields() []velox.Field {
	return []velox.Field{
		field.Int64("warehouse_id").Annotations(fkOnly),
		field.Int64("product_id").Annotations(fkOnly),
		field.Int64("quantity").NonNegative(),
	}
}

// Edges returns the warehouse and the product the count is of.
func (Stock) Edges() []velox.Edge {
	return []velox.Edge{
		edge.From("warehouse", Warehouse.Type).Ref("stocks").Unique().Required().Field("warehouse_id"),
		edge.From("product", Product.Type).Ref("stocks").Unique().Required().Field("product_id"),
	}
}

// Indexes makes (warehouse, product) one row. Without it two rows could
// hold the same product, and taking stock would pick one of them. It leads
// with warehouse_id, so product_id has an index of its own: a product's
// stock levels, and the check a product delete makes.
func (Stock) Indexes() []velox.Index {
	return []velox.Index{
		index.Fields("warehouse_id", "product_id").Unique(),
		index.Fields("product_id"),
	}
}

// Annotations gives stock a root field and a create, and the database a
// CHECK of its own on the count. NonNegative() runs on what velox writes,
// and an addition is not a value it sees: the next code path that forgets
// Take's and adjustStock's WHERE quantity >= n would take the count below
// zero in silence. The CHECK refuses that on every dialect.
func (Stock) Annotations() []velox.Annotation {
	return []velox.Annotation{
		graphql.QueryField(),
		graphql.Mutations(graphql.MutationCreate),
		sqlschema.Checks(map[string]string{"stocks_quantity_non_negative": "quantity >= 0"}),
	}
}
