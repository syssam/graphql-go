package backoffice

import (
	"context"
	"errors"
	"log/slog"

	graphql "github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/examples/backoffice/internal/apperr"
	"github.com/syssam/velox"
)

// presentError is what a client sees of an error, and the one place that
// decides it, as a gRPC server maps errors to status codes. Every error
// carries extensions.code, one of internal/apperr's, so a client branches on
// the code and never on message text.
//
// A service raises the codes that are its decision with apperr.New; this maps
// what velox raises onto the same codes, and masks the rest so a driver's
// message never reaches a client.
func presentError(ctx context.Context, err error) *graphql.Error {
	var gerr *graphql.Error
	if errors.As(err, &gerr) {
		return graphql.DefaultErrorPresenter(ctx, err)
	}
	if velox.IsNotFound(err) {
		return apperr.Wrap(err, apperr.NotFound, "not found")
	}
	if velox.IsValidationError(err) {
		return apperr.Wrap(err, apperr.BadUserInput, "%s", err.Error())
	}
	// By the kind velox reads from SQLSTATE or the driver's code, not message
	// text: SQLite says "FOREIGN KEY constraint failed" and PostgreSQL
	// "violates foreign key constraint", and matching the first once
	// classified every PostgreSQL delete of a referenced row as a duplicate.
	if ce, ok := velox.AsConstraintError(err); ok {
		switch ce.Kind {
		case velox.ConstraintForeignKey:
			return apperr.Wrap(err, apperr.FailedPrecondition, "still referenced; delete what refers to it first")
		// A bound the schema's CHECK enforces in the database: what an
		// addition past it reaches, since no validator sees an addition.
		case velox.ConstraintCheck:
			return apperr.Wrap(err, apperr.FailedPrecondition, "the change would take a value past its limit")
		case velox.ConstraintUnique:
			return apperr.Wrap(err, apperr.Conflict, "already exists")
		}
	}
	slog.ErrorContext(ctx, "graphql: internal error", "error", err)
	return apperr.Wrap(err, apperr.Internal, "internal error")
}
