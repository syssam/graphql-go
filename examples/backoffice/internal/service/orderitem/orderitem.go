// Package orderitem is the order line service: what may be done with an
// OrderItem, whoever calls it; see package service for what that leaves to
// the caller.
//
// A line has no mutations: order.Place writes it, order.Delete removes it
// with its order. Which lines a viewer may read is order.Filter's.
package orderitem

import (
	"context"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var orderItems = veloxgen.OrderItems

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// List is every line the viewer may read.
func (s *Service) List(ctx context.Context) ([]*veloxgen.OrderItem, error) {
	return store.List(ctx, s.db.Query[veloxgen.OrderItem]().OrderBy(orderItems.ID.Asc()))
}

// Get is the OrderItem with this id, or nil if there is none the viewer may
// read.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.OrderItem, error) {
	return store.OrNil(s.db.Query[veloxgen.OrderItem]().Where(orderItems.ID.EQ(id)).One(ctx))
}
