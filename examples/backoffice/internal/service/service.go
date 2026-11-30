// Package service provides one service per entity, in
// internal/service/<entity>. A service is where an entity's rules are --
// the state an order moves through, that a stock count never goes below
// zero, which orders a viewer may touch -- and it takes and returns velox's
// types, never GraphQL's argument structs, so each entity's Handler in graph/
// is one caller of it and a job or another transport could be another.
//
// One thing it still shares with GraphQL: its rules raise *graphql.Error
// with extensions.code set, which errors.go passes through.
//
// Every rule about who may do what is a service's, whoever calls it: a write
// only staff may make calls viewer.RequireStaff, and the rows a viewer may
// read are narrowed in the query itself -- orders and their lines to the
// viewer's own, stock rows to those holding inventory:read -- so no path to
// them, root, lookup, edge or federation fetch, can go around the rule. GraphQL checks the
// same writes a second time, first: mutationGate in authz.go refuses them
// from the document before anything runs, and refuses a mutation added later
// until it is listed. How a field is shown -- a masked email, Product.stocks
// withheld without a query -- is GraphQL's, because only the plan knows what
// a query selects.
//
// The read rules, per entity, are pinned by TestEveryReadPathKeepsThePolicy.
package service

import (
	"context"

	"github.com/syssam/velox"
	"go.uber.org/fx"

	"github.com/syssam/graphql-go/examples/backoffice/internal/service/category"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/customer"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/order"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/orderitem"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/product"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/stock"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/warehouse"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
	"github.com/syssam/graphql-go/fed"
)

// Services is every service, and all the GraphQL layer is built from: gqlc's
// generated graph.Wire hands each entity's NewHandler the field named after
// the entity, so graph/product imports the product service and nothing else
// here. fx fills the struct in -- the services are built by fx, in whatever
// order they depend on one another -- and that is the last thing fx does for
// GraphQL: nothing in graph/ is registered, provided or looked up.
type Services struct {
	fx.In

	Category  *category.Service
	Product   *product.Service
	Customer  *customer.Service
	Order     *order.Service
	OrderItem *orderitem.Service
	Warehouse *warehouse.Service
	Stock     *stock.Service
}

// Entities are the federation entities, each answered by the service that
// owns the type.
func (s Services) Entities() []fed.Entity {
	return []fed.Entity{s.Product.Entity(), s.Customer.Entity(), s.Order.Entity()}
}

// Module provides every service.
var Module = fx.Module("service",
	fx.Provide(
		category.New,
		product.New,
		customer.New,
		order.New,
		orderitem.New,
		warehouse.New,
		stock.New,
	),
)

// ReadRules is the row rules of every service, as the one velox filter the
// DB is opened with (backoffice.NewDB): orders and their lines narrowed to
// the viewer's own, stock to viewers holding inventory:read. Being the DB's,
// they apply to every statement on it -- a root, an edge read, a
// federation fetch, a service's own query -- and no code path can be added
// that goes around them.
func ReadRules() velox.Option {
	return velox.WithFilter(func(ctx context.Context, _ *velox.DB, e velox.FilterEntity, op velox.Op) (velox.Predicate, error) {
		switch e.Name() {
		case veloxgen.TypeOrder, veloxgen.TypeOrderItem:
			return order.Filter(ctx, e.Name())
		case veloxgen.TypeStock:
			return stock.Filter(ctx, op)
		}
		return velox.Allow(), nil
	})
}
