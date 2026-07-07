package risksignal

import (
	"context"
	"testing"
)

// NOTE: scorer.go contains only the AIScorer port (interface) plus the
// NoOpScorer fallback implementation — there is no scoring algorithm here.
// The actual weighted risk-scoring algorithm (weights, blending, thresholds)
// lives in AggregateScore in risksignal.go and is covered exhaustively in
// risksignal_test.go. This file exercises the one piece of real behavior
// in scorer.go: NoOpScorer.Score.

func TestNoOpScorer_Score(t *testing.T) {
	n := &NoOpScorer{}
	req := AIScoreRequest{
		TenantID:      "tn_1",
		EventType:     "HIGH_USAGE",
		RawPayload:    map[string]any{"x": 1},
		CorrelationID: "cor_1",
	}

	resp, err := n.Score(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Score != 0 {
		t.Errorf("expected neutral score 0, got %d", resp.Score)
	}
	if resp.Confidence != 1.0 {
		t.Errorf("expected confidence 1.0, got %f", resp.Confidence)
	}
	if resp.ModelID != "noop" {
		t.Errorf("expected model_id 'noop', got %s", resp.ModelID)
	}
	if resp.SignalType != req.EventType {
		t.Errorf("expected signal type to echo event type %s, got %s", req.EventType, resp.SignalType)
	}
}

// AIScorer is satisfied by NoOpScorer at compile time.
var _ AIScorer = (*NoOpScorer)(nil)
