package order

import (
	"context"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/apperr"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// errSignIn is what an anonymous caller gets for any order, read or written:
// UNAUTHENTICATED, which a client answers by signing in, where
// INTERNAL_SERVER_ERROR says the server is broken.
var errSignIn = apperr.New(apperr.Unauthenticated, "sign in to see or change orders")

// ownerOf is whose orders the viewer may touch: every customer's for staff
// (all), their own for a customer, and an error for nobody, failing closed
// rather than falling through to every order.
func ownerOf(ctx context.Context) (customerID int64, all bool, err error) {
	v := viewer.From(ctx)
	switch {
	case v.Staff:
		return 0, true, nil
	case v.Anonymous():
		return 0, false, errSignIn
	}
	return v.CustomerID, false, nil
}

// Filter narrows every statement on an order or an order line to the
// viewer's own: the lists, a lookup by id, a customer's orders, every edge
// read that reaches one, and every update and delete. velox ANDs it into
// the statement, so it is one indexed condition whatever the table's size --
// and the same one for a read and for a write, which is the point: a filter
// on reads alone let a customer pay someone else's order and be told only
// that it was not found.
//
// A line is the viewer's when its order is. Lines are reachable without an
// order -- the orderItems root, orderItem(id), Product.orderItems -- so
// narrowing orders alone left every customer's purchases readable by
// anyone. Its condition is that the line's order exists: velox narrows
// that subquery by this same filter, to orders.customer_id = ?, on that
// column's index.
func Filter(ctx context.Context, entity string) (velox.Predicate, error) {
	id, all, err := ownerOf(ctx)
	switch {
	case err != nil:
		return velox.Predicate{}, err
	case all:
		return velox.Allow(), nil
	case entity == veloxgen.TypeOrderItem:
		return velox.Predicate(veloxgen.OrderItems.Order.Has()), nil
	}
	return velox.Predicate(veloxgen.Orders.CustomerID.EQ(id)), nil
}
