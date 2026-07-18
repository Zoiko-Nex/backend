package leakage

import (
	"errors"
	"testing"
)

func amt(v int64) *int64 { return &v }

func validOpen() *LeakageCase {
	return &LeakageCase{}
}

func TestLeakageCase_Open(t *testing.T) {
	t.Run("opens a valid case in OPEN state", func(t *testing.T) {
		lc := validOpen()
		event, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", LeakageTypeUnratedUsage, SeverityHigh, "usage without rating", amt(500000), "USD", "usage", "usg_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if lc.Status != StatusOpen {
			t.Errorf("expected status %s, got %s", StatusOpen, lc.Status)
		}
		if lc.Version != 1 {
			t.Errorf("expected version 1, got %d", lc.Version)
		}
		if event.EventType != "LeakageCaseOpened" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
		if event.NewState != StatusOpen {
			t.Errorf("expected event new state %s, got %s", StatusOpen, event.NewState)
		}
		if lc.DataResidencyRegion == "" {
			t.Errorf("expected data residency region to be set")
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "", "brand_1", "run_1", LeakageTypeUnratedUsage, SeverityHigh, "desc", nil, "", "", "", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing run ID", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "", LeakageTypeUnratedUsage, SeverityHigh, "desc", nil, "", "", "", "user_1")
		if !errors.Is(err, ErrMissingRunID) {
			t.Fatalf("expected ErrMissingRunID, got %v", err)
		}
	})

	t.Run("rejects invalid leakage type", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", "NOT_A_TYPE", SeverityHigh, "desc", nil, "", "", "", "user_1")
		if !errors.Is(err, ErrInvalidLeakageType) {
			t.Fatalf("expected ErrInvalidLeakageType, got %v", err)
		}
	})

	t.Run("rejects invalid severity", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", LeakageTypeUnratedUsage, "NOT_A_SEVERITY", "desc", nil, "", "", "", "user_1")
		if !errors.Is(err, ErrInvalidSeverity) {
			t.Fatalf("expected ErrInvalidSeverity, got %v", err)
		}
	})

	t.Run("rejects missing description", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", LeakageTypeUnratedUsage, SeverityHigh, "", nil, "", "", "", "user_1")
		if !errors.Is(err, ErrMissingDescription) {
			t.Fatalf("expected ErrMissingDescription, got %v", err)
		}
	})

	t.Run("rejects negative leakage amount", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", LeakageTypeUnratedUsage, SeverityHigh, "desc", amt(-1), "USD", "", "", "user_1")
		if !errors.Is(err, ErrNegativeAmount) {
			t.Fatalf("expected ErrNegativeAmount, got %v", err)
		}
	})

	t.Run("allows nil leakage amount (count-only discrepancy)", func(t *testing.T) {
		lc := validOpen()
		_, err := lc.Open("case_1", "tn_1", "brand_1", "run_1", LeakageTypeUnratedUsage, SeverityHigh, "desc", nil, "", "", "", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestLeakageCase_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		deleted bool
		action  func(lc *LeakageCase) (*CaseEvent, error)
		wantTo  string
		wantErr error
	}{
		{"investigate from open", StatusOpen, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Investigate("analyst_1", "u") }, StatusUnderInvestigation, nil},
		{"investigate from resolved fails (terminal)", StatusResolved, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Investigate("analyst_1", "u") }, "", ErrInvalidCaseState},
		{"resolve from open", StatusOpen, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Resolve("fixed", "u") }, StatusResolved, nil},
		{"resolve from under investigation", StatusUnderInvestigation, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Resolve("fixed", "u") }, StatusResolved, nil},
		{"resolve from written off fails (terminal)", StatusWrittenOff, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Resolve("fixed", "u") }, "", ErrInvalidCaseState},
		{"write off from open", StatusOpen, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.WriteOff("accepted", "u") }, StatusWrittenOff, nil},
		{"write off from false positive fails (terminal)", StatusFalsePositive, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.WriteOff("accepted", "u") }, "", ErrInvalidCaseState},
		{"mark false positive from under investigation", StatusUnderInvestigation, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.MarkFalsePositive("artefact", "u") }, StatusFalsePositive, nil},
		{"mark false positive from open", StatusOpen, false, func(lc *LeakageCase) (*CaseEvent, error) { return lc.MarkFalsePositive("artefact", "u") }, StatusFalsePositive, nil},
		{"investigate on deleted case fails", StatusOpen, true, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Investigate("analyst_1", "u") }, "", ErrDeletedCase},
		{"resolve on deleted case fails", StatusOpen, true, func(lc *LeakageCase) (*CaseEvent, error) { return lc.Resolve("fixed", "u") }, "", ErrDeletedCase},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := &LeakageCase{Status: tt.from, Version: 1}
			if tt.deleted {
				now := lc.CreatedAt
				lc.DeletedAt = &now
			}
			event, err := tt.action(lc)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if lc.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, lc.Status)
			}
			if event == nil {
				t.Fatalf("expected non-nil event")
			}
			if event.PreviousState != tt.from {
				t.Errorf("expected previous state %s, got %s", tt.from, event.PreviousState)
			}
			if event.NewState != tt.wantTo {
				t.Errorf("expected new state %s, got %s", tt.wantTo, event.NewState)
			}
		})
	}

	t.Run("resolve sets ResolvedAt", func(t *testing.T) {
		lc := &LeakageCase{Status: StatusOpen, Version: 1}
		if _, err := lc.Resolve("fixed", "u"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if lc.ResolvedAt == nil {
			t.Errorf("expected ResolvedAt to be set")
		}
		if lc.ResolutionNotes != "fixed" {
			t.Errorf("expected resolution notes to be set")
		}
	})
}

func TestDeriveSeverity(t *testing.T) {
	tests := []struct {
		name   string
		amount *int64
		want   string
	}{
		{"nil amount is low", nil, SeverityLow},
		{"zero is low", amt(0), SeverityLow},
		{"just under medium threshold is low", amt(99999), SeverityLow},
		{"medium threshold boundary", amt(100000), SeverityMedium},
		{"just under high threshold is medium", amt(999999), SeverityMedium},
		{"high threshold boundary", amt(1000000), SeverityHigh},
		{"just under critical threshold is high", amt(9999999), SeverityHigh},
		{"critical threshold boundary", amt(10000000), SeverityCritical},
		{"well above critical is critical", amt(999999999), SeverityCritical},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DeriveSeverity(tt.amount)
			if got != tt.want {
				t.Errorf("DeriveSeverity(%v) = %s, want %s", tt.amount, got, tt.want)
			}
		})
	}
}

// TestMoneyRepresentation asserts that leakage amounts are represented as
// integer minor units with a companion ISO 4217 currency code, never float,
// per ZN-ADR-011 / CLAUDE.md Money Standard.
func TestMoneyRepresentation(t *testing.T) {
	lc := &LeakageCase{}
	var _ *int64 = lc.LeakageAmountMinorUnits // compile-time assertion of type
	var _ string = lc.CurrencyCode
}
