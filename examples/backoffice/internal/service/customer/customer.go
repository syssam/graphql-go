// Package customer is the customer service: what may be done with a Customer,
// whoever calls it; see package service for what that leaves to the caller.
package customer

import (
	"context"

	"github.com/syssam/graphql-go/fed"
	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var customers = veloxgen.Customers

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// List is every customer.
func (s *Service) List(ctx context.Context) ([]*veloxgen.Customer, error) {
	return store.List(ctx, s.db.Query[veloxgen.Customer]().OrderBy(customers.ID.Asc()))
}

// Get is the Customer with this id, or nil if there is none.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Customer, error) {
	return store.OrNil(s.db.Query[veloxgen.Customer]().Where(customers.ID.EQ(id)).One(ctx))
}

func (s *Service) Create(ctx context.Context, in veloxgen.CreateCustomerInput) (*veloxgen.Customer, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Customer](ctx, s.db, in)
}

func (s *Service) Update(ctx context.Context, id int64, in veloxgen.UpdateCustomerInput) (*veloxgen.Customer, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Update[veloxgen.Customer](ctx, s.db, customers.ID.EQ(id), in)
}

// Delete is refused while the customer has orders: an order is a record of
// a sale, and deleting it to delete a customer is not this service's
// decision.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Delete[veloxgen.Customer]().Where(customers.ID.EQ(id)).One(ctx)
}

// Entity answers a federation router's references to customers: every one in
// a request is one query.
func (s *Service) Entity() fed.Entity {
	return store.Entities("Customer", store.Int64Key("id"),
		func(ctx context.Context, ids []int64) ([]*veloxgen.Customer, error) {
			q := s.db.Query[veloxgen.Customer]().Where(customers.ID.In(ids...)).Limit(len(ids))
			rows, err := (*veloxgen.Customer)(nil).NarrowIn(ctx, q).All(ctx)
			return store.Batch(ctx, rows, err)
		},
		func(c *veloxgen.Customer) int64 { return c.ID })
}
