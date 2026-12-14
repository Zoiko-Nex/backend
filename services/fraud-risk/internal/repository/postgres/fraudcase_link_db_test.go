package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
func TestFindOpenCaseForSubject(t *testing.T) {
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
	repo := NewFraudCaseRepository(pool)
	tenant, sub, acct := uuid.NewString(), uuid.NewString(), uuid.NewString()
	now := time.Now().UTC()

	mk := func(status, subscriberID, accountID string, detected time.Time) string {
		fc := &fraudcase.FraudCase{
			ID: uuid.NewString(), TenantID: tenant, BrandID: uuid.NewString(),
			DataResidencyRegion: "us-east-1", SubscriberID: subscriberID, AccountID: accountID,
			CaseType: "SIM_SWAP_FRAUD", Status: status, RiskScore: 50, RiskLevel: "MEDIUM", Priority: "P2",
			Version: 1, DetectedAt: detected, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.Create(ctx, fc); err != nil {
			t.Fatalf("create case: %v", err)
		}
		return fc.ID
	}
	mk(fraudcase.StatusClosed, sub, "", now)
	byAccount := mk(fraudcase.StatusOpen, "", acct, now)
	bySubscriber := mk(fraudcase.StatusInvestigating, sub, "", now.Add(-time.Hour))

	for name, tc := range map[string]struct {
		subject fraudcase.CaseSubject
		want    string
	}{
		"subscriber wins over account": {fraudcase.CaseSubject{SubscriberID: sub, AccountID: acct}, bySubscriber},
		"account only":                 {fraudcase.CaseSubject{AccountID: acct}, byAccount},
		"no match":                     {fraudcase.CaseSubject{CustomerID: uuid.NewString()}, ""},
		"empty subject":                {fraudcase.CaseSubject{}, ""},
	} {
		got, err := repo.FindOpenCaseForSubject(ctx, tenant, tc.subject)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	if got, _ := repo.FindOpenCaseForSubject(ctx, uuid.NewString(), fraudcase.CaseSubject{SubscriberID: sub}); got != "" {
		t.Errorf("other tenant must not match, got %q", got)
	}
}
