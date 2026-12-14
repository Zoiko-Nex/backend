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
