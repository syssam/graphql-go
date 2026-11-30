// Package product is the product service: what may be done with a Product,
// whoever calls it; see package service for what that leaves to the caller.
package product

import (
	"context"

	"github.com/syssam/graphql-go/fed"
	"github.com/syssam/velox"
	"github.com/syssam/velox/contrib/graphql/veloxgql"

	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var products = veloxgen.Products

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// PageArgs is a Relay page request: products(first: 10, after: $cursor,
// where: {priceCentsLT: 2000}, orderBy: {field: PRICE}). Its fields are
// velox's own types, in the order the generated args hold them, so a caller
// converts rather than copies.
type PageArgs struct {
	After   *veloxgql.Cursor
	First   *int
	Before  *veloxgql.Cursor
	Last    *int
	OrderBy *veloxgen.ProductOrder
	Where   *veloxgen.ProductWhereInput
}

// Page reads the page, and the count only when totalCount is selected.
// What the nodes select beneath them, category included, velox reads for
// the whole page in one statement an edge.
func (s *Service) Page(ctx context.Context, p PageArgs) (*veloxgen.ProductConnection, error) {
	return s.db.Query[veloxgen.Product]().Paginate(ctx, p.After, p.First, p.Before, p.Last,
		veloxgen.WithProductOrder(p.OrderBy), veloxgen.WithProductFilter(p.Where))
}

// Get is the Product with this id, or nil if there is none.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Product, error) {
	return store.OrNil(s.db.Query[veloxgen.Product]().Where(products.ID.EQ(id)).One(ctx))
}

// Create returns the row it inserted; product { category { name } } reads
// the category when it is selected.
func (s *Service) Create(ctx context.Context, in veloxgen.CreateProductInput) (*veloxgen.Product, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Product](ctx, s.db, in)
}

func (s *Service) Update(ctx context.Context, id int64, in veloxgen.UpdateProductInput) (*veloxgen.Product, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Update[veloxgen.Product](ctx, s.db, products.ID.EQ(id), in)
}

// Delete is refused by the foreign key while the product is stocked or
// ordered.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Delete[veloxgen.Product]().Where(products.ID.EQ(id)).One(ctx)
}

// Entity answers a federation router's references to products: every one in
// a request is one query.
func (s *Service) Entity() fed.Entity {
	return store.Entities("Product", store.Int64Key("id"),
		func(ctx context.Context, ids []int64) ([]*veloxgen.Product, error) {
			q := s.db.Query[veloxgen.Product]().Where(products.ID.In(ids...)).Limit(len(ids))
			rows, err := (*veloxgen.Product)(nil).NarrowIn(ctx, q).All(ctx)
			return store.Batch(ctx, rows, err)
		},
		func(p *veloxgen.Product) int64 { return p.ID })
}
