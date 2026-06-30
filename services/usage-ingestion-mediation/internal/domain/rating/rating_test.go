package rating

import "testing"

// TestRate_MoneyIsIntegerExact locks in the ADR-011/§16 fix: monetary values
// are computed with integer arithmetic (tax derived purely as int64, charge
// rounded to the nearest minor unit) — never via float on an amount.
func TestRate_MoneyIsIntegerExact(t *testing.T) {
	r, _, err := Rate(
		"n1", "r1", "t1", "b1", "US-CA", // normalisedID, rawRecordID, tenantID, brandID, jurisdictionCode
		"p1", "cv1", "cc1", // productID, catalogVersionID, chargeCode
		"al1", "MB", // allowanceID, allowanceUnit
		"USD", "TELECOM", // currencyCode, taxCategory
		"DATA", "USD", "pn1", // usageType, partnerCurrencyCode, partnerID
		"ev1", "tester", "corr1", // evidenceID, ratedBy, correlationID
		350, 0, // ratePerUnit, partnerCostMinorUnits
		2.5, 0, // quantityRated, allowanceConsumed
		875,  // taxRateBps (8.75%)
		true, // isBillable
		"",   // nonBillableReason
	)
	if err != nil {
		t.Fatalf("Rate returned error: %v", err)
	}
	// charge = round(350 * 2.5) = 875 minor units
	if r.ChargeAmountMinorUnits != 875 {
		t.Errorf("ChargeAmountMinorUnits = %d, want 875", r.ChargeAmountMinorUnits)
	}
	// tax = 875 * 875 / 10000 = 76 (integer division, no float drift)
	if r.TaxAmountMinorUnits != 76 {
		t.Errorf("TaxAmountMinorUnits = %d, want 76", r.TaxAmountMinorUnits)
	}
}

// TestRate_ChargeRoundsHalfAwayFromZero verifies fractional usage rounds to the
// nearest minor unit rather than truncating.
func TestRate_ChargeRoundsHalfAwayFromZero(t *testing.T) {
	r, _, err := Rate(
		"n2", "r2", "t1", "b1", "US-CA",
		"p1", "cv1", "cc1",
		"al1", "MB",
		"USD", "TELECOM",
		"DATA", "USD", "pn1",
		"ev1", "tester", "corr1",
		101, 0,
		1.5, 0, // 101 * 1.5 = 151.5 -> rounds to 152 (truncation would give 151)
		0,
		true,
		"",
	)
	if err != nil {
		t.Fatalf("Rate returned error: %v", err)
	}
	if r.ChargeAmountMinorUnits != 152 {
		t.Errorf("ChargeAmountMinorUnits = %d, want 152 (rounded, not truncated)", r.ChargeAmountMinorUnits)
	}
}
