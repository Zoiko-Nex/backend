package rating

import (
	"errors"
	"testing"
	"time"
)

// ─── helpers ────────────────────────────────────────────────────────────────

func validReservationArgs() (id, tenantID, brandID, balanceAccountID, subscriberID, accountID, customerID,
	productID, catalogVersionID, idempotencyKey, currencyCode, roundingPolicyID,
	dataResidencyRegion, jurisdictionCode,
	causationID, correlationID, traceID, sourceSystem, createdBy string, amount int64) {
	return "res_1", "tenant_1", "brand_1", "bal_1", "sub_1", "acct_1", "cust_1",
		"prod_1", "cat_v1", "idem_1", "USD", "HALF_UP",
		"us-east-1", "US",
		"cause_1", "corr_1", "trace_1", "rating-charging", "system", 1000
}

func newRequestedReservation(t *testing.T) *OCSReservation {
	t.Helper()
	r := &OCSReservation{}
	id, tenantID, brandID, balanceAccountID, subscriberID, accountID, customerID,
		productID, catalogVersionID, idempotencyKey, currencyCode, roundingPolicyID,
		dataResidencyRegion, jurisdictionCode,
		causationID, correlationID, traceID, sourceSystem, createdBy, amount := validReservationArgs()

	_, err := r.Request(id, tenantID, brandID, balanceAccountID, subscriberID, accountID, customerID,
		productID, catalogVersionID, idempotencyKey, currencyCode, roundingPolicyID,
		dataResidencyRegion, jurisdictionCode,
		causationID, correlationID, traceID, sourceSystem, createdBy, amount)
	if err != nil {
		t.Fatalf("Request() unexpected error: %v", err)
	}
	return r
}

func newReservedReservation(t *testing.T, expiresAt time.Time) *OCSReservation {
	t.Helper()
	r := newRequestedReservation(t)
	if _, err := r.Reserve(expiresAt, "cause_2", "system"); err != nil {
		t.Fatalf("Reserve() unexpected error: %v", err)
	}
	return r
}

func newAuthorisedReservation(t *testing.T, expiresAt time.Time) *OCSReservation {
	t.Helper()
	r := newReservedReservation(t, expiresAt)
	if _, err := r.Authorise("cause_3", "system"); err != nil {
		t.Fatalf("Authorise() unexpected error: %v", err)
	}
	return r
}

// ─── OCSReservation.Validate ────────────────────────────────────────────────

func TestOCSReservation_Validate(t *testing.T) {
	base := func() *OCSReservation {
		return &OCSReservation{
			TenantID:            "tenant_1",
			SubscriberID:        "sub_1",
			IdempotencyKey:      "idem_1",
			CurrencyCode:        "USD",
			ReservedMinorUnits:  100,
			DataResidencyRegion: "us-east-1",
		}
	}

	tests := []struct {
		name    string
		mutate  func(*OCSReservation)
		wantErr error
	}{
		{"valid", func(r *OCSReservation) {}, nil},
		{"missing tenant", func(r *OCSReservation) { r.TenantID = "" }, ErrMissingTenantID},
		{"missing subscriber", func(r *OCSReservation) { r.SubscriberID = "" }, ErrMissingSubscriberID},
		{"missing idempotency key", func(r *OCSReservation) { r.IdempotencyKey = "" }, ErrMissingIdempotencyKey},
		{"missing currency", func(r *OCSReservation) { r.CurrencyCode = "" }, ErrMissingCurrencyCode},
		{"negative amount", func(r *OCSReservation) { r.ReservedMinorUnits = -1 }, ErrNegativeAmount},
		{"zero amount is valid", func(r *OCSReservation) { r.ReservedMinorUnits = 0 }, nil},
		{"missing residency region", func(r *OCSReservation) { r.DataResidencyRegion = "" }, nil}, // checked separately below
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := base()
			tt.mutate(r)
			err := r.Validate()
			if tt.name == "missing residency region" {
				if err == nil {
					t.Fatalf("expected error for missing data_residency_region, got nil")
				}
				return
			}
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected error %v, got %v", tt.wantErr, err)
			}
		})
	}
}

// ─── OCSReservation.Request ─────────────────────────────────────────────────

func TestOCSReservation_Request(t *testing.T) {
	t.Run("success sets fields and returns requested event", func(t *testing.T) {
		r := newRequestedReservation(t)
		if r.Status != OCSStatusRequested {
			t.Fatalf("expected status %q, got %q", OCSStatusRequested, r.Status)
		}
		if r.Version != 1 {
			t.Fatalf("expected version 1, got %d", r.Version)
		}
		if r.ReservedMinorUnits != 1000 {
			t.Fatalf("expected reserved amount 1000, got %d", r.ReservedMinorUnits)
		}
	})

	t.Run("invalid input propagates validation error", func(t *testing.T) {
		r := &OCSReservation{}
		_, err := r.Request("res_1", "", "brand_1", "bal_1", "sub_1", "acct_1", "cust_1",
			"prod_1", "cat_v1", "idem_1", "USD", "HALF_UP",
			"us-east-1", "US", "cause_1", "corr_1", "trace_1", "rating-charging", "system", 1000)
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("negative amount rejected", func(t *testing.T) {
		r := &OCSReservation{}
		_, err := r.Request("res_1", "tenant_1", "brand_1", "bal_1", "sub_1", "acct_1", "cust_1",
			"prod_1", "cat_v1", "idem_1", "USD", "HALF_UP",
			"us-east-1", "US", "cause_1", "corr_1", "trace_1", "rating-charging", "system", -50)
		if !errors.Is(err, ErrNegativeAmount) {
			t.Fatalf("expected ErrNegativeAmount, got %v", err)
		}
	})
}

// ─── State machine transitions ──────────────────────────────────────────────

func TestOCSReservation_Reserve(t *testing.T) {
	expiry := time.Now().UTC().Add(10 * time.Minute)

	t.Run("REQUESTED -> RESERVED succeeds and sets expiry", func(t *testing.T) {
		r := newRequestedReservation(t)
		ev, err := r.Reserve(expiry, "cause_2", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusReserved {
			t.Fatalf("expected status %q, got %q", OCSStatusReserved, r.Status)
		}
		if r.ExpiresAt == nil || !r.ExpiresAt.Equal(expiry) {
			t.Fatalf("expected expiry %v, got %v", expiry, r.ExpiresAt)
		}
		if r.ReservedAt == nil {
			t.Fatalf("expected ReservedAt to be set")
		}
		if r.Version != 2 {
			t.Fatalf("expected version 2, got %d", r.Version)
		}
		if ev.EventType != "rating.charge.reserved.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
	})

	t.Run("illegal transition from DEBITED (terminal) rejected", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry)
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); err != nil {
			t.Fatalf("setup Debit failed: %v", err)
		}
		if _, err := r.Reserve(expiry, "cause_5", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("illegal transition from RESERVED back to RESERVED rejected", func(t *testing.T) {
		r := newReservedReservation(t, expiry)
		if _, err := r.Reserve(expiry, "cause_2", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("unknown state rejected", func(t *testing.T) {
		r := newRequestedReservation(t)
		r.Status = "BOGUS_STATE"
		if _, err := r.Reserve(expiry, "cause_2", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition for unknown state, got %v", err)
		}
	})
}

func TestOCSReservation_Authorise(t *testing.T) {
	expiry := time.Now().UTC().Add(10 * time.Minute)

	t.Run("RESERVED -> AUTHORISED succeeds", func(t *testing.T) {
		r := newReservedReservation(t, expiry)
		ev, err := r.Authorise("cause_3", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusAuthorised {
			t.Fatalf("expected status %q, got %q", OCSStatusAuthorised, r.Status)
		}
		if ev.EventType != "rating.charge.authorised.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
	})

	t.Run("REQUESTED -> AUTHORISED is illegal (must reserve first)", func(t *testing.T) {
		r := newRequestedReservation(t)
		if _, err := r.Authorise("cause_3", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

func TestOCSReservation_Debit(t *testing.T) {
	expiry := time.Now().UTC().Add(10 * time.Minute)

	t.Run("AUTHORISED -> DEBITED succeeds with evidence", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry)
		ev, err := r.Debit(800, "ev_1", "cause_4", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusDebited {
			t.Fatalf("expected status %q, got %q", OCSStatusDebited, r.Status)
		}
		if r.DebitedMinorUnits == nil || *r.DebitedMinorUnits != 800 {
			t.Fatalf("expected debited amount 800, got %v", r.DebitedMinorUnits)
		}
		if r.EvidenceID != "ev_1" {
			t.Fatalf("expected evidence id to be set")
		}
		if r.DebitedAt == nil {
			t.Fatalf("expected DebitedAt to be set")
		}
		if ev.EventType != "rating.charge.debited.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
	})

	t.Run("debit can differ from reserved amount (partial usage)", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry) // reserved 1000
		_, err := r.Debit(250, "ev_1", "cause_4", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *r.DebitedMinorUnits != 250 {
			t.Fatalf("expected debited 250, got %d", *r.DebitedMinorUnits)
		}
	})

	t.Run("negative debit amount rejected", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry)
		if _, err := r.Debit(-1, "ev_1", "cause_4", "system"); !errors.Is(err, ErrNegativeAmount) {
			t.Fatalf("expected ErrNegativeAmount, got %v", err)
		}
	})

	t.Run("missing evidence id rejected (ZN-ADR-012)", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry)
		if _, err := r.Debit(500, "", "cause_4", "system"); !errors.Is(err, ErrMissingEvidenceID) {
			t.Fatalf("expected ErrMissingEvidenceID, got %v", err)
		}
	})

	t.Run("expired reservation cannot be debited", func(t *testing.T) {
		pastExpiry := time.Now().UTC().Add(-1 * time.Minute)
		r := newAuthorisedReservation(t, pastExpiry)
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); !errors.Is(err, ErrReservationExpired) {
			t.Fatalf("expected ErrReservationExpired, got %v", err)
		}
		// Status must remain AUTHORISED — a rejected debit must not silently
		// mutate the aggregate's lifecycle state.
		if r.Status != OCSStatusAuthorised {
			t.Fatalf("expected status to remain AUTHORISED after failed debit, got %q", r.Status)
		}
	})

	t.Run("nil ExpiresAt does not block debit", func(t *testing.T) {
		r := newAuthorisedReservation(t, time.Now().UTC().Add(10*time.Minute))
		r.ExpiresAt = nil
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); err != nil {
			t.Fatalf("unexpected error with nil ExpiresAt: %v", err)
		}
	})

	t.Run("double debit rejected by state machine (terminal DEBITED)", func(t *testing.T) {
		r := newAuthorisedReservation(t, expiry)
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); err != nil {
			t.Fatalf("first debit failed: %v", err)
		}
		if _, err := r.Debit(500, "ev_2", "cause_5", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition on second debit, got %v", err)
		}
	})

	t.Run("debit from REQUESTED (never reserved) is illegal", func(t *testing.T) {
		r := newRequestedReservation(t)
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

func TestOCSReservation_Reject(t *testing.T) {
	t.Run("REQUESTED -> REJECTED succeeds with reason", func(t *testing.T) {
		r := newRequestedReservation(t)
		ev, err := r.Reject("insufficient balance", "cause_2", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusRejected {
			t.Fatalf("expected status %q, got %q", OCSStatusRejected, r.Status)
		}
		if ev.Reason != "insufficient balance" {
			t.Fatalf("expected reason to be carried on event, got %q", ev.Reason)
		}
	})

	t.Run("RESERVED -> REJECTED succeeds", func(t *testing.T) {
		r := newReservedReservation(t, time.Now().UTC().Add(10*time.Minute))
		if _, err := r.Reject("policy block", "cause_2", "system"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusRejected {
			t.Fatalf("expected status %q, got %q", OCSStatusRejected, r.Status)
		}
	})

	t.Run("AUTHORISED -> REJECTED is illegal", func(t *testing.T) {
		r := newAuthorisedReservation(t, time.Now().UTC().Add(10*time.Minute))
		if _, err := r.Reject("too late", "cause_2", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

func TestOCSReservation_Expire(t *testing.T) {
	t.Run("RESERVED -> TIMED_OUT succeeds (reservation timeout release)", func(t *testing.T) {
		r := newReservedReservation(t, time.Now().UTC().Add(-1*time.Second))
		ev, err := r.Expire("cause_2", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusTimedOut {
			t.Fatalf("expected status %q, got %q", OCSStatusTimedOut, r.Status)
		}
		if ev.EventType != "rating.charge.reservation_timed_out.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
	})

	t.Run("AUTHORISED -> TIMED_OUT is illegal (must be RESERVED)", func(t *testing.T) {
		r := newAuthorisedReservation(t, time.Now().UTC().Add(10*time.Minute))
		if _, err := r.Expire("cause_2", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("REQUESTED -> TIMED_OUT is illegal", func(t *testing.T) {
		r := newRequestedReservation(t)
		if _, err := r.Expire("cause_2", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

func TestOCSReservation_RefundIssue(t *testing.T) {
	t.Run("AUTHORISED -> REFUND_ISSUED succeeds", func(t *testing.T) {
		r := newAuthorisedReservation(t, time.Now().UTC().Add(10*time.Minute))
		ev, err := r.RefundIssue("cause_5", "ev_ref_1", "system")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != OCSStatusRefunded {
			t.Fatalf("expected status %q, got %q", OCSStatusRefunded, r.Status)
		}
		if r.RefundedAt == nil {
			t.Fatalf("expected RefundedAt to be set")
		}
		if ev.EventType != "rating.charge.refund_issued.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
	})

	t.Run("DEBITED -> REFUND_ISSUED is illegal (debited is terminal)", func(t *testing.T) {
		r := newAuthorisedReservation(t, time.Now().UTC().Add(10*time.Minute))
		if _, err := r.Debit(500, "ev_1", "cause_4", "system"); err != nil {
			t.Fatalf("setup debit failed: %v", err)
		}
		if _, err := r.RefundIssue("cause_5", "ev_ref_1", "system"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

// ─── AppendRatedCharge (postpaid) ───────────────────────────────────────────

func TestAppendRatedCharge(t *testing.T) {
	usageTime := time.Now().UTC().Add(-1 * time.Hour)

	validCall := func() (*RatedCharge, *RatedChargeEvent, error) {
		return AppendRatedCharge(
			"rc_1", "tenant_1", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"cat_v1", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"ev_1", "cause_1", "corr_1", "trace_1", "rating-charging",
			1234,
			"1048576.0000",
			usageTime,
		)
	}

	t.Run("success creates append-only record and event", func(t *testing.T) {
		rc, ev, err := validCall()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rc.AmountMinorUnits != 1234 {
			t.Fatalf("expected amount 1234, got %d", rc.AmountMinorUnits)
		}
		if rc.CatalogVersionID != "cat_v1" {
			t.Fatalf("expected catalog version to be preserved exactly (ZN-ADR-008), got %q", rc.CatalogVersionID)
		}
		if rc.Version != 1 {
			t.Fatalf("expected version 1, got %d", rc.Version)
		}
		if ev.EventType != "rating.usage.rated.v1" {
			t.Fatalf("unexpected event type: %s", ev.EventType)
		}
		if ev.AmountMinorUnits != rc.AmountMinorUnits {
			t.Fatalf("event amount must mirror charge amount")
		}
	})

	t.Run("missing tenant id rejected", func(t *testing.T) {
		_, _, err := AppendRatedCharge(
			"rc_1", "", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"cat_v1", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"ev_1", "cause_1", "corr_1", "trace_1", "rating-charging",
			1234, "1.0", usageTime,
		)
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("negative amount rejected (ZN-ADR-011)", func(t *testing.T) {
		_, _, err := AppendRatedCharge(
			"rc_1", "tenant_1", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"cat_v1", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"ev_1", "cause_1", "corr_1", "trace_1", "rating-charging",
			-1, "1.0", usageTime,
		)
		if !errors.Is(err, ErrNegativeAmount) {
			t.Fatalf("expected ErrNegativeAmount, got %v", err)
		}
	})

	t.Run("missing evidence id rejected (ZN-ADR-012)", func(t *testing.T) {
		_, _, err := AppendRatedCharge(
			"rc_1", "tenant_1", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"cat_v1", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"", "cause_1", "corr_1", "trace_1", "rating-charging",
			1234, "1.0", usageTime,
		)
		if !errors.Is(err, ErrMissingEvidenceID) {
			t.Fatalf("expected ErrMissingEvidenceID, got %v", err)
		}
	})

	t.Run("missing catalog version rejected (ZN-ADR-008 historical reproducibility)", func(t *testing.T) {
		_, _, err := AppendRatedCharge(
			"rc_1", "tenant_1", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"ev_1", "cause_1", "corr_1", "trace_1", "rating-charging",
			1234, "1.0", usageTime,
		)
		if err == nil {
			t.Fatalf("expected error for missing catalog_version_id")
		}
	})

	t.Run("zero amount is valid (free/zero-rated usage)", func(t *testing.T) {
		rc, _, err := AppendRatedCharge(
			"rc_1", "tenant_1", "brand_1", "norm_usage_1", "raw_1",
			"sub_1", "acct_1", "cust_1", "prod_1",
			"cat_v1", "rule_v1",
			"USD", "HALF_UP", "DATA", "MB",
			"STANDARD_TAX", "",
			"us-east-1", "US",
			"ev_1", "cause_1", "corr_1", "trace_1", "rating-charging",
			0, "0.0", usageTime,
		)
		if err != nil {
			t.Fatalf("unexpected error for zero amount: %v", err)
		}
		if rc.AmountMinorUnits != 0 {
			t.Fatalf("expected zero amount, got %d", rc.AmountMinorUnits)
		}
	})

	t.Run("quantity retained as decimal string, not parsed to float (ZN-ADR-011)", func(t *testing.T) {
		rc, _, err := validCall()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rc.Quantity != "1048576.0000" {
			t.Fatalf("expected quantity preserved exactly as decimal string, got %q", rc.Quantity)
		}
	})
}

// ─── BalanceAccount ─────────────────────────────────────────────────────────

func TestBalanceAccount_AvailableMinorUnits(t *testing.T) {
	tests := []struct {
		name     string
		balance  int64
		reserved int64
		want     int64
	}{
		{"no reservation", 1000, 0, 1000},
		{"partial reservation", 1000, 400, 600},
		{"fully reserved", 1000, 1000, 0},
		{"over-reserved yields negative available (should never happen but must not panic)", 1000, 1200, -200},
		{"zero balance", 0, 0, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ba := &BalanceAccount{BalanceMinorUnits: tt.balance, ReservedMinorUnits: tt.reserved}
			if got := ba.AvailableMinorUnits(); got != tt.want {
				t.Fatalf("expected %d, got %d", tt.want, got)
			}
		})
	}
}
