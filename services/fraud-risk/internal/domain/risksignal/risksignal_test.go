package risksignal

import (
	"errors"
	"testing"
)

func validSignal() *RiskSignal {
	return &RiskSignal{
		TenantID:     "tn_1",
		SignalSource: SourceRuleEngine,
		SignalType:   "VELOCITY_ALERT",
		SignalScore:  50,
		RawSignal:    `{"a":1}`,
	}
}

func TestRiskSignal_Validate(t *testing.T) {
	t.Run("valid signal passes", func(t *testing.T) {
		if err := validSignal().Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing tenant ID", func(t *testing.T) {
		rs := validSignal()
		rs.TenantID = ""
		if !errors.Is(rs.Validate(), ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID")
		}
	})

	t.Run("missing signal source", func(t *testing.T) {
		rs := validSignal()
		rs.SignalSource = ""
		if !errors.Is(rs.Validate(), ErrMissingSignalSource) {
			t.Fatalf("expected ErrMissingSignalSource")
		}
	})

	t.Run("invalid signal source", func(t *testing.T) {
		rs := validSignal()
		rs.SignalSource = "NOT_A_SOURCE"
		err := rs.Validate()
		if err == nil || err.Error() != "invalid signal source: NOT_A_SOURCE" {
			t.Fatalf("expected invalid signal source error, got %v", err)
		}
	})

	t.Run("missing signal type", func(t *testing.T) {
		rs := validSignal()
		rs.SignalType = ""
		if !errors.Is(rs.Validate(), ErrMissingSignalType) {
			t.Fatalf("expected ErrMissingSignalType")
		}
	})

	t.Run("signal score above 100", func(t *testing.T) {
		rs := validSignal()
		rs.SignalScore = 101
		if !errors.Is(rs.Validate(), ErrInvalidSignalScore) {
			t.Fatalf("expected ErrInvalidSignalScore")
		}
	})

	t.Run("signal score below 0", func(t *testing.T) {
		rs := validSignal()
		rs.SignalScore = -1
		if !errors.Is(rs.Validate(), ErrInvalidSignalScore) {
			t.Fatalf("expected ErrInvalidSignalScore")
		}
	})

	t.Run("missing raw signal", func(t *testing.T) {
		rs := validSignal()
		rs.RawSignal = ""
		if !errors.Is(rs.Validate(), ErrMissingRawSignal) {
			t.Fatalf("expected ErrMissingRawSignal")
		}
	})

	t.Run("AI model signal missing metadata", func(t *testing.T) {
		rs := validSignal()
		rs.SignalSource = SourceAIModel
		if !errors.Is(rs.Validate(), ErrAIModelMissingMeta) {
			t.Fatalf("expected ErrAIModelMissingMeta")
		}
	})

	t.Run("AI model signal with full metadata passes", func(t *testing.T) {
		rs := validSignal()
		rs.SignalSource = SourceAIModel
		rs.ModelID = "model_1"
		rs.ModelVersion = "1.0.0"
		rs.ModelConfidence = 0.9
		if err := rs.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("AI model signal with zero confidence fails", func(t *testing.T) {
		rs := validSignal()
		rs.SignalSource = SourceAIModel
		rs.ModelID = "model_1"
		rs.ModelVersion = "1.0.0"
		rs.ModelConfidence = 0
		if !errors.Is(rs.Validate(), ErrAIModelMissingMeta) {
			t.Fatalf("expected ErrAIModelMissingMeta when confidence is zero")
		}
	})
}

func TestNewRiskSignal(t *testing.T) {
	t.Run("creates a valid signal", func(t *testing.T) {
		rs, err := NewRiskSignal("sig_1", "tn_1", "case_1", SourceRuleEngine, "VELOCITY_ALERT", 40, `{"a":1}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rs.ID != "sig_1" || rs.FraudCaseID != "case_1" {
			t.Errorf("unexpected identifiers: %+v", rs)
		}
		if rs.DataResidencyRegion != "us-east-1" {
			t.Errorf("expected default residency region, got %s", rs.DataResidencyRegion)
		}
	})

	t.Run("propagates validation error", func(t *testing.T) {
		_, err := NewRiskSignal("sig_1", "", "case_1", SourceRuleEngine, "VELOCITY_ALERT", 40, `{"a":1}`)
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("AI_MODEL source without metadata always fails the guardrail", func(t *testing.T) {
		// This is why AI-sourced signals must go through NewAIRiskSignal instead:
		// NewRiskSignal validates immediately, before any metadata can be attached.
		_, err := NewRiskSignal("sig_1", "tn_1", "case_1", SourceAIModel, "AI_ALERT", 60, `{"a":1}`)
		if !errors.Is(err, ErrAIModelMissingMeta) {
			t.Fatalf("expected ErrAIModelMissingMeta, got %v", err)
		}
	})
}

func TestNewAIRiskSignal(t *testing.T) {
	t.Run("creates a valid AI-sourced signal with metadata attached before validation", func(t *testing.T) {
		rs, err := NewAIRiskSignal("sig_1", "tn_1", "case_1", "PAYMENT_FRAUD_PATTERN", 75, `{"amount":500}`,
			"fraud-scorer-v2", "2.1.0", 0.9, "high velocity pattern")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rs.SignalSource != SourceAIModel {
			t.Errorf("expected source %s, got %s", SourceAIModel, rs.SignalSource)
		}
		if rs.ModelID != "fraud-scorer-v2" || rs.ModelVersion != "2.1.0" || rs.ModelConfidence != 0.9 {
			t.Errorf("expected AI metadata to be set, got %+v", rs)
		}
		if rs.SignalScore != 75 {
			t.Errorf("expected score 75, got %d", rs.SignalScore)
		}
	})

	t.Run("still rejects missing tenant id", func(t *testing.T) {
		_, err := NewAIRiskSignal("sig_1", "", "case_1", "AI_ALERT", 60, `{"a":1}`,
			"model_1", "1.0.0", 0.8, "explanation")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects zero confidence even though metadata fields are attached", func(t *testing.T) {
		_, err := NewAIRiskSignal("sig_1", "tn_1", "case_1", "AI_ALERT", 60, `{"a":1}`,
			"model_1", "1.0.0", 0, "explanation")
		if !errors.Is(err, ErrAIModelMissingMeta) {
			t.Fatalf("expected ErrAIModelMissingMeta for zero confidence, got %v", err)
		}
	})
}

func TestRiskSignal_WithAIMetadata(t *testing.T) {
	rs := &RiskSignal{}
	rs.WithAIMetadata("model_1", "2.0.0", 0.85, "high confidence match")
	if rs.ModelID != "model_1" || rs.ModelVersion != "2.0.0" || rs.ModelConfidence != 0.85 || rs.ModelExplanation != "high confidence match" {
		t.Errorf("expected AI metadata to be set, got %+v", rs)
	}
}

// ─── AggregateScore ─────────────────────────────────────────────────────────
// AggregateScore blends a recency-weighted average (weight = (i+1)/n for the
// i-th signal, 0-indexed) with the max signal score, 40/60 respectively:
//
//	blended = int(avgScore*0.4 + maxScore*0.6)
//
// clamped to [0, 100]. All expected values below were computed by hand
// tracing this exact formula.

func TestAggregateScore(t *testing.T) {
	tests := []struct {
		name    string
		signals []RiskSignal
		want    int
	}{
		{
			name:    "no signals returns zero",
			signals: nil,
			want:    0,
		},
		{
			name:    "single signal returns its own score",
			signals: []RiskSignal{{SignalScore: 30}},
			// n=1: weight=1, avg=30, max=30, blended=30*0.4+30*0.6=30
			want: 30,
		},
		{
			name: "low risk signals stay low",
			signals: []RiskSignal{
				{SignalScore: 5},
				{SignalScore: 10},
			},
			// weights: 0.5, 1.0; totalWeight=1.5
			// weightedSum = 5*0.5 + 10*1.0 = 12.5; avg = int(12.5/1.5) = int(8.33) = 8
			// max = 10; blended = int(8*0.4 + 10*0.6) = int(3.2+6.0) = int(9.2) = 9
			want: 9,
		},
		{
			name: "recent high score dominates",
			signals: []RiskSignal{
				{SignalScore: 20},
				{SignalScore: 80},
			},
			// weights: 0.5, 1.0; totalWeight=1.5
			// weightedSum = 20*0.5 + 80*1.0 = 90; avg = int(90/1.5) = 60
			// max = 80; blended = int(60*0.4 + 80*0.6) = int(24+48) = 72
			want: 72,
		},
		{
			name: "older high score weighted down but max still pulls up",
			signals: []RiskSignal{
				{SignalScore: 80},
				{SignalScore: 20},
			},
			// weights: 0.5, 1.0; totalWeight=1.5
			// weightedSum = 80*0.5 + 20*1.0 = 60; avg = int(60/1.5) = 40
			// max = 80; blended = int(40*0.4 + 80*0.6) = int(16+48) = 64
			want: 64,
		},
		{
			name: "three equal signals return that score",
			signals: []RiskSignal{
				{SignalScore: 50},
				{SignalScore: 50},
				{SignalScore: 50},
			},
			// weights: 1/3, 2/3, 1; totalWeight=2
			// weightedSum = 50*2 = 100; avg = 50; max = 50; blended = 50
			want: 50,
		},
		{
			name: "at-threshold critical score of 90 stays critical",
			signals: []RiskSignal{
				{SignalScore: 90},
				{SignalScore: 90},
			},
			want: 90,
		},
		{
			name: "maximum valid score of 100 blends to 100",
			signals: []RiskSignal{
				{SignalScore: 100},
				{SignalScore: 100},
			},
			want: 100,
		},
		{
			name: "clamps above 100 for out-of-range scores",
			signals: []RiskSignal{
				{SignalScore: 150},
				{SignalScore: 150},
			},
			// weightedSum=150*1.5=225 (n=2,totalWeight=1.5) avg=int(225/1.5)=150
			// max=150; blended = int(150*0.4+150*0.6) = 150 -> clamp to 100
			want: 100,
		},
		{
			name: "clamps below zero when all scores negative",
			signals: []RiskSignal{
				{SignalScore: -50},
			},
			// n=1: weight=1, avg=-50; maxScore starts at 0 and is never
			// overwritten because -50 is not > 0, so max stays 0.
			// blended = int(-50*0.4 + 0*0.6) = int(-20) = -20 -> clamp to 0
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AggregateScore(tt.signals); got != tt.want {
				t.Errorf("AggregateScore(%v) = %d, want %d", tt.signals, got, tt.want)
			}
		})
	}
}
