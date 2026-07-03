package refund

import (
	"errors"
	"testing"
	"time"
)

func validRefundParams() NewRefundParams {
	return NewRefundParams{
		ID:                "rf_1",
		PaymentIntentID:   "pi_1",
		TenantID:          "tn_1",
		RefundAmountMinor: 500,
		CurrencyCode:      "USD",
		ReasonCode:        "CUSTOMER_REQUEST",
		IdempotencyKey:    "idem_1",
	}
}

func TestNew_Validation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(p *NewRefundParams)
		wantErr error
	}{
		{"valid", func(p *NewRefundParams) {}, nil},
		{"missing payment intent id", func(p *NewRefundParams) { p.PaymentIntentID = "" }, ErrMissingIntent},
		{"missing reason code", func(p *NewRefundParams) { p.ReasonCode = "" }, ErrMissingReason},
		{"missing idempotency key", func(p *NewRefundParams) { p.IdempotencyKey = "" }, ErrMissingIdempotacy},
		{"zero amount", func(p *NewRefundParams) { p.RefundAmountMinor = 0 }, ErrNonPositiveAmount},
		{"negative amount", func(p *NewRefundParams) { p.RefundAmountMinor = -100 }, ErrNonPositiveAmount},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validRefundParams()
			tt.mutate(&p)
			rf, err := New(p)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				if rf != nil {
					t.Fatalf("expected nil refund on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if rf.Status != StatusPending {
				t.Errorf("expected PENDING, got %s", rf.Status)
			}
			if rf.Version != 1 {
				t.Errorf("expected version 1, got %d", rf.Version)
			}
			if rf.RequestedAt.IsZero() {
				t.Errorf("expected RequestedAt to be set")
			}
		})
	}
}

func TestNew_DefaultsRegion(t *testing.T) {
	p := validRefundParams()
	p.DataResidencyRegion = ""
	rf, err := New(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.DataResidencyRegion != "us-east-1" {
		t.Errorf("expected default region us-east-1, got %s", rf.DataResidencyRegion)
	}
}

func newPendingRefund(t *testing.T) *Refund {
	t.Helper()
	rf, err := New(validRefundParams())
	if err != nil {
		t.Fatalf("failed to build fixture refund: %v", err)
	}
	return rf
}

func TestMarkProcessing_HappyPath(t *testing.T) {
	rf := newPendingRefund(t)
	if err := rf.MarkProcessing("prov_refund_1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.Status != StatusProcessing {
		t.Errorf("expected PROCESSING, got %s", rf.Status)
	}
	if rf.ProviderRefundID != "prov_refund_1" {
		t.Errorf("expected provider refund id to be set")
	}
	if rf.Version != 2 {
		t.Errorf("expected version to increment to 2, got %d", rf.Version)
	}
}

func TestMarkProcessing_IllegalFromNonPending(t *testing.T) {
	rf := newPendingRefund(t)
	_ = rf.MarkCompleted("prov_1", time.Now())
	if err := rf.MarkProcessing("prov_2"); !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

func TestMarkCompleted_FromPendingAndProcessing(t *testing.T) {
	t.Run("from pending", func(t *testing.T) {
		rf := newPendingRefund(t)
		if err := rf.MarkCompleted("prov_1", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rf.Status != StatusCompleted {
			t.Errorf("expected COMPLETED, got %s", rf.Status)
		}
		if rf.CompletedAt == nil {
			t.Errorf("expected CompletedAt to be set")
		}
	})
	t.Run("from processing", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkProcessing("prov_1")
		if err := rf.MarkCompleted("prov_1", time.Now()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rf.Status != StatusCompleted {
			t.Errorf("expected COMPLETED, got %s", rf.Status)
		}
	})
}

func TestMarkCompleted_IllegalFromCompletedOrFailed(t *testing.T) {
	t.Run("double completion", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkCompleted("prov_1", time.Now())
		if err := rf.MarkCompleted("prov_1", time.Now()); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("expected ErrIllegalTransition, got %v", err)
		}
	})
	t.Run("complete after failed", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkFailed("provider declined")
		if err := rf.MarkCompleted("prov_1", time.Now()); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("expected ErrIllegalTransition, got %v", err)
		}
	})
}

func TestMarkFailed_FromPendingAndProcessing(t *testing.T) {
	t.Run("from pending", func(t *testing.T) {
		rf := newPendingRefund(t)
		if err := rf.MarkFailed("insufficient funds"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rf.Status != StatusFailed {
			t.Errorf("expected FAILED, got %s", rf.Status)
		}
		if rf.ReasonDescription != "insufficient funds" {
			t.Errorf("expected reason description to be set")
		}
	})
	t.Run("from processing", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkProcessing("prov_1")
		if err := rf.MarkFailed("timeout"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rf.Status != StatusFailed {
			t.Errorf("expected FAILED, got %s", rf.Status)
		}
	})
}

func TestMarkFailed_IllegalFromTerminalStates(t *testing.T) {
	t.Run("already completed", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkCompleted("prov_1", time.Now())
		if err := rf.MarkFailed("late failure"); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("expected ErrIllegalTransition, got %v", err)
		}
	})
	t.Run("already failed", func(t *testing.T) {
		rf := newPendingRefund(t)
		_ = rf.MarkFailed("declined")
		if err := rf.MarkFailed("declined again"); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("expected ErrIllegalTransition, got %v", err)
		}
	})
}

func TestMarkProcessing_EmptyProviderRefundIDDoesNotOverwrite(t *testing.T) {
	rf := newPendingRefund(t)
	if err := rf.MarkProcessing(""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rf.ProviderRefundID != "" {
		t.Errorf("expected provider refund id to remain empty")
	}
}
