package backoffice

import (
	"context"
	"testing"

	"github.com/syssam/velox"

	"github.com/syssam/graphql-go/examples/backoffice/internal/viewer"
	"github.com/syssam/graphql-go/examples/backoffice/veloxgen"
)

// Stock.quantity is NonNegative(). The ways this service changes a count are
// guarded -- Take and adjustStock both update WHERE quantity >= n -- but the
// validator itself never sees an addition, so the next code path that forgets
// the WHERE would have taken the count below zero in silence. The database
// refuses it (the CHECK schema/inventory.go declares), on SQLite and on
// PostgreSQL, and the client is told FAILED_PRECONDITION, not that something
// already exists.
func TestScenarioStockCannotGoNegativeWhateverThePath(t *testing.T) {
	ctx := viewer.With(context.Background(), viewer.Viewer{Staff: true})
	db := openDB(t)
	cat := insert(t, db, &veloxgen.Category{Name: "c"})
	p := insert(t, db, &veloxgen.Product{Sku: "s", Name: "n", PriceCents: 100, CategoryID: cat.ID})
	w := insert(t, db, &veloxgen.Warehouse{Name: "w"})
	st := insert(t, db, &veloxgen.Stock{WarehouseID: w.ID, ProductID: p.ID, Quantity: 2})
	S := veloxgen.Stocks

	_, err := db.Update[veloxgen.Stock]().Set(S.Quantity.Sub(3)).Where(S.ID.EQ(st.ID)).Exec(ctx)
	if ce, ok := velox.AsConstraintError(err); !ok || ce.Kind != velox.ConstraintCheck {
		t.Fatalf("an unguarded quantity - 3 on 2 in stock: %v", err)
	}
	if got := get[veloxgen.Stock](t, ctx, db, st.ID).Quantity; got != 2 {
		t.Errorf("the refused update changed the count to %d", got)
	}
	if code := presentError(ctx, err).Extensions["code"]; code != "FAILED_PRECONDITION" {
		t.Errorf("reported as %v", code)
	}
	// The bound, not the change, is what is refused.
	if _, err := db.Update[veloxgen.Stock]().Set(S.Quantity.Sub(2)).Where(S.ID.EQ(st.ID)).Exec(ctx); err != nil {
		t.Errorf("taking the last two: %v", err)
	}
}
