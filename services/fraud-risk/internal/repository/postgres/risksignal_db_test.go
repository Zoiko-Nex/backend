package postgres

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/risksignal"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
func TestRiskSignalScoredAndUnscoredRoundTrip(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo := NewRiskSignalRepository(pool)
	tenant := uuid.NewString()

	scored, err := risksignal.NewAIRiskSignal("", tenant, "", "SIM_SWAP", 72, `{"a":1}`, "m1", "1.0", 0.8, "why")
	if err != nil {
		t.Fatal(err)
	}
	unscored, err := risksignal.NewUnscoredRiskSignal("", tenant, "", "SIM_SWAP", `{"a":2}`, "AI scoring failed: timeout")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*risksignal.RiskSignal{scored, unscored} {
		if err := repo.Create(ctx, s); err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	var nullScore bool
	if err := pool.QueryRow(ctx, `SELECT signal_score IS NULL FROM fraud.risk_signals WHERE signal_id = $1::uuid`, unscored.ID).Scan(&nullScore); err != nil {
		t.Fatal(err)
	}
	if !nullScore {
		t.Errorf("unscored signal stored with a score; want NULL")
	}

	got, _, err := repo.ListByTenant(ctx, tenant, 10, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	byID := map[string]risksignal.RiskSignal{}
	for _, s := range got {
		byID[s.ID] = s
	}
	if s := byID[scored.ID]; !s.IsScored() || s.SignalScore != 72 {
		t.Errorf("scored round trip: status=%q score=%d", s.ScoringStatus, s.SignalScore)
	}
	if s := byID[unscored.ID]; s.IsScored() || s.ScoringFailureReason != "AI scoring failed: timeout" {
		t.Errorf("unscored round trip: status=%q reason=%q", s.ScoringStatus, s.ScoringFailureReason)
	}

	// The schema itself refuses an unscored row that carries a score.
	_, err = pool.Exec(ctx, `INSERT INTO fraud.risk_signals (tenant_id, signal_source, signal_type, signal_score, raw_signal, scoring_status, scoring_failure_reason)
		VALUES ($1::uuid, 'AI_MODEL', 'X', 0, '{}'::jsonb, 'UNSCORED', 'r')`, tenant)
	if err == nil {
		t.Errorf("expected CHECK violation for UNSCORED row with a score")
	}
}
