// Package store holds the reads every service makes the same way: a capped
// list, a row or nil, and a batch of federation references.
package store

import (
	"context"
	"fmt"

	"github.com/syssam/velox"
)

// MaxList is the most rows a plain list -- categories, stocks, a product's
// stock levels -- may hold. velox refuses a read with no Limit, so a list
// that grew past what the API was shaped for would otherwise be cut short
// in silence; List fails instead, as velox's own list edges do. A list
// that can grow without bound is a connection (graphql.RelayConnection).
const MaxList = 1000

// List reads every row q matches, up to MaxList, and fails with
// velox.ErrTooManyRows past it rather than drop the rest.
func List[T any](ctx context.Context, q velox.Query[T]) ([]*T, error) {
	rows, err := q.Limit(MaxList + 1).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > MaxList {
		return nil, fmt.Errorf("more than %d rows: %w", MaxList, velox.ErrTooManyRows)
	}
	return rows, nil
}

// OrNil is v, or nil and no error when there is no such row: the shape of a
// GraphQL single-row query, product(id:), whose answer to a missing id is
// null.
func OrNil[T any](v *T, err error) (*T, error) {
	if velox.IsNotFound(err) {
		return nil, nil
	}
	return v, err
}

// input is velox-graphql's create or update input: the setters of the
// columns the client sent.
type input[E any] interface {
	Setters() ([]velox.Setter[E], error)
}

// Create inserts the row in describes and returns it, with its key and the
// columns the database defaulted.
func Create[E any, PE velox.Entity[E]](ctx context.Context, db *velox.DB, in input[E]) (*E, error) {
	set, err := in.Setters()
	if err != nil {
		return nil, err
	}
	var e E
	if err := db.Insert[E, PE](PE(&e)).Set(set...).Exec(ctx); err != nil {
		return nil, err
	}
	return &e, nil
}

// Update writes in to the one row key names and returns it as written, or
// velox.ErrNotFound.
func Update[E any, PE velox.Entity[E]](ctx context.Context, db *velox.DB, key velox.Pred[E], in input[E]) (*E, error) {
	set, err := in.Setters()
	if err != nil {
		return nil, err
	}
	return db.Update[E, PE]().Set(set...).Where(key).One(ctx)
}
