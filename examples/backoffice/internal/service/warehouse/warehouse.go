// Package warehouse is the warehouse service: what may be done with a Warehouse,
// whoever calls it; see package service for what that leaves to the caller.
package warehouse

import (
	"context"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var warehouses = veloxgen.Warehouses

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// List is every warehouse.
func (s *Service) List(ctx context.Context) ([]*veloxgen.Warehouse, error) {
	return store.List(ctx, s.db.Query[veloxgen.Warehouse]().OrderBy(warehouses.ID.Asc()))
}

// Get is the Warehouse with this id, or nil if there is none.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Warehouse, error) {
	return store.OrNil(s.db.Query[veloxgen.Warehouse]().Where(warehouses.ID.EQ(id)).One(ctx))
}

func (s *Service) Create(ctx context.Context, in veloxgen.CreateWarehouseInput) (*veloxgen.Warehouse, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Warehouse](ctx, s.db, in)
}

func (s *Service) Update(ctx context.Context, id int64, in veloxgen.UpdateWarehouseInput) (*veloxgen.Warehouse, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Update[veloxgen.Warehouse](ctx, s.db, warehouses.ID.EQ(id), in)
}

// Delete is refused while the warehouse holds stock rows, even empty ones,
// or orders were taken from it: an order's warehouse is where a cancellation
// returns stock to.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Delete[veloxgen.Warehouse]().Where(warehouses.ID.EQ(id)).One(ctx)
}
