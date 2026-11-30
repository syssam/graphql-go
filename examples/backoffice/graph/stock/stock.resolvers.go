package stock

import (
	"context"

	stocksvc "github.com/syssam/graphql-go/examples/backoffice/internal/service/stock"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// Handler implements the stock group's Resolver; each method hands its
// field to the stock service.
type Handler struct{ svc *stocksvc.Service }

// NewHandler takes this entity's service and no other: the generated
// graph.Wire passes it services.Stock, so this package imports one service
// and an edit to another does not recompile it.
func NewHandler(svc *stocksvc.Service) *Handler { return &Handler{svc: svc} }

var _ Resolver = (*Handler)(nil)

// CreateStock resolves Mutation.createStock.
func (r *Handler) CreateStock(ctx context.Context, args CreateStockArgs) (*veloxgen.Stock, error) {
	return r.svc.Create(ctx, args.Input)
}

// AdjustStock resolves Mutation.adjustStock.
//
// Adds delta to the count, which may be negative but may not take it below zero.
func (r *Handler) AdjustStock(ctx context.Context, args AdjustStockArgs) (*veloxgen.Stock, error) {
	return r.svc.Adjust(ctx, args.ID, args.Delta)
}

// DeleteStock resolves Mutation.deleteStock.
//
// Deletes the Stock and returns its id.
func (r *Handler) DeleteStock(ctx context.Context, args DeleteStockArgs) (int64, error) {
	return args.ID, r.svc.Delete(ctx, args.ID)
}

// Stocks resolves Query.stocks.
func (r *Handler) Stocks(ctx context.Context) ([]*veloxgen.Stock, error) {
	rows, err := r.svc.List(ctx)
	return store.Batch(ctx, rows, err)
}

// Stock resolves Query.stock.
//
// The Stock with this id, or null if there is none.
func (r *Handler) Stock(ctx context.Context, args StockArgs) (*veloxgen.Stock, error) {
	return r.svc.Get(ctx, args.ID)
}
