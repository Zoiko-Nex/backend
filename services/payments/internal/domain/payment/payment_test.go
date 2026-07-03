package payment

import (
	"errors"
	"testing"
	"time"
)

// ─── NewIntent validation ────────────────────────────────────────────────────

func validParams() NewIntentParams {
	return NewIntentParams{
		ID:               "pi_1",
		TenantID:         "tn_1",
		BrandID:          "brand_1",
		AccountID:        "acc_1",
		CustomerID:       "cust_1",
		PaymentRail:      "CARD",
		ProviderName:     "STRIPE",
		AmountMinorUnits: 1000,
		CurrencyCode:     "USD",
		IdempotencyKey:   "idem_1",
	}
}

func TestNewIntent_Validation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(p *NewIntentParams)
		wantErr error
	}{
		{
			name:    "valid",
			mutate:  func(p *NewIntentParams) {},
			wantErr: nil,
		},
		{
			name:    "missing tenant id",
			mutate:  func(p *NewIntentParams) { p.TenantID = "" },
			wantErr: ErrMissingTenantID,
		},
		{
			name:    "missing account id",
			mutate:  func(p *NewIntentParams) { p.AccountID = "" },
			wantErr: ErrMissingAccount,
		},
		{
			name:    "missing customer id",
			mutate:  func(p *NewIntentParams) { p.CustomerID = "" },
			wantErr: ErrMissingCustomer,
		},
		{
			name:    "missing idempotency key",
			mutate:  func(p *NewIntentParams) { p.IdempotencyKey = "" },
			wantErr: ErrMissingIdempotacy,
		},
		{
			name:    "invalid rail",
			mutate:  func(p *NewIntentParams) { p.PaymentRail = "BITCOIN" },
			wantErr: ErrInvalidRail,
		},
		{
			name:    "empty rail",
			mutate:  func(p *NewIntentParams) { p.PaymentRail = "" },
			wantErr: ErrInvalidRail,
		},
		{
			name:    "missing provider",
			mutate:  func(p *NewIntentParams) { p.ProviderName = "" },
			wantErr: ErrMissingProvider,
		},
		{
			name:    "missing currency",
			mutate:  func(p *NewIntentParams) { p.CurrencyCode = "" },
			wantErr: ErrMissingCurrency,
		},
		{
			name:    "zero amount",
			mutate:  func(p *NewIntentParams) { p.AmountMinorUnits = 0 },
			wantErr: ErrNonPositiveAmount,
		},
		{
			name:    "negative amount",
			mutate:  func(p *NewIntentParams) { p.AmountMinorUnits = -500 },
			wantErr: ErrNonPositiveAmount,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validParams()
			tt.mutate(&p)
			pi, err := NewIntent(p)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				if pi != nil {
					t.Fatalf("expected nil intent on error, got %+v", pi)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if pi.Status != StatusCreated {
				t.Errorf("expected status CREATED, got %s", pi.Status)
			}
			if pi.Version != 1 {
				t.Errorf("expected version 1, got %d", pi.Version)
			}
			if pi.ImmutableAfterStatus != StatusCaptured {
				t.Errorf("expected immutable_after_status CAPTURED, got %s", pi.ImmutableAfterStatus)
			}
		})
	}
}

func TestNewIntent_DefaultsRegion(t *testing.T) {
	p := validParams()
	p.DataResidencyRegion = ""
	pi, err := NewIntent(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.DataResidencyRegion != "us-east-1" {
		t.Errorf("expected default region us-east-1, got %s", pi.DataResidencyRegion)
	}
}

func TestNewIntent_PreservesExplicitRegion(t *testing.T) {
	p := validParams()
	p.DataResidencyRegion = "eu-west-1"
	pi, err := NewIntent(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.DataResidencyRegion != "eu-west-1" {
		t.Errorf("expected region eu-west-1, got %s", pi.DataResidencyRegion)
	}
}

func TestNewIntent_AllSupportedRails(t *testing.T) {
	rails := []string{"CARD", "ACH", "DIRECT_DEBIT", "MOBILE_MONEY", "WALLET", "WIRE", "MANUAL"}
	for _, rail := range rails {
		t.Run(rail, func(t *testing.T) {
			p := validParams()
			p.PaymentRail = rail
			if _, err := NewIntent(p); err != nil {
				t.Errorf("expected rail %s to be valid, got error %v", rail, err)
			}
		})
	}
}

func TestIsAsyncRail(t *testing.T) {
	tests := []struct {
		rail string
		want bool
	}{
		{"ACH", true},
		{"DIRECT_DEBIT", true},
		{"MOBILE_MONEY", true},
		{"WIRE", true},
		{"CARD", false},
		{"WALLET", false},
		{"MANUAL", false},
		{"UNKNOWN", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsAsyncRail(tt.rail); got != tt.want {
			t.Errorf("IsAsyncRail(%q) = %v, want %v", tt.rail, got, tt.want)
		}
	}
}

// ─── State machine ───────────────────────────────────────────────────────────

func newCreatedIntent(t *testing.T) *PaymentIntent {
	t.Helper()
	pi, err := NewIntent(validParams())
	if err != nil {
		t.Fatalf("failed to create fixture intent: %v", err)
	}
	return pi
}

func TestAuthorise_HappyPath(t *testing.T) {
	pi := newCreatedIntent(t)
	before := pi.Version
	if err := pi.Authorise("prov_pay_1", time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.Status != StatusAuthorised {
		t.Errorf("expected AUTHORISED, got %s", pi.Status)
	}
	if pi.ProviderPaymentID != "prov_pay_1" {
		t.Errorf("expected provider payment id to be set")
	}
	if pi.AuthorisedAt == nil {
		t.Errorf("expected AuthorisedAt to be set")
	}
	if pi.Version != before+1 {
		t.Errorf("expected version to increment, got %d -> %d", before, pi.Version)
	}
}

func TestAuthorise_EmptyProviderPaymentIDDoesNotOverwrite(t *testing.T) {
	pi := newCreatedIntent(t)
	if err := pi.Authorise("", time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.ProviderPaymentID != "" {
		t.Errorf("expected provider payment id to remain empty, got %s", pi.ProviderPaymentID)
	}
	if pi.Status != StatusAuthorised {
		t.Errorf("expected AUTHORISED, got %s", pi.Status)
	}
}

func TestIllegalTransitions(t *testing.T) {
	// Each case starts from a specific status and calls a transition that is
	// illegal from that status.
	type transitionCase struct {
		name      string
		setup     func(t *testing.T) *PaymentIntent
		attempt   func(pi *PaymentIntent) error
	}

	cases := []transitionCase{
		{
			name:  "capture before authorise",
			setup: newCreatedIntent,
			attempt: func(pi *PaymentIntent) error {
				return pi.Capture("prov_1", time.Now())
			},
		},
		{
			name:  "settle before capture",
			setup: newCreatedIntent,
			attempt: func(pi *PaymentIntent) error {
				return pi.Settle(1000, "USD", nil, time.Now())
			},
		},
		{
			name: "authorise already authorised",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Authorise("prov_1", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Authorise("prov_2", time.Now())
			},
		},
		{
			name: "capture already captured",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Authorise("prov_1", time.Now())
				_ = pi.Capture("prov_1", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Capture("prov_1", time.Now())
			},
		},
		{
			name: "settle already settled",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Authorise("prov_1", time.Now())
				_ = pi.Capture("prov_1", time.Now())
				_ = pi.Settle(1000, "USD", nil, time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Settle(1000, "USD", nil, time.Now())
			},
		},
		{
			name: "void after captured",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Authorise("prov_1", time.Now())
				_ = pi.Capture("prov_1", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Void("cancel", time.Now())
			},
		},
		{
			name: "fail after captured",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Authorise("prov_1", time.Now())
				_ = pi.Capture("prov_1", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Fail("late decline", time.Now())
			},
		},
		{
			name: "refund before capture",
			setup: newCreatedIntent,
			attempt: func(pi *PaymentIntent) error {
				return pi.MarkRefunded(time.Now())
			},
		},
		{
			name: "refund a voided intent",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Void("cancel", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.MarkRefunded(time.Now())
			},
		},
		{
			name: "void a failed intent",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Fail("declined", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Void("cancel", time.Now())
			},
		},
		{
			name: "authorise a voided intent",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Void("cancel", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Authorise("prov_1", time.Now())
			},
		},
		{
			name: "capture a failed intent",
			setup: func(t *testing.T) *PaymentIntent {
				pi := newCreatedIntent(t)
				_ = pi.Fail("declined", time.Now())
				return pi
			},
			attempt: func(pi *PaymentIntent) error {
				return pi.Capture("prov_1", time.Now())
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pi := tc.setup(t)
			statusBefore := pi.Status
			versionBefore := pi.Version
			err := tc.attempt(pi)
			if !errors.Is(err, ErrIllegalTransition) {
				t.Fatalf("expected ErrIllegalTransition, got %v", err)
			}
			if pi.Status != statusBefore {
				t.Errorf("status must not change on illegal transition: was %s, now %s", statusBefore, pi.Status)
			}
			if pi.Version != versionBefore {
				t.Errorf("version must not change on illegal transition: was %d, now %d", versionBefore, pi.Version)
			}
		})
	}
}

func TestMarkRefunded_FromCapturedOrSettled(t *testing.T) {
	t.Run("from captured", func(t *testing.T) {
		pi := newCreatedIntent(t)
		_ = pi.Authorise("prov_1", time.Now())
		_ = pi.Capture("prov_1", time.Now())
		if err := pi.MarkRefunded(time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusRefunded {
			t.Errorf("expected REFUNDED, got %s", pi.Status)
		}
	})
	t.Run("from settled", func(t *testing.T) {
		pi := newCreatedIntent(t)
		_ = pi.Authorise("prov_1", time.Now())
		_ = pi.Capture("prov_1", time.Now())
		_ = pi.Settle(1000, "USD", nil, time.Now())
		if err := pi.MarkRefunded(time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusRefunded {
			t.Errorf("expected REFUNDED, got %s", pi.Status)
		}
	})
}

func TestVoid_FromCreatedAndAuthorised(t *testing.T) {
	t.Run("from created", func(t *testing.T) {
		pi := newCreatedIntent(t)
		if err := pi.Void("customer cancelled", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusVoided {
			t.Errorf("expected VOIDED, got %s", pi.Status)
		}
		if pi.FailureReason != "customer cancelled" {
			t.Errorf("expected reason to be recorded")
		}
	})
	t.Run("from authorised", func(t *testing.T) {
		pi := newCreatedIntent(t)
		_ = pi.Authorise("prov_1", time.Now())
		if err := pi.Void("merchant cancelled", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusVoided {
			t.Errorf("expected VOIDED, got %s", pi.Status)
		}
	})
}

func TestFail_FromCreatedAndAuthorised(t *testing.T) {
	t.Run("from created", func(t *testing.T) {
		pi := newCreatedIntent(t)
		if err := pi.Fail("card declined", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusFailed {
			t.Errorf("expected FAILED, got %s", pi.Status)
		}
		if pi.FailedAt == nil {
			t.Errorf("expected FailedAt to be set")
		}
	})
	t.Run("from authorised", func(t *testing.T) {
		pi := newCreatedIntent(t)
		_ = pi.Authorise("prov_1", time.Now())
		if err := pi.Fail("later decline", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pi.Status != StatusFailed {
			t.Errorf("expected FAILED, got %s", pi.Status)
		}
	})
}

func TestSettle_SettledAmountOptional(t *testing.T) {
	pi := newCreatedIntent(t)
	_ = pi.Authorise("prov_1", time.Now())
	_ = pi.Capture("prov_1", time.Now())
	// Passing 0 must not overwrite settled amount fields.
	if err := pi.Settle(0, "", nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.SettledAmountMinorUnits != 0 {
		t.Errorf("expected settled amount to remain zero, got %d", pi.SettledAmountMinorUnits)
	}
	if pi.Status != StatusSettled {
		t.Errorf("expected SETTLED, got %s", pi.Status)
	}
}

func TestSettle_WithFXSnapshot(t *testing.T) {
	pi := newCreatedIntent(t)
	_ = pi.Authorise("prov_1", time.Now())
	_ = pi.Capture("prov_1", time.Now())
	fx := &FXSnapshot{
		RateID:         "fx_1",
		BaseCurrency:   "USD",
		TargetCurrency: "EUR",
		RateValue:      "0.92",
	}
	if err := pi.Settle(920, "EUR", fx, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pi.FX == nil || pi.FX.RateID != "fx_1" {
		t.Errorf("expected FX snapshot to be recorded, got %+v", pi.FX)
	}
	if pi.SettledCurrencyCode != "EUR" || pi.SettledAmountMinorUnits != 920 {
		t.Errorf("expected settled currency/amount to be recorded, got %s/%d", pi.SettledCurrencyCode, pi.SettledAmountMinorUnits)
	}
}

func TestIsImmutable(t *testing.T) {
	tests := []struct {
		status string
		want   bool
	}{
		{StatusCreated, false},
		{StatusAuthorised, false},
		{StatusCaptured, true},
		{StatusSettled, true},
		{StatusRefunded, true},
		{StatusFailed, false},
		{StatusVoided, false},
	}
	for _, tt := range tests {
		pi := &PaymentIntent{Status: tt.status}
		if got := pi.IsImmutable(); got != tt.want {
			t.Errorf("IsImmutable() for status %s = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestTouch_IncrementsVersionAndUpdatesTimestamp(t *testing.T) {
	pi := newCreatedIntent(t)
	beforeVersion := pi.Version
	beforeUpdated := pi.UpdatedAt
	time.Sleep(1 * time.Millisecond)
	pi.touch()
	if pi.Version != beforeVersion+1 {
		t.Errorf("expected version increment")
	}
	if !pi.UpdatedAt.After(beforeUpdated) {
		t.Errorf("expected UpdatedAt to advance")
	}
}
