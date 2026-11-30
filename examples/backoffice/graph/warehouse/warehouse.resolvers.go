package warehouse

import (
	"context"

	warehousesvc "github.com/syssam/graphql-go/examples/backoffice/internal/service/warehouse"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// Handler implements the warehouse group's Resolver; each method hands its
// field to the warehouse service.
type Handler struct{ svc *warehousesvc.Service }

// NewHandler takes this entity's service and no other: the generated
// graph.Wire passes it services.Warehouse, so this package imports one service
// and an edit to another does not recompile it.
func NewHandler(svc *warehousesvc.Service) *Handler { return &Handler{svc: svc} }

var _ Resolver = (*Handler)(nil)

// CreateWarehouse resolves Mutation.createWarehouse.
func (r *Handler) CreateWarehouse(ctx context.Context, args CreateWarehouseArgs) (*veloxgen.Warehouse, error) {
	return r.svc.Create(ctx, args.Input)
}

// UpdateWarehouse resolves Mutation.updateWarehouse.
func (r *Handler) UpdateWarehouse(ctx context.Context, args UpdateWarehouseArgs) (*veloxgen.Warehouse, error) {
	return r.svc.Update(ctx, args.ID, args.Input)
}

// DeleteWarehouse resolves Mutation.deleteWarehouse.
//
// Deletes the Warehouse and returns its id. Refused while other rows refer to it.
func (r *Handler) DeleteWarehouse(ctx context.Context, args DeleteWarehouseArgs) (int64, error) {
	return args.ID, r.svc.Delete(ctx, args.ID)
}

// Warehouses resolves Query.warehouses.
func (r *Handler) Warehouses(ctx context.Context) ([]*veloxgen.Warehouse, error) {
	rows, err := r.svc.List(ctx)
	return store.Batch(ctx, rows, err)
}

// Warehouse resolves Query.warehouse.
//
// The Warehouse with this id, or null if there is none.
func (r *Handler) Warehouse(ctx context.Context, args WarehouseArgs) (*veloxgen.Warehouse, error) {
	return r.svc.Get(ctx, args.ID)
}
