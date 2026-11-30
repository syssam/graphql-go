// Package stock is the stock service, and owns the one rule about stock every
// other service relies on: a count never goes below zero. Take and Return are
// how an order moves it.
package stock

import (
	"context"
	"errors"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/apperr"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var stocks = veloxgen.Stocks

// ErrShort is the stock rule's refusal: the warehouse holds fewer than were
// asked for. It reaches a client as FAILED_PRECONDITION.
var ErrShort = errors.New("not enough in stock")

func short(format string, args ...any) error {
	return apperr.Wrap(ErrShort, apperr.FailedPrecondition, format, args...)
}

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// List is every stock row the viewer may read: none without inventory:read.
func (s *Service) List(ctx context.Context) ([]*veloxgen.Stock, error) {
	return store.List(ctx, s.db.Query[veloxgen.Stock]().OrderBy(stocks.ID.Asc()))
}

// Get is the Stock with this id, or nil if there is none the viewer may read.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Stock, error) {
	return store.OrNil(s.db.Query[veloxgen.Stock]().Where(stocks.ID.EQ(id)).One(ctx))
}

// Create opens the row for a product in a warehouse. The unique index on
// (warehouse, product) refuses a second one, as CONFLICT; Adjust changes the
// count of the first.
func (s *Service) Create(ctx context.Context, in veloxgen.CreateStockInput) (*veloxgen.Stock, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Stock](ctx, s.db, in)
}

// Adjust adds delta, which may be negative, with the same conditional update
// Take uses, so it composes with concurrent orders instead of overwriting
// what they took.
func (s *Service) Adjust(ctx context.Context, id int64, delta int) (*veloxgen.Stock, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	d := int64(delta)
	where := []velox.Pred[veloxgen.Stock]{stocks.ID.EQ(id)}
	if d < 0 {
		where = append(where, stocks.Quantity.GTE(-d))
	}
	n, err := s.db.Update[veloxgen.Stock]().Set(stocks.Quantity.Add(d)).Where(where...).Exec(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.db.Query[veloxgen.Stock]().Where(stocks.ID.EQ(id)).One(ctx)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, short("holds %d, cannot remove %d", st.Quantity, -d)
	}
	return st, nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Delete[veloxgen.Stock]().Where(stocks.ID.EQ(id)).One(ctx)
}

// Take removes n of a product from a warehouse's stock, or refuses with
// ErrShort and changes nothing.
//
// It is one conditional update -- quantity = quantity - n WHERE quantity >= n
// -- rather than a read, a check and a write, so two takes racing for the
// last unit cannot both succeed: the second matches no row. velox's
// NonNegative() on the column is checked when a value is set, not when one is
// added; the schema's CHECK would still refuse a negative count, but as a
// constraint error, where the condition makes it the "not enough in stock" a
// client can act on.
func Take(ctx context.Context, tx *velox.DB, warehouseID, productID, n int64) error {
	taken, err := tx.Update[veloxgen.Stock]().
		Set(stocks.Quantity.Sub(n)).
		Where(stocks.WarehouseID.EQ(warehouseID), stocks.ProductID.EQ(productID), stocks.Quantity.GTE(n)).
		Exec(ctx)
	if err != nil {
		return err
	}
	if taken == 0 {
		return short("not enough in stock for %d", n)
	}
	return nil
}

// Return puts n of a product back into a warehouse's stock, opening the row
// again if it was deleted since the take.
func Return(ctx context.Context, tx *velox.DB, warehouseID, productID, n int64) error {
	returned, err := tx.Update[veloxgen.Stock]().
		Set(stocks.Quantity.Add(n)).
		Where(stocks.WarehouseID.EQ(warehouseID), stocks.ProductID.EQ(productID)).
		Exec(ctx)
	if err != nil || returned > 0 {
		return err
	}
	return tx.Insert(&veloxgen.Stock{WarehouseID: warehouseID, ProductID: productID, Quantity: n}).Exec(ctx)
}

// Filter makes every stock read find nothing for a viewer without
// inventory:read. Product.stocks is withheld by the GraphQL policy before it
// is queried; this is every other way to a Stock -- the stocks and stock
// roots, Warehouse.stocks, an edge read -- and it is in the statement, so a
// shopper's request asks the database for no stock rows at all. A list is
// empty and a lookup is null, as Product.stocks is: not a lie a shopper can
// act on.
//
// It narrows reads only: Take and Return are updates, so an order still
// moves stock for the customer who places it.
func Filter(ctx context.Context, op velox.Op) (velox.Predicate, error) {
	if op != velox.OpSelect || viewer.From(ctx).Scopes()[viewer.ScopeInventory] {
		return velox.Allow(), nil
	}
	return velox.None(), nil
}
