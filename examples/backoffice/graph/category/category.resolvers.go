package category

import (
	"context"

	categorysvc "github.com/syssam/graphql-go/examples/backoffice/internal/service/category"
	"github.com/syssam/graphql-go/examples/backoffice/internal/store"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// Handler implements the category group's Resolver; each method hands its
// field to the category service.
type Handler struct{ svc *categorysvc.Service }

// NewHandler takes this entity's service and no other: the generated
// graph.Wire passes it services.Category, so this package imports one service
// and an edit to another does not recompile it.
func NewHandler(svc *categorysvc.Service) *Handler { return &Handler{svc: svc} }

var _ Resolver = (*Handler)(nil)

// CreateCategory resolves Mutation.createCategory.
func (r *Handler) CreateCategory(ctx context.Context, args CreateCategoryArgs) (*veloxgen.Category, error) {
	return r.svc.Create(ctx, args.Input)
}

// UpdateCategory resolves Mutation.updateCategory.
func (r *Handler) UpdateCategory(ctx context.Context, args UpdateCategoryArgs) (*veloxgen.Category, error) {
	return r.svc.Update(ctx, args.ID, args.Input)
}

// DeleteCategory resolves Mutation.deleteCategory.
//
// Deletes the Category and returns its id. Refused while other rows refer to it.
func (r *Handler) DeleteCategory(ctx context.Context, args DeleteCategoryArgs) (int64, error) {
	return args.ID, r.svc.Delete(ctx, args.ID)
}

// Categories resolves Query.categories.
func (r *Handler) Categories(ctx context.Context) ([]*veloxgen.Category, error) {
	rows, err := r.svc.List(ctx)
	return store.Batch(ctx, rows, err)
}

// Category resolves Query.category.
//
// The Category with this id, or null if there is none.
func (r *Handler) Category(ctx context.Context, args CategoryArgs) (*veloxgen.Category, error) {
	return r.svc.Get(ctx, args.ID)
}
