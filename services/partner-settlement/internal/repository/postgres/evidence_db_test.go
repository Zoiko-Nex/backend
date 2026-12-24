package postgres

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Needs INTEGRATION_TEST_DSN pointing at a database migrated to the latest
// migration; skips without it. Postgres checks the table and columns even when
// no row matches, so "not found" here proves the statement is valid and any
// other error is a schema mismatch.
func TestEvidenceIDStatementsMatchTheSchema(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	repo := NewEvidenceIDRepository(pool)
	for aggregate := range evidenceTables {
		err := repo.SetEvidenceID(context.Background(), aggregate, uuid.NewString(), uuid.NewString(), uuid.NewString())
		if err == nil || !strings.HasSuffix(err.Error(), "not found") {
			t.Errorf("%s: %v, want not found", aggregate, err)
		}
	}
}
