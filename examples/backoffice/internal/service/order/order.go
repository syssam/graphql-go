// Package order is the order service. An order changes only through its
// operations here, and each one is a conditional update on the state it
// moves from: two requests racing to ship and cancel the same order cannot
// both win, because the second one's WHERE status = ... matches no row.
package order

import (
	"context"
	"fmt"
	"slices"

	"github.com/syssam/graphql-go/fed"
	"github.com/syssam/graphql-go/loader"
	"github.com/syssam/velox"
	"github.com/syssam/velox/contrib/graphql/veloxgql"

	"github.com/syssam/graphql-go/examples/backoffice/internal/apperr"
	"github.com/syssam/graphql-go/examples/backoffice/internal/service/stock"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var (
	orders     = veloxgen.Orders
	orderItems = veloxgen.OrderItems
	products   = veloxgen.Products
)

type Service struct {
	db     *velox.DB
	totals *loader.Loader[int64, int64]
}

func New(db *velox.DB) *Service {
	s := &Service{db: db}
	s.totals = loader.New(s.sumTotals)
	return s
}

// PageArgs is a Relay page request, in velox's own types and in the order
// the generated args hold them, so a caller converts rather than copies.
type PageArgs struct {
	After  *veloxgql.Cursor
	First  *int
	Before *veloxgql.Cursor
	Last   *int
	Where  *veloxgen.OrderWhereInput
}

// Page is a connection whose nodes' edges velox reads for the whole page:
// orders { edges { node { items { product } } } } is a fixed number of
// queries, not one per item, and no COUNT unless totalCount is asked for.
func (s *Service) Page(ctx context.Context, p PageArgs) (*veloxgen.OrderConnection, error) {
	return s.db.Query[veloxgen.Order]().Paginate(ctx, p.After, p.First, p.Before, p.Last,
		veloxgen.WithOrderFilter(p.Where))
}

// Get is the Order with this id, or nil if there is none or it is not the
// viewer's.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Order, error) {
	return store.OrNil(s.byID(ctx, s.db, id))
}

func (s *Service) byID(ctx context.Context, db *velox.DB, id int64) (*veloxgen.Order, error) {
	return db.Query[veloxgen.Order]().Where(orders.ID.EQ(id)).One(ctx)
}

// PlaceInput is an order to place: every line comes out of one warehouse.
type PlaceInput struct {
	CustomerID  int64
	WarehouseID int64
	Lines       []Line
}

// Line is one product and how many of it.
type Line struct {
	ProductID int64
	Quantity  int
}

// Place is the only way an order comes to exist: the order, its items at
// the current price, and the stock they come out of, together or not at all.
// stock.Take refuses a line the warehouse cannot cover, and the whole
// transaction rolls back with it.
//
// A customer places orders as themselves; a CustomerID naming anyone else is
// refused rather than corrected, so a caller with the wrong id learns so.
// Staff place orders for any customer, and nobody signed in places none.
func (s *Service) Place(ctx context.Context, in PlaceInput) (*veloxgen.Order, error) {
	switch v := viewer.From(ctx); {
	case v.Staff:
	case v.Anonymous():
		return nil, errSignIn
	case in.CustomerID != v.CustomerID:
		return nil, apperr.New(apperr.Forbidden, "customer %d cannot place an order for customer %d", v.CustomerID, in.CustomerID)
	}
	if len(in.Lines) == 0 {
		return nil, apperr.New(apperr.BadUserInput, "an order needs at least one item")
	}
	var o veloxgen.Order
	err := s.db.Tx(ctx, func(ctx context.Context, tx *velox.DB) error {
		o = veloxgen.Order{CustomerID: in.CustomerID, WarehouseID: in.WarehouseID}
		if err := tx.Insert(&o).Exec(ctx); err != nil {
			return err
		}
		for i, line := range in.Lines {
			if err := placeLine(ctx, tx, o.ID, in.WarehouseID, line); err != nil {
				return apperr.Prefixed(fmt.Sprintf("items[%d]", i), err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.byID(ctx, s.db, o.ID)
}

func placeLine(ctx context.Context, tx *velox.DB, orderID, warehouseID int64, line Line) error {
	if line.Quantity <= 0 {
		return apperr.New(apperr.BadUserInput, "quantity %d is not positive", line.Quantity)
	}
	p, err := tx.Query[veloxgen.Product]().Where(products.ID.EQ(line.ProductID)).One(ctx)
	if err != nil {
		return err
	}
	if err := stock.Take(ctx, tx, warehouseID, p.ID, int64(line.Quantity)); err != nil {
		return apperr.Prefixed(p.Sku, err)
	}
	return tx.Insert(&veloxgen.OrderItem{
		OrderID:        orderID,
		ProductID:      p.ID,
		Quantity:       int64(line.Quantity),
		UnitPriceCents: p.PriceCents,
	}).Exec(ctx)
}

// Pay moves an order from PENDING to PAID.
func (s *Service) Pay(ctx context.Context, id int64) (*veloxgen.Order, error) {
	return s.move(ctx, id, veloxgen.OrderStatusPAID, veloxgen.OrderStatusPENDING)
}

// Ship moves an order from PAID to SHIPPED.
func (s *Service) Ship(ctx context.Context, id int64) (*veloxgen.Order, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return s.move(ctx, id, veloxgen.OrderStatusSHIPPED, veloxgen.OrderStatusPAID)
}

// Cancel moves the order to CANCELLED and puts every item back into the
// warehouse it was taken from, in one transaction. A shipped order has left
// the warehouse and cannot be cancelled.
func (s *Service) Cancel(ctx context.Context, id int64) (*veloxgen.Order, error) {
	err := s.db.Tx(ctx, func(ctx context.Context, tx *velox.DB) error {
		if err := transition(ctx, tx, id, veloxgen.OrderStatusCANCELLED, veloxgen.OrderStatusPENDING, veloxgen.OrderStatusPAID); err != nil {
			return err
		}
		o, err := tx.Query[veloxgen.Order]().Where(orders.ID.EQ(id)).With(orders.Items).One(ctx)
		if err != nil {
			return err
		}
		items, _ := o.Edges.Items.Get()
		for _, it := range items {
			if err := stock.Return(ctx, tx, o.WarehouseID, it.ProductID, it.Quantity); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.byID(ctx, s.db, id)
}

// Delete removes a cancelled order and its items. Any other order is a
// record of a sale, and its stock is either still taken or already shipped;
// cancelling first is what returns it.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(ctx context.Context, tx *velox.DB) error {
		if err := requireStatus(ctx, tx, id, veloxgen.OrderStatusCANCELLED); err != nil {
			return err
		}
		if _, err := tx.Delete[veloxgen.OrderItem]().Where(orderItems.OrderID.EQ(id)).Exec(ctx); err != nil {
			return err
		}
		return tx.Delete[veloxgen.Order]().Where(orders.ID.EQ(id)).One(ctx)
	})
}

// TotalCents sums quantity times unit price over the order's items. Every
// order whose total one GraphQL wave asks for is one GROUP BY, so a page
// selecting totalCents is one query more, not one per order. It does not
// read o.Items: velox batches an edge only when its own field reads it, and
// from here each order would read its items alone.
func (s *Service) TotalCents(ctx context.Context, o *veloxgen.Order) (int, error) {
	total, err := s.totals.Load(ctx, o.ID)
	return int(total), err
}

// orderTotal is one row of sumTotals' GROUP BY.
type orderTotal struct {
	OrderID int64
	Total   int64 `velox:"total"`
}

// sumTotals is the totals loader's batch. An order with no items has no
// row, and its total is the zero the loader gives a missing key. Filter
// narrows the lines to the viewer's own here too.
func (s *Service) sumTotals(ctx context.Context, ids []int64) (map[int64]int64, error) {
	rows, err := velox.Scan[orderTotal](ctx, s.db.Query[veloxgen.OrderItem]().
		Where(orderItems.OrderID.In(ids...)).
		Select(orderItems.OrderID,
			velox.Calc[veloxgen.OrderItem]("SUM(? * ?)", orderItems.Quantity, orderItems.UnitPriceCents).As("total")).
		GroupBy(orderItems.OrderID).
		Limit(len(ids)))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.OrderID] = r.Total
	}
	return out, nil
}

// Entity answers a federation router's references to orders through the same
// DB as every other read, so Filter applies to a router's fetch exactly as
// to a client's.
func (s *Service) Entity() fed.Entity {
	return store.Entities("Order", store.Int64Key("id"),
		func(ctx context.Context, ids []int64) ([]*veloxgen.Order, error) {
			q := s.db.Query[veloxgen.Order]().Where(orders.ID.In(ids...)).Limit(len(ids))
			rows, err := (*veloxgen.Order)(nil).NarrowIn(ctx, q).All(ctx)
			return store.Batch(ctx, rows, err)
		},
		func(o *veloxgen.Order) int64 { return o.ID })
}

// move is one state transition, from any of from to to.
func (s *Service) move(ctx context.Context, id int64, to veloxgen.OrderStatus, from ...veloxgen.OrderStatus) (*veloxgen.Order, error) {
	if err := transition(ctx, s.db, id, to, from...); err != nil {
		return nil, err
	}
	return s.byID(ctx, s.db, id)
}

// transition sets the status only where it is still one of from; Filter
// narrows the update to an order the viewer owns. No row updated means the
// order is missing, someone else's, or in another state, and the error says
// which it can: requireStatus reads the order through the same filter, so
// someone else's is NOT_FOUND, exactly as a read of it would be.
func transition(ctx context.Context, db *velox.DB, id int64, to veloxgen.OrderStatus, from ...veloxgen.OrderStatus) error {
	n, err := db.Update[veloxgen.Order]().
		Set(orders.Status.Set(to)).
		Where(orders.ID.EQ(id), orders.Status.In(from...)).
		Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return requireStatus(ctx, db, id, from...)
	}
	return nil
}

func requireStatus(ctx context.Context, db *velox.DB, id int64, want ...veloxgen.OrderStatus) error {
	o, err := db.Query[veloxgen.Order]().Where(orders.ID.EQ(id)).One(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(want, o.Status) {
		return nil
	}
	return apperr.New(apperr.FailedPrecondition, "order %d is %s, and this needs %v", id, o.Status, want)
}
