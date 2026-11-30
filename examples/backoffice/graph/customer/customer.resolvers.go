package customer

import (
	"context"

	customersvc "github.com/syssam/graphql-go/examples/backoffice/internal/service/customer"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// Handler implements the customer group's Resolver; each method hands its
// field to the customer service.
type Handler struct{ svc *customersvc.Service }

// NewHandler takes this entity's service and no other: the generated
// graph.Wire passes it services.Customer, so this package imports one service
// and an edit to another does not recompile it.
func NewHandler(svc *customersvc.Service) *Handler { return &Handler{svc: svc} }

var _ Resolver = (*Handler)(nil)

// CreateCustomer resolves Mutation.createCustomer.
func (r *Handler) CreateCustomer(ctx context.Context, args CreateCustomerArgs) (*veloxgen.Customer, error) {
	return r.svc.Create(ctx, args.Input)
}

// UpdateCustomer resolves Mutation.updateCustomer.
func (r *Handler) UpdateCustomer(ctx context.Context, args UpdateCustomerArgs) (*veloxgen.Customer, error) {
	return r.svc.Update(ctx, args.ID, args.Input)
}

// DeleteCustomer resolves Mutation.deleteCustomer.
//
// Deletes the Customer and returns its id. Refused while other rows refer to it.
func (r *Handler) DeleteCustomer(ctx context.Context, args DeleteCustomerArgs) (int64, error) {
	return args.ID, r.svc.Delete(ctx, args.ID)
}

// Customers resolves Query.customers.
func (r *Handler) Customers(ctx context.Context) ([]*veloxgen.Customer, error) {
	rows, err := r.svc.List(ctx)
	return store.Batch(ctx, rows, err)
}

// Customer resolves Query.customer.
//
// The Customer with this id, or null if there is none.
func (r *Handler) Customer(ctx context.Context, args CustomerArgs) (*veloxgen.Customer, error) {
	return r.svc.Get(ctx, args.ID)
}
