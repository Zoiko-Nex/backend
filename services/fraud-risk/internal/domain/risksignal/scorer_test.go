package risksignal

import (
	"context"
	"errors"
	"testing"
)

func TestUnconfiguredScorerNeverScores(t *testing.T) {
	resp, err := UnconfiguredScorer{}.Score(context.Background(), AIScoreRequest{TenantID: "tn_1", EventType: "HIGH_USAGE"})
	if !errors.Is(err, ErrScorerNotConfigured) {
		t.Fatalf("expected ErrScorerNotConfigured, got %v", err)
	}
	if resp != nil {
		t.Fatalf("expected no response, got %+v", resp)
	}
}

func TestUnscoredSignal(t *testing.T) {
	rs, err := NewUnscoredRiskSignal("", "tn_1", "", "SIM_SWAP", `{"a":1}`, "AI scoring failed: timeout")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rs.IsScored() || rs.ScoringStatus != ScoringStatusUnscored {
		t.Fatalf("expected UNSCORED, got %q", rs.ScoringStatus)
	}
	if rs.ModelID != "" || rs.ModelConfidence != 0 {
		t.Errorf("unscored signal must carry no model verdict, got model=%q confidence=%v", rs.ModelID, rs.ModelConfidence)
	}
	if _, err := NewUnscoredRiskSignal("", "tn_1", "", "SIM_SWAP", `{}`, ""); !errors.Is(err, ErrMissingFailureReason) {
		t.Errorf("expected ErrMissingFailureReason without a reason, got %v", err)
	}
}

func TestAggregateScoreIgnoresUnscoredSignals(t *testing.T) {
	scored := []RiskSignal{{SignalScore: 90}}
	withUnscored := []RiskSignal{
		{SignalScore: 90},
		{ScoringStatus: ScoringStatusUnscored},
		{ScoringStatus: ScoringStatusUnscored},
	}
	if a, b := AggregateScore(scored), AggregateScore(withUnscored); a != b {
		t.Fatalf("unscored signals changed the aggregate: %d vs %d", a, b)
	}
	if got := AggregateScore([]RiskSignal{{ScoringStatus: ScoringStatusUnscored}}); got != 0 {
		t.Errorf("only-unscored aggregate = %d, want 0 (no evidence)", got)
	}
}

var _ AIScorer = UnconfiguredScorer{}
