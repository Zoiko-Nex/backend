package pricerule

import (
	"errors"
	"testing"
	"time"
)

func TestCreateUsageUnit(t *testing.T) {
	create := func(structure, unit string, size int64) (*PriceRule, error) {
		pr := &PriceRule{}
		_, err := pr.Create("", "prod-1", "", "tn-1", "br-1", "", "GB", "GBP", "", structure, "MONTHLY",
			"", "", "", "", 250, time.Now(), unit, size)
		return pr, err
	}
	if pr, err := create("USAGE_BASED", " bytes ", 1048576); err != nil || pr.UsageUnit != "BYTES" || pr.UsageUnitSize != 1048576 {
		t.Fatalf("got %+v, %v", pr, err)
	}
	if pr, err := create("RECURRING", "", 0); err != nil || pr.UsageUnitSize != 1 {
		t.Fatalf("recurring rule without unit should default size 1: %+v, %v", pr, err)
	}
	for name, tc := range map[string]struct {
		structure, unit string
		size            int64
		want            error
	}{
		"usage rule without unit": {"USAGE_BASED", "", 1, ErrMissingUsageUnit},
		"unknown unit":            {"USAGE_BASED", "MB", 1, ErrInvalidUsageUnit},
		"negative size":           {"USAGE_BASED", "SECONDS", -60, ErrInvalidUsageUnit},
	} {
		if _, err := create(tc.structure, tc.unit, tc.size); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// A USAGE_BASED rule created before units existed has none; the database
// refuses to update it until one is set. Update must say so instead of letting
// the UPDATE hit the constraint, accept a unit, and keep a unit it already has.
func TestUpdateUsageUnit(t *testing.T) {
	legacy := func() *PriceRule {
		return &PriceRule{ChargeStructure: ChargeStructureUsageBased, AmountMinorUnits: 100, CurrencyCode: "USD", UsageUnitSize: 1}
	}
	if _, err := legacy().Update(300, "USD", "HALF_UP", "", 0); !errors.Is(err, ErrMissingUsageUnit) {
		t.Fatalf("legacy rule without unit: err = %v, want ErrMissingUsageUnit", err)
	}
	pr := legacy()
	if _, err := pr.Update(300, "USD", "HALF_UP", " bytes ", 1048576); err != nil {
		t.Fatalf("set unit on update: %v", err)
	}
	if pr.UsageUnit != "BYTES" || pr.UsageUnitSize != 1048576 || pr.AmountMinorUnits != 300 {
		t.Fatalf("after update: %+v", pr)
	}
	if _, err := pr.Update(400, "USD", "HALF_UP", "", 0); err != nil || pr.UsageUnit != "BYTES" || pr.UsageUnitSize != 1048576 {
		t.Fatalf("omitted unit must be kept: %+v, %v", pr, err)
	}
	if _, err := legacy().Update(400, "USD", "HALF_UP", "LITRES", 1); !errors.Is(err, ErrInvalidUsageUnit) {
		t.Fatalf("bad unit: err = %v, want ErrInvalidUsageUnit", err)
	}
	if pr.AmountMinorUnits != 400 || pr.UsageUnit != "BYTES" {
		t.Fatalf("a refused update must change nothing: %+v", pr)
	}
	if _, err := pr.Update(500, "USD", "HALF_UP", "", 1); !errors.Is(err, ErrUsageUnitLocked) {
		t.Fatalf("changing the size of a set unit: err = %v, want ErrUsageUnitLocked", err)
	}
	if _, err := pr.Update(500, "USD", "HALF_UP", "SECONDS", 0); !errors.Is(err, ErrUsageUnitLocked) {
		t.Fatalf("changing a set unit: err = %v, want ErrUsageUnitLocked", err)
	}
	if _, err := pr.Update(500, "USD", "HALF_UP", "bytes", 1048576); err != nil || pr.AmountMinorUnits != 500 {
		t.Fatalf("restating the same unit must be allowed: %+v, %v", pr, err)
	}
	flat := &PriceRule{ChargeStructure: "FLAT", AmountMinorUnits: 1, CurrencyCode: "USD", UsageUnitSize: 1}
	if _, err := flat.Update(2, "USD", "HALF_UP", "", 0); err != nil {
		t.Fatalf("non-usage rule needs no unit: %v", err)
	}
}
