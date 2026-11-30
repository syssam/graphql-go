package store

import (
	"context"
	"strconv"

	"github.com/syssam/velox/contrib/graphql/veloxgql"

	"github.com/syssam/graphql-go/fed"
)

// Entities answers a federation router's references to one entity type:
// every representation of typename in one _entities call is one load,
// however many there are.
//
// A router batches every reference it collected from other subgraphs into
// one request, so a resolver per representation would be one query per row
// of the page that referred to them. load receives each key once, in the
// order first seen; its rows are matched back to the representations by
// keyOf, and one it does not return -- absent, or hidden by a read rule --
// is null. A representation whose key does not parse is null too, not an
// error, so one bad reference does not fail the others.
func Entities[E any, K comparable](
	typename string,
	key func(fed.Representation) (K, bool),
	load func(ctx context.Context, keys []K) ([]*E, error),
	keyOf func(*E) K,
) fed.Entity {
	return fed.BatchResolver(typename, func(ctx context.Context, reps []fed.Representation) ([]*E, error) {
		out := make([]*E, len(reps))
		keys := make([]K, len(reps))
		valid := make([]bool, len(reps))
		unique := make([]K, 0, len(reps))
		seen := make(map[K]bool, len(reps))
		for i, r := range reps {
			k, ok := key(r)
			if !ok {
				continue
			}
			keys[i], valid[i] = k, true
			if !seen[k] {
				seen[k] = true
				unique = append(unique, k)
			}
		}
		if len(unique) == 0 {
			return out, nil
		}
		rows, err := load(ctx, unique)
		if err != nil {
			return nil, err
		}
		byKey := make(map[K]*E, len(rows))
		for _, row := range rows {
			if row != nil {
				byKey[keyOf(row)] = row
			}
		}
		for i := range reps {
			if valid[i] {
				out[i] = byKey[keys[i]]
			}
		}
		return out, nil
	})
}

// Int64Key reads an integer key field. velox keys rows by int64, and a
// router sends a key declared ID as a string ("42"), so both forms are read.
func Int64Key(field string) func(fed.Representation) (int64, bool) {
	return func(r fed.Representation) (int64, bool) {
		if n, ok := r.Int(field); ok {
			return n, true
		}
		if id, ok := r.ID(field); ok {
			n, err := strconv.ParseInt(string(id), 10, 64)
			return n, err == nil
		}
		return 0, false
	}
}

// Batch makes rows, which a resolver returns, one batch for velox: the first
// edge a query reads on any of them reads it for all of them, in one
// statement, as it does for a page's rows. Without it each row reads its
// edges alone -- every category its own products query. Outside a GraphQL
// field it does nothing.
func Batch[E any](ctx context.Context, rows []*E, err error) ([]*E, error) {
	if err == nil {
		veloxgql.Batch(ctx, rows)
	}
	return rows, err
}
