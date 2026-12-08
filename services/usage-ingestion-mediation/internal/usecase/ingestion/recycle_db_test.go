package ingestion_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/rawrecord"
	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
	pg "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
	"zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
func newDBUsecase(t *testing.T) (ingestion.Usecase, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	uc := ingestion.New(
		pg.NewRawRecordRepository(pool), pg.NewNormalisedRepository(pool),
		pg.NewSuspenseRepository(pool), pg.NewOutboxRepository(pool), pg.NewTxManager(pool),
	)
	return uc, pool
}

// ingestSuspended ingests a data CDR with no account_id so it lands in suspense.
func ingestSuspended(t *testing.T, uc ingestion.Usecase, tenantID string) *ingestion.IngestResult {
	t.Helper()
	res, err := uc.Ingest(context.Background(), ingestion.IngestRequest{
		TenantID: tenantID, SourceType: rawrecord.SourceData, SourceSystem: "test-mno",
		ExternalRecordID: uuid.NewString(),
		SubscriberID:     uuid.NewString(), CustomerID: uuid.NewString(),
		UsageStartAt: time.Now().Add(-time.Hour),
		Quantity:     2048.5, QuantityUnit: "BYTES",
		RawPayload: json.RawMessage(`{"bytes":2048.5}`),
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if res.Status != rawrecord.StatusSuspended || res.SuspenseID == "" {
		t.Fatalf("expected SUSPENDED with suspense id, got %+v", res)
	}
	return res
}

func TestRecycleUsesStoredInputsAndCorrections(t *testing.T) {
	uc, pool := newDBUsecase(t)
	ctx := context.Background()
	tenantID := uuid.NewString()
	res := ingestSuspended(t, uc, tenantID)

	// Same data again: must be refused and leave the entry open.
	_, err := uc.Recycle(ctx, tenantID, res.SuspenseID, ingestion.RecycleRequest{Notes: "retry", CorrectedBy: "ops-1"})
	if !errors.Is(err, ingestion.ErrRecycleStillInvalid) {
		t.Fatalf("expected ErrRecycleStillInvalid, got %v", err)
	}
	entry, _ := pg.NewSuspenseRepository(pool).GetByID(ctx, tenantID, res.SuspenseID)
	if entry.Status != suspense.StatusOpen {
		t.Fatalf("suspense status = %s after failed recycle, want OPEN", entry.Status)
	}

	accountID := uuid.NewString()
	out, err := uc.Recycle(ctx, tenantID, res.SuspenseID, ingestion.RecycleRequest{
		AccountID: accountID, Notes: "account resolved from MNO roster", CorrectedBy: "ops-1",
	})
	if err != nil {
		t.Fatalf("recycle: %v", err)
	}
	norm, err := pg.NewNormalisedRepository(pool).GetByID(ctx, tenantID, out.NormalisedID)
	if err != nil || norm == nil {
		t.Fatalf("load normalised: %v", err)
	}
	if norm.Quantity != 2048.5 || norm.QuantityUnit != "BYTES" {
		t.Errorf("normalised quantity = %v %s, want 2048.5 BYTES (as received)", norm.Quantity, norm.QuantityUnit)
	}
	if norm.AccountID != accountID {
		t.Errorf("normalised account = %s, want corrected %s", norm.AccountID, accountID)
	}
	raw, _ := pg.NewRawRecordRepository(pool).GetByID(ctx, tenantID, res.RawRecordID)
	if raw.Status != rawrecord.StatusRecycled || raw.AccountID != "" {
		t.Errorf("raw status=%s account=%q; want RECYCLED and the original (empty) account kept", raw.Status, raw.AccountID)
	}
	entry, _ = pg.NewSuspenseRepository(pool).GetByID(ctx, tenantID, res.SuspenseID)
	if entry.Status != suspense.StatusRecycled || !strings.Contains(entry.ResolutionNotes, "ops-1") || !strings.Contains(entry.ResolutionNotes, accountID) {
		t.Errorf("suspense = %s %q; want RECYCLED with the correction recorded", entry.Status, entry.ResolutionNotes)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage.outbox WHERE aggregate_id = $1::uuid`, out.NormalisedID).Scan(&events); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if events != 1 {
		t.Errorf("outbox events for recycled record = %d, want 1", events)
	}
}

func TestRecycleRefusesRecordWithoutStoredQuantity(t *testing.T) {
	uc, pool := newDBUsecase(t)
	ctx := context.Background()
	tenantID := uuid.NewString()
	res := ingestSuspended(t, uc, tenantID)
	if _, err := pool.Exec(ctx, `UPDATE usage.raw_records SET quantity = NULL WHERE raw_record_id = $1::uuid`, res.RawRecordID); err != nil {
		t.Fatal(err)
	}
	_, err := uc.Recycle(ctx, tenantID, res.SuspenseID, ingestion.RecycleRequest{
		AccountID: uuid.NewString(), Notes: "fix", CorrectedBy: "ops-1",
	})
	if !errors.Is(err, ingestion.ErrRecycleInputsMissing) {
		t.Fatalf("expected ErrRecycleInputsMissing, got %v", err)
	}
}

func TestRecycleRequiresNotes(t *testing.T) {
	uc, _ := newDBUsecase(t)
	_, err := uc.Recycle(context.Background(), uuid.NewString(), uuid.NewString(), ingestion.RecycleRequest{CorrectedBy: "ops-1"})
	if !errors.Is(err, ingestion.ErrRecycleNotesRequired) {
		t.Fatalf("expected ErrRecycleNotesRequired, got %v", err)
	}
}
