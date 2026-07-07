package costline

import (
	"errors"
	"testing"
	"time"
)

func validRecordArgs() (id, tenantID, brandID, partnerID, partnerName, ratedChargeID, settlementType string, costMinorUnits int64, revenueMinorUnits *int64, sharePct *string, currencyCode, roundingPolicyID, settlementPeriod, fxRateID, fxRateSource string, fxRateTimestamp *time.Time, policyVersionID, createdBy string) {
	return "cl_1", "tn_1", "brand_1", "partner_1", "Partner One", "charge_1", SettlementTypeWholesaleCost,
		10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1"
}

func TestPartnerCostLine_Record(t *testing.T) {
	t.Run("records a valid cost line in ACTIVE status", func(t *testing.T) {
		cl := &PartnerCostLine{}
		event, err := cl.Record(validRecordArgs())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cl.Status != StatusActive {
			t.Errorf("expected status %s, got %s", StatusActive, cl.Status)
		}
		if cl.Version != 1 {
			t.Errorf("expected version 1, got %d", cl.Version)
		}
		if cl.ImmutableAfterStatus != StatusActive {
			t.Errorf("expected ImmutableAfterStatus %s, got %s", StatusActive, cl.ImmutableAfterStatus)
		}
		if event.EventType != "PartnerCostRecorded" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
		if event.CostAmountMinorUnits != 10000 {
			t.Errorf("expected 10000 minor units, got %d", event.CostAmountMinorUnits)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		cl := &PartnerCostLine{}
		_, err := cl.Record("cl_1", "", "brand_1", "partner_1", "Partner One", "charge_1", SettlementTypeWholesaleCost,
			10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing partner ID", func(t *testing.T) {
		cl := &PartnerCostLine{}
		_, err := cl.Record("cl_1", "tn_1", "brand_1", "", "Partner One", "charge_1", SettlementTypeWholesaleCost,
			10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, ErrMissingPartnerID) {
			t.Fatalf("expected ErrMissingPartnerID, got %v", err)
		}
	})

	t.Run("rejects invalid settlement type", func(t *testing.T) {
		cl := &PartnerCostLine{}
		_, err := cl.Record("cl_1", "tn_1", "brand_1", "partner_1", "Partner One", "charge_1", "NOT_A_TYPE",
			10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, ErrInvalidSettlementType) {
			t.Fatalf("expected ErrInvalidSettlementType, got %v", err)
		}
	})

	t.Run("rejects missing currency code", func(t *testing.T) {
		cl := &PartnerCostLine{}
		_, err := cl.Record("cl_1", "tn_1", "brand_1", "partner_1", "Partner One", "charge_1", SettlementTypeWholesaleCost,
			10000, nil, nil, "", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, ErrMissingCurrency) {
			t.Fatalf("expected ErrMissingCurrency, got %v", err)
		}
	})

	t.Run("rejects negative cost amount", func(t *testing.T) {
		cl := &PartnerCostLine{}
		_, err := cl.Record("cl_1", "tn_1", "brand_1", "partner_1", "Partner One", "charge_1", SettlementTypeWholesaleCost,
			-100, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("expected ErrInvalidAmount, got %v", err)
		}
	})
}

func TestPartnerCostLine_Reverse(t *testing.T) {
	t.Run("reverses an active cost line", func(t *testing.T) {
		cl := &PartnerCostLine{}
		if _, err := cl.Record(validRecordArgs()); err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}
		revenue := int64(2000)
		cl.RevenueAmountMinorUnits = &revenue

		reversal, event, err := cl.Reverse("cl_2", "billing dispute", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if cl.Status != StatusReversed {
			t.Errorf("expected original status %s, got %s", StatusReversed, cl.Status)
		}
		if cl.UpdatedBy != "user_2" {
			t.Errorf("expected UpdatedBy user_2, got %s", cl.UpdatedBy)
		}

		if reversal.Status != StatusActive {
			t.Errorf("expected reversal status %s, got %s", StatusActive, reversal.Status)
		}
		if reversal.CostAmountMinorUnits != -10000 {
			t.Errorf("expected reversal amount -10000, got %d", reversal.CostAmountMinorUnits)
		}
		if reversal.RevenueAmountMinorUnits == nil || *reversal.RevenueAmountMinorUnits != -2000 {
			t.Errorf("expected reversal revenue -2000, got %+v", reversal.RevenueAmountMinorUnits)
		}
		if reversal.ReversedCostLineID != cl.ID {
			t.Errorf("expected ReversedCostLineID %s, got %s", cl.ID, reversal.ReversedCostLineID)
		}
		if reversal.ReversalReason != "billing dispute" {
			t.Errorf("expected reversal reason to be recorded, got %s", reversal.ReversalReason)
		}

		if event.EventType != "PartnerCostReversed" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
		if event.CostAmountMinorUnits != -10000 {
			t.Errorf("expected event amount -10000, got %d", event.CostAmountMinorUnits)
		}
	})

	t.Run("cannot reverse an already reversed cost line", func(t *testing.T) {
		cl := &PartnerCostLine{}
		if _, err := cl.Record(validRecordArgs()); err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}
		if _, _, err := cl.Reverse("cl_2", "reason", "user_2"); err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}

		_, _, err := cl.Reverse("cl_3", "reason again", "user_3")
		if !errors.Is(err, ErrAlreadyReversed) {
			t.Fatalf("expected ErrAlreadyReversed, got %v", err)
		}
	})

	t.Run("cannot reverse a reversal line", func(t *testing.T) {
		cl := &PartnerCostLine{}
		if _, err := cl.Record(validRecordArgs()); err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}
		reversal, _, err := cl.Reverse("cl_2", "reason", "user_2")
		if err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}

		_, _, err = reversal.Reverse("cl_3", "reason again", "user_3")
		if !errors.Is(err, ErrReversalOfReversal) {
			t.Fatalf("expected ErrReversalOfReversal, got %v", err)
		}
	})
}

func TestPartnerCostLine_Validate(t *testing.T) {
	base := func() *PartnerCostLine {
		return &PartnerCostLine{
			TenantID:       "tn_1",
			PartnerID:      "partner_1",
			SettlementType: SettlementTypeCommission,
			CurrencyCode:   "USD",
		}
	}

	t.Run("nil share percentage is valid", func(t *testing.T) {
		cl := base()
		if err := cl.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("share percentage within 0-100 is valid", func(t *testing.T) {
		cl := base()
		pct := "42.5"
		cl.SharePercentage = &pct
		if err := cl.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("boundary values 0 and 100 are valid", func(t *testing.T) {
		for _, v := range []string{"0", "100"} {
			cl := base()
			pct := v
			cl.SharePercentage = &pct
			if err := cl.Validate(); err != nil {
				t.Errorf("expected %q to be valid, got %v", v, err)
			}
		}
	})

	t.Run("rejects share percentage above 100", func(t *testing.T) {
		cl := base()
		pct := "150"
		cl.SharePercentage = &pct
		if err := cl.Validate(); !errors.Is(err, ErrInvalidSharePct) {
			t.Fatalf("expected ErrInvalidSharePct, got %v", err)
		}
	})

	t.Run("rejects negative share percentage", func(t *testing.T) {
		cl := base()
		pct := "-20"
		cl.SharePercentage = &pct
		if err := cl.Validate(); !errors.Is(err, ErrInvalidSharePct) {
			t.Fatalf("expected ErrInvalidSharePct, got %v", err)
		}
	})

	t.Run("rejects non-numeric share percentage", func(t *testing.T) {
		cl := base()
		pct := "not-a-number"
		cl.SharePercentage = &pct
		if err := cl.Validate(); !errors.Is(err, ErrInvalidSharePct) {
			t.Fatalf("expected ErrInvalidSharePct, got %v", err)
		}
	})
}
