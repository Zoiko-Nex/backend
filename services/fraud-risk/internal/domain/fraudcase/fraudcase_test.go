package fraudcase

import (
	"errors"
	"testing"
	"time"
)

func TestFraudCase_Open(t *testing.T) {
	t.Run("opens a valid case in OPEN state", func(t *testing.T) {
		fc := &FraudCase{}
		event, err := fc.Open("case_1", "tn_1", "brand_1", CaseTypeUsageAbuse, "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fc.Status != StatusOpen {
			t.Errorf("expected status %s, got %s", StatusOpen, fc.Status)
		}
		if fc.Version != 1 {
			t.Errorf("expected version 1, got %d", fc.Version)
		}
		if fc.RiskLevel != RiskLevelMedium {
			t.Errorf("expected risk level %s, got %s", RiskLevelMedium, fc.RiskLevel)
		}
		if fc.Priority != PriorityP3 {
			t.Errorf("expected priority %s, got %s", PriorityP3, fc.Priority)
		}
		if event.EventType != "CaseOpened" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
		if event.NewState != StatusOpen {
			t.Errorf("unexpected event new state %s", event.NewState)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		fc := &FraudCase{}
		_, err := fc.Open("case_1", "", "brand_1", CaseTypeUsageAbuse, "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing case type", func(t *testing.T) {
		fc := &FraudCase{}
		_, err := fc.Open("case_1", "tn_1", "brand_1", "", "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, ErrMissingCaseType) {
			t.Fatalf("expected ErrMissingCaseType, got %v", err)
		}
	})

	t.Run("rejects invalid case type", func(t *testing.T) {
		fc := &FraudCase{}
		_, err := fc.Open("case_1", "tn_1", "brand_1", "NOT_A_TYPE", "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, ErrInvalidCaseType) {
			t.Fatalf("expected ErrInvalidCaseType, got %v", err)
		}
	})

	t.Run("rejects risk score above 100", func(t *testing.T) {
		fc := &FraudCase{}
		_, err := fc.Open("case_1", "tn_1", "brand_1", CaseTypeUsageAbuse, "desc", 101, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
	})

	t.Run("rejects negative risk score", func(t *testing.T) {
		fc := &FraudCase{}
		_, err := fc.Open("case_1", "tn_1", "brand_1", CaseTypeUsageAbuse, "desc", -1, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
	})
}

func TestCalculateRiskLevel(t *testing.T) {
	tests := []struct {
		score int
		want  string
	}{
		{100, RiskLevelCritical},
		{90, RiskLevelCritical},
		{89, RiskLevelHigh},
		{70, RiskLevelHigh},
		{69, RiskLevelMedium},
		{40, RiskLevelMedium},
		{39, RiskLevelLow},
		{15, RiskLevelLow},
		{14, RiskLevelClear},
		{0, RiskLevelClear},
	}
	for _, tt := range tests {
		if got := CalculateRiskLevel(tt.score); got != tt.want {
			t.Errorf("CalculateRiskLevel(%d) = %s, want %s", tt.score, got, tt.want)
		}
	}
}

func TestCalculatePriority(t *testing.T) {
	tests := []struct {
		name      string
		riskLevel string
		caseType  string
		want      string
	}{
		{"critical always P1", RiskLevelCritical, CaseTypeUsageAbuse, PriorityP1},
		{"high payment fraud is P1", RiskLevelHigh, CaseTypePaymentFraud, PriorityP1},
		{"high identity fraud is P1", RiskLevelHigh, CaseTypeIdentityFraud, PriorityP1},
		{"high account takeover is P1", RiskLevelHigh, CaseTypeAccountTakeover, PriorityP1},
		{"high other type is P2", RiskLevelHigh, CaseTypeUsageAbuse, PriorityP2},
		{"medium is P3", RiskLevelMedium, CaseTypeUsageAbuse, PriorityP3},
		{"low is P4", RiskLevelLow, CaseTypeUsageAbuse, PriorityP4},
		{"clear is P4", RiskLevelClear, CaseTypeUsageAbuse, PriorityP4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CalculatePriority(tt.riskLevel, tt.caseType); got != tt.want {
				t.Errorf("CalculatePriority(%s, %s) = %s, want %s", tt.riskLevel, tt.caseType, got, tt.want)
			}
		})
	}
}

func TestFraudCase_Investigate(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{StatusOpen, false},
		{StatusEscalated, false},
		{StatusInvestigating, true},
		{StatusResolved, true},
		{StatusFalsePositive, true},
		{StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			fc := &FraudCase{Status: tt.from}
			event, err := fc.Investigate("agent_1", "user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidCaseState) {
					t.Fatalf("expected ErrInvalidCaseState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fc.Status != StatusInvestigating {
				t.Errorf("expected status %s, got %s", StatusInvestigating, fc.Status)
			}
			if fc.AssignedTo != "agent_1" {
				t.Errorf("expected assigned_to agent_1, got %s", fc.AssignedTo)
			}
			if event.EventType != "CaseInvestigating" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}

	t.Run("rejects on deleted case", func(t *testing.T) {
		now := time.Now().UTC()
		fc := &FraudCase{Status: StatusOpen, DeletedAt: &now}
		_, err := fc.Investigate("agent_1", "user_1")
		if !errors.Is(err, ErrDeletedCase) {
			t.Fatalf("expected ErrDeletedCase, got %v", err)
		}
	})
}

func TestFraudCase_Escalate(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{StatusOpen, false},
		{StatusInvestigating, false},
		{StatusEscalated, true},
		{StatusResolved, true},
		{StatusFalsePositive, true},
		{StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			fc := &FraudCase{Status: tt.from}
			event, err := fc.Escalate("suspicious pattern", "user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidCaseState) {
					t.Fatalf("expected ErrInvalidCaseState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fc.Status != StatusEscalated {
				t.Errorf("expected status %s, got %s", StatusEscalated, fc.Status)
			}
			if event.Reason != "suspicious pattern" {
				t.Errorf("expected reason to be preserved, got %s", event.Reason)
			}
		})
	}
}

func TestFraudCase_Resolve(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{StatusInvestigating, false},
		{StatusEscalated, false},
		{StatusOpen, true},
		{StatusResolved, true},
		{StatusFalsePositive, true},
		{StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			fc := &FraudCase{Status: tt.from}
			event, err := fc.Resolve("notes", "no action", "user_1", nil)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidCaseState) {
					t.Fatalf("expected ErrInvalidCaseState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fc.Status != StatusResolved {
				t.Errorf("expected status %s, got %s", StatusResolved, fc.Status)
			}
			if fc.ResolutionNotes != "notes" {
				t.Errorf("expected resolution notes 'notes', got %s", fc.ResolutionNotes)
			}
			if fc.RecommendedAction != "no action" {
				t.Errorf("expected recommended action 'no action', got %s", fc.RecommendedAction)
			}
			if fc.ResolvedAt == nil {
				t.Errorf("expected ResolvedAt to be set")
			}
			if event.EventType != "CaseResolved" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}
}

func TestFraudCase_MarkFalsePositive(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{StatusOpen, false},
		{StatusInvestigating, false},
		{StatusEscalated, false},
		{StatusResolved, true},
		{StatusFalsePositive, true},
		{StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			fc := &FraudCase{Status: tt.from}
			event, err := fc.MarkFalsePositive("no fraud found", "user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidCaseState) {
					t.Fatalf("expected ErrInvalidCaseState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fc.Status != StatusFalsePositive {
				t.Errorf("expected status %s, got %s", StatusFalsePositive, fc.Status)
			}
			if fc.ResolvedAt == nil {
				t.Errorf("expected ResolvedAt to be set")
			}
			if event.EventType != "CaseMarkedFalsePositive" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}
}

func TestFraudCase_Close(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{StatusOpen, false},
		{StatusResolved, false},
		{StatusFalsePositive, false},
		{StatusInvestigating, true},
		{StatusEscalated, true},
		{StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			fc := &FraudCase{Status: tt.from}
			event, err := fc.Close("user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidCaseState) {
					t.Fatalf("expected ErrInvalidCaseState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fc.Status != StatusClosed {
				t.Errorf("expected status %s, got %s", StatusClosed, fc.Status)
			}
			if event.EventType != "CaseClosed" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}

	t.Run("rejects on deleted case", func(t *testing.T) {
		now := time.Now().UTC()
		fc := &FraudCase{Status: StatusOpen, DeletedAt: &now}
		_, err := fc.Close("user_1")
		if !errors.Is(err, ErrDeletedCase) {
			t.Fatalf("expected ErrDeletedCase, got %v", err)
		}
	})
}

func TestFraudCase_UpdateRiskScore(t *testing.T) {
	t.Run("updates score and recalculates level/priority", func(t *testing.T) {
		fc := &FraudCase{Status: StatusOpen, CaseType: CaseTypeUsageAbuse, RiskScore: 10, RiskLevel: RiskLevelClear}
		event, err := fc.UpdateRiskScore(95, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fc.RiskScore != 95 {
			t.Errorf("expected risk score 95, got %d", fc.RiskScore)
		}
		if fc.RiskLevel != RiskLevelCritical {
			t.Errorf("expected risk level %s, got %s", RiskLevelCritical, fc.RiskLevel)
		}
		if fc.Priority != PriorityP1 {
			t.Errorf("expected priority %s, got %s", PriorityP1, fc.Priority)
		}
		if event.EventType != "CaseRiskScoreUpdated" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects score above 100", func(t *testing.T) {
		fc := &FraudCase{Status: StatusOpen}
		_, err := fc.UpdateRiskScore(101, "user_1")
		if !errors.Is(err, ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
	})

	t.Run("rejects negative score", func(t *testing.T) {
		fc := &FraudCase{Status: StatusOpen}
		_, err := fc.UpdateRiskScore(-5, "user_1")
		if !errors.Is(err, ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
	})

	t.Run("rejects update on a closed case", func(t *testing.T) {
		fc := &FraudCase{Status: StatusClosed}
		_, err := fc.UpdateRiskScore(50, "user_1")
		if !errors.Is(err, ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
	})

	t.Run("rejects update on a resolved case", func(t *testing.T) {
		fc := &FraudCase{Status: StatusResolved, RiskScore: 40}
		_, err := fc.UpdateRiskScore(90, "user_1")
		if !errors.Is(err, ErrResolvedCaseReadOnly) {
			t.Fatalf("expected ErrResolvedCaseReadOnly, got %v", err)
		}
		if fc.RiskScore != 40 {
			t.Errorf("expected no mutation on rejected update, got risk score %d", fc.RiskScore)
		}
	})

	t.Run("rejects update on a false-positive case", func(t *testing.T) {
		fc := &FraudCase{Status: StatusFalsePositive, RiskScore: 10}
		_, err := fc.UpdateRiskScore(90, "user_1")
		if !errors.Is(err, ErrResolvedCaseReadOnly) {
			t.Fatalf("expected ErrResolvedCaseReadOnly, got %v", err)
		}
		if fc.RiskScore != 10 {
			t.Errorf("expected no mutation on rejected update, got risk score %d", fc.RiskScore)
		}
	})

	t.Run("rejects on deleted case", func(t *testing.T) {
		now := time.Now().UTC()
		fc := &FraudCase{Status: StatusOpen, DeletedAt: &now}
		_, err := fc.UpdateRiskScore(50, "user_1")
		if !errors.Is(err, ErrDeletedCase) {
			t.Fatalf("expected ErrDeletedCase, got %v", err)
		}
	})
}

func TestFraudCase_Validate(t *testing.T) {
	t.Run("valid case passes", func(t *testing.T) {
		fc := &FraudCase{TenantID: "tn_1", CaseType: CaseTypeUsageAbuse, RiskScore: 50}
		if err := fc.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing tenant ID", func(t *testing.T) {
		fc := &FraudCase{CaseType: CaseTypeUsageAbuse, RiskScore: 50}
		if !errors.Is(fc.Validate(), ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID")
		}
	})

	t.Run("missing case type", func(t *testing.T) {
		fc := &FraudCase{TenantID: "tn_1", RiskScore: 50}
		if !errors.Is(fc.Validate(), ErrMissingCaseType) {
			t.Fatalf("expected ErrMissingCaseType")
		}
	})

	t.Run("invalid case type", func(t *testing.T) {
		fc := &FraudCase{TenantID: "tn_1", CaseType: "BOGUS", RiskScore: 50}
		if !errors.Is(fc.Validate(), ErrInvalidCaseType) {
			t.Fatalf("expected ErrInvalidCaseType")
		}
	})

	t.Run("invalid risk score", func(t *testing.T) {
		fc := &FraudCase{TenantID: "tn_1", CaseType: CaseTypeUsageAbuse, RiskScore: 200}
		if !errors.Is(fc.Validate(), ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore")
		}
	})
}

func TestSIMSwapFraudNeedsAChannelAndAFinding(t *testing.T) {
	fc := &FraudCase{}
	if _, err := fc.Open("c", "tn_1", "b", CaseTypeSIMSwapFraud, "d", 50, "", "", "", ""); err != ErrReportChannelNeeded {
		t.Fatalf("no channel: %v", err)
	}
	if _, err := (&FraudCase{}).Open("c", "tn_1", "b", CaseTypeUsageAbuse, "d", 50, "", "", "", "EMAIL"); err != ErrInvalidReportChannel {
		t.Fatalf("bad channel: %v", err)
	}
	if _, err := fc.Open("c", "tn_1", "b", CaseTypeSIMSwapFraud, "d", 50, "", "", "", ReportChannelCustomer); err != nil {
		t.Fatal(err)
	}
	if _, err := fc.Investigate("agent", "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := fc.Resolve("notes", "", "agent", nil); err != ErrConfirmationNeeded {
		t.Fatalf("resolve without a finding: %v", err)
	}
	yes := true
	if _, err := fc.Resolve("notes", "", "agent", &yes); err != nil || fc.FraudConfirmed == nil || !*fc.FraudConfirmed {
		t.Fatalf("resolve: %v %+v", err, fc.FraudConfirmed)
	}
	yes = false // the stored finding is a copy
	if !*fc.FraudConfirmed {
		t.Fatal("finding aliased the caller's variable")
	}
}

func TestFalsePositiveRecordsNotFraud(t *testing.T) {
	fc := &FraudCase{}
	if _, err := fc.Open("c", "tn_1", "b", CaseTypeSIMSwapFraud, "d", 50, "", "", "", ReportChannelAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := fc.MarkFalsePositive("not fraud", "agent"); err != nil || fc.FraudConfirmed == nil || *fc.FraudConfirmed {
		t.Fatalf("%v %+v", err, fc.FraudConfirmed)
	}
}

func TestOtherCaseTypesNeedNoChannelOrFinding(t *testing.T) {
	fc := &FraudCase{}
	if _, err := fc.Open("c", "tn_1", "b", CaseTypeUsageAbuse, "d", 50, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	_, _ = fc.Investigate("a", "a")
	if _, err := fc.Resolve("n", "", "a", nil); err != nil || fc.FraudConfirmed != nil {
		t.Fatalf("%v %+v", err, fc.FraudConfirmed)
	}
}
