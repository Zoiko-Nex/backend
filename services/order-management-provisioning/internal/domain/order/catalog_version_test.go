package order

import (
	"errors"
	"strings"
	"testing"
)

// ordering.orders declares catalog_version_id NOT NULL, and the column has always
// been documented as mandatory — but an empty string satisfies a NOT NULL
// constraint in Postgres, so nothing actually stopped a blank value being stored.
//
// Without a catalog version there is no way to establish later which catalog priced
// an order, which breaks the money trace from product rule to evidence
// (CLAUDE.md §17). These tests pin the invariant so it cannot quietly regress.

func TestOrderCreateRejectsAMissingCatalogVersion(t *testing.T) {
	o := &Order{}
	_, err := o.Create("ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
		TypeNewService, "", "pol_v1", "US",
		"US", "USD", "us-east-1",
		"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")

	if !errors.Is(err, ErrMissingCatalogVersion) {
		t.Fatalf("expected ErrMissingCatalogVersion, got %v", err)
	}
}

// An empty string is the exact value that slipped past the NOT NULL constraint, so
// it is called out separately from the general validation path.
func TestOrderValidateRejectsAnEmptyCatalogVersionEvenThoughNotNullWouldAcceptIt(t *testing.T) {
	valid := func() *Order {
		return &Order{
			TenantID:            "tn_1",
			CustomerID:          "cust_1",
			AccountID:           "acc_1",
			OrderType:           TypeNewService,
			DataResidencyRegion: "us-east-1",
			CatalogVersionID:    "cat_2026_08",
		}
	}

	// Sanity check first: the fixture must be valid, or the negative case below
	// would pass for the wrong reason.
	if err := valid().Validate(); err != nil {
		t.Fatalf("fixture should be valid, got %v", err)
	}

	o := valid()
	o.CatalogVersionID = "" // satisfies NOT NULL in Postgres, proves nothing
	if err := o.Validate(); !errors.Is(err, ErrMissingCatalogVersion) {
		t.Fatalf("Validate() = %v, want ErrMissingCatalogVersion", err)
	}
}

// The message has to say what is missing and why: an operator sees this through a
// 422 with no other context.
func TestMissingCatalogVersionErrorExplainsItself(t *testing.T) {
	msg := ErrMissingCatalogVersion.Error()
	for _, want := range []string{"catalog_version_id", "priced"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message %q should mention %q", msg, want)
		}
	}
}

// The version must survive onto the aggregate, or the validation would be theatre:
// passing the check and then storing nothing.
func TestOrderCarriesTheCatalogVersionOntoTheAggregate(t *testing.T) {
	o := &Order{}
	if _, err := o.Create("ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
		TypeNewService, "cat_2026_08", "pol_v1", "US",
		"US", "USD", "us-east-1",
		"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.CatalogVersionID != "cat_2026_08" {
		t.Errorf("CatalogVersionID = %q, want it carried through", o.CatalogVersionID)
	}
	if o.PolicyVersionID != "pol_v1" {
		t.Errorf("PolicyVersionID = %q, want it carried through", o.PolicyVersionID)
	}
}
