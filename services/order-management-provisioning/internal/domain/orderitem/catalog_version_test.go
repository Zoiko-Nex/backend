package orderitem

import (
	"errors"
	"testing"
)

// The OrderItem struct comment has always declared catalog_version_id mandatory —
// "billing and rating must reference the version active at order time" — and
// ordering.order_items declares the column NOT NULL. Neither actually enforced it:
// Validate() never checked, and an empty string satisfies NOT NULL.
//
// A line with no catalog version cannot be re-rated or defended in a dispute, so the
// invariant is now enforced and pinned here.

func TestOrderItemCreateRejectsAMissingCatalogVersion(t *testing.T) {
	i := &OrderItem{}
	_, err := i.Create("item_1", "ord_1", "prod_1", "offer_1", "",
		"GBP", "cor_1", "trace_1", 1, 4999)

	if !errors.Is(err, ErrMissingCatalogVersion) {
		t.Fatalf("expected ErrMissingCatalogVersion, got %v", err)
	}
}

func TestOrderItemValidateRejectsAnEmptyCatalogVersion(t *testing.T) {
	valid := func() *OrderItem {
		return &OrderItem{
			OrderID:          "ord_1",
			ProductID:        "prod_1",
			Quantity:         1,
			CatalogVersionID: "cat_2026_08",
		}
	}

	if err := valid().Validate(); err != nil {
		t.Fatalf("fixture should be valid, got %v", err)
	}

	i := valid()
	i.CatalogVersionID = ""
	if err := i.Validate(); !errors.Is(err, ErrMissingCatalogVersion) {
		t.Fatalf("Validate() = %v, want ErrMissingCatalogVersion", err)
	}
}

// A valid line must keep both the version and the agreed price. The price is the
// other half of the money trace: which catalog, and what amount it produced.
func TestOrderItemCarriesVersionAndAgreedPrice(t *testing.T) {
	i := &OrderItem{}
	if _, err := i.Create("item_1", "ord_1", "prod_1", "offer_1", "cat_2026_08",
		"GBP", "cor_1", "trace_1", 3, 4999); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if i.CatalogVersionID != "cat_2026_08" {
		t.Errorf("CatalogVersionID = %q, want it carried through", i.CatalogVersionID)
	}
	if i.AmountMinorUnits != 4999 {
		t.Errorf("AmountMinorUnits = %d, want 4999 exactly (integer minor units, ADR-005)", i.AmountMinorUnits)
	}
	if i.Quantity != 3 {
		t.Errorf("Quantity = %d, want 3", i.Quantity)
	}
}
