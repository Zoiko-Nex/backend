package rating

import (
	"errors"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/catalogue"
)

func TestComputeCharge(t *testing.T) {
	perMiB := &catalogue.PriceRule{ID: "r", AmountMinorUnits: 250, UsageUnit: "BYTES", UsageUnitSize: 1048576}
	perMinute := &catalogue.PriceRule{ID: "r", AmountMinorUnits: 5, UsageUnit: "SECONDS", UsageUnitSize: 60}
	for name, tc := range map[string]struct {
		rule    *catalogue.PriceRule
		qty     string
		unit    string
		want    int64
		wantErr error
	}{
		"100 MiB at 250/MiB":        {perMiB, "104857600", "BYTES", 25000, nil},
		"half a MiB rounds half up": {perMiB, "524288", "BYTES", 125, nil},
		"1 byte rounds to 0":        {perMiB, "1", "BYTES", 0, nil},
		"90 s at 5/min is 7.5 -> 8": {perMinute, "90", "SECONDS", 8, nil},
		"decimal quantity":          {perMinute, "30.6", "seconds", 3, nil},
		"zero quantity":             {perMinute, "0", "SECONDS", 0, nil},
		"unit mismatch":             {perMinute, "60", "BYTES", 0, ErrUnitMismatch},
		"rule without unit":         {&catalogue.PriceRule{AmountMinorUnits: 5, UsageUnitSize: 1}, "1", "UNITS", 0, ErrUnitMismatch},
		"negative quantity":         {perMinute, "-1", "SECONDS", 0, ErrInvalidQuantity},
		"not a number":              {perMinute, "abc", "SECONDS", 0, ErrInvalidQuantity},
	} {
		got, err := computeCharge(tc.rule, tc.qty, tc.unit)
		if !errors.Is(err, tc.wantErr) || got != tc.want {
			t.Errorf("%s: got %d, %v; want %d, %v", name, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestSelectPriceRule(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	past := now.Add(-48 * time.Hour)
	ended := now.Add(-time.Hour)
	rules := []catalogue.PriceRule{
		{ID: "recurring", ChargeStructure: "RECURRING", CurrencyCode: "GBP", EffectiveFrom: past},
		{ID: "generic-old", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", EffectiveFrom: past},
		{ID: "generic-new", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", EffectiveFrom: past.Add(time.Hour)},
		{ID: "gb", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", JurisdictionCode: "GB", EffectiveFrom: past},
		{ID: "gb-expired", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", JurisdictionCode: "GB", EffectiveFrom: past.Add(2 * time.Hour), EffectiveTo: &ended},
		{ID: "fr", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", JurisdictionCode: "FR", EffectiveFrom: now.Add(-time.Minute)},
		{ID: "future", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", EffectiveFrom: now.Add(time.Hour)},
		{ID: "usd", ChargeStructure: "USAGE_BASED", CurrencyCode: "USD", JurisdictionCode: "GB", EffectiveFrom: now.Add(-time.Minute)},
	}
	for name, tc := range map[string]struct {
		currency, jurisdiction string
		want                   string
	}{
		"jurisdiction rule wins":          {"GBP", "GB", "gb"},
		"other jurisdiction uses generic": {"GBP", "US", "generic-new"},
		"currency must match":             {"USD", "GB", "usd"},
		"no rule for currency":            {"EUR", "GB", ""},
	} {
		got, err := selectPriceRule(rules, tc.currency, tc.jurisdiction, now)
		if tc.want == "" {
			if !errors.Is(err, ErrNoPriceRule) {
				t.Errorf("%s: err = %v, want ErrNoPriceRule", name, err)
			}
			continue
		}
		if err != nil || got.ID != tc.want {
			t.Errorf("%s: got %v, %v; want %s", name, got, err, tc.want)
		}
	}
}
