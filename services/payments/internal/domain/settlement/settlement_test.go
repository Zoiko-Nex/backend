package settlement

import (
	"errors"
	"testing"
	"time"
)

func validSettlementParams() NewSettlementParams {
	return NewSettlementParams{
		ID:               "st_1",
		PaymentIntentID:  "pi_1",
		TenantID:         "tn_1",
		ProviderName:     "STRIPE",
		GrossAmountMinor: 1000,
		FeeAmountMinor:   30,
		CurrencyCode:     "USD",
	}
}

func TestNew_Validation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(p *NewSettlementParams)
		wantErr error
	}{
		{"valid", func(p *NewSettlementParams) {}, nil},
		{"missing payment intent id", func(p *NewSettlementParams) { p.PaymentIntentID = "" }, ErrMissingIntent},
		{"missing provider", func(p *NewSettlementParams) { p.ProviderName = "" }, ErrMissingProvider},
		{"missing currency", func(p *NewSettlementParams) { p.CurrencyCode = "" }, ErrMissingCurrency},
		{"negative gross", func(p *NewSettlementParams) { p.GrossAmountMinor = -1 }, ErrNegativeAmount},
		{"negative fee", func(p *NewSettlementParams) { p.FeeAmountMinor = -1 }, ErrNegativeAmount},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validSettlementParams()
			tt.mutate(&p)
			s, err := New(p)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				if s != nil {
					t.Fatalf("expected nil settlement on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestNew_NetAmountIsExactIntegerMath(t *testing.T) {
	p := validSettlementParams()
	p.GrossAmountMinor = 10000
	p.FeeAmountMinor = 299
	s, err := New(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.NetAmountMinor != 9701 {
		t.Errorf("expected net 9701, got %d", s.NetAmountMinor)
	}
}

func TestNew_FeeExceedsGrossYieldsNegativeNet(t *testing.T) {
	// Domain currently allows fee > gross (both individually non-negative);
	// net becomes negative. Documented here as current behavior — the usecase
	// or a future ADR may want to reject this, but the aggregate itself does not.
	p := validSettlementParams()
	p.GrossAmountMinor = 100
	p.FeeAmountMinor = 150
	s, err := New(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.NetAmountMinor != -50 {
		t.Errorf("expected net -50, got %d", s.NetAmountMinor)
	}
}

func TestNew_DefaultsRegionAndSettledAt(t *testing.T) {
	p := validSettlementParams()
	p.DataResidencyRegion = ""
	before := time.Now().UTC()
	s, err := New(p)
	after := time.Now().UTC()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.DataResidencyRegion != "us-east-1" {
		t.Errorf("expected default region us-east-1, got %s", s.DataResidencyRegion)
	}
	if s.SettledAt.Before(before) || s.SettledAt.After(after) {
		t.Errorf("expected SettledAt to default to now, got %v (window %v-%v)", s.SettledAt, before, after)
	}
}

func TestNew_PreservesExplicitSettledAt(t *testing.T) {
	p := validSettlementParams()
	explicit := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	p.SettledAt = explicit
	s, err := New(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !s.SettledAt.Equal(explicit) {
		t.Errorf("expected SettledAt %v, got %v", explicit, s.SettledAt)
	}
}

func TestNew_ZeroAmountsAreValid(t *testing.T) {
	p := validSettlementParams()
	p.GrossAmountMinor = 0
	p.FeeAmountMinor = 0
	s, err := New(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.NetAmountMinor != 0 {
		t.Errorf("expected net 0, got %d", s.NetAmountMinor)
	}
}
