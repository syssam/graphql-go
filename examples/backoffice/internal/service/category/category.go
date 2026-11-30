// Package category is the category service: what may be done with a Category,
// whoever calls it; see package service for what that leaves to the caller.
package category

import (
	"context"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

var categories = veloxgen.Categories

type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// List is every category. What the query selects beneath them -- each
// one's products -- velox reads for the whole list in one statement.
func (s *Service) List(ctx context.Context) ([]*veloxgen.Category, error) {
	return store.List(ctx, s.db.Query[veloxgen.Category]().OrderBy(categories.ID.Asc()))
}

// Get is the Category with this id, or nil if there is none.
func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Category, error) {
	return store.OrNil(s.db.Query[veloxgen.Category]().Where(categories.ID.EQ(id)).One(ctx))
}

func (s *Service) Create(ctx context.Context, in veloxgen.CreateCategoryInput) (*veloxgen.Category, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Category](ctx, s.db, in)
}

func (s *Service) Update(ctx context.Context, id int64, in veloxgen.UpdateCategoryInput) (*veloxgen.Category, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Update[veloxgen.Category](ctx, s.db, categories.ID.EQ(id), in)
}

// Delete is refused by the foreign key while products are in the category;
// the error presenter reports it as FAILED_PRECONDITION.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := viewer.RequireStaff(ctx); err != nil {
		return err
	}
	return s.db.Delete[veloxgen.Category]().Where(categories.ID.EQ(id)).One(ctx)
}
