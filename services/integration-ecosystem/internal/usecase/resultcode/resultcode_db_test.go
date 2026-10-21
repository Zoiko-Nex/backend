package resultcode_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	domrc "zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	resultcodeUC "zoikonex/integration-ecosystem/internal/usecase/resultcode"
)

// A registry change decides what the ledger records for every call, so it must
// leave evidence: one event per real change, none for a no-op, and none at all
// when the import is refused.
func TestImportIsEvidencedInTheSameTransaction(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	ctxBg := context.Background()
	pool, err := pgxpool.New(ctxBg, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tenant := uuid.NewString()
	connector := uuid.NewString()
	if _, err := pool.Exec(ctxBg, `
		INSERT INTO integration.connectors
		    (connector_id, tenant_id, connector_name, connector_type, provider_name,
		     status, auth_type, vault_credential_path, scope_type)
		VALUES ($1, $2, 'evidence test', 'MVNE_PLATFORM', 'nexus', 'DRAFT', 'JWT_PASSWORD_GRANT', 'p', 'PARTNER')`,
		connector, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctxBg, `DELETE FROM integration.outbox WHERE aggregate_id = $1`, connector)
		_, _ = pool.Exec(ctxBg, `DELETE FROM integration.connectors WHERE connector_id = $1`, connector)
	})

	uc := resultcodeUC.NewUsecase(postgres.NewResultCodeRepository(pool),
		postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))
	ctx := context.WithValue(ctxBg, postgres.TenantIDKey, tenant)

	events := func() []map[string]any {
		t.Helper()
		rows, err := pool.Query(ctxBg, `SELECT payload_json FROM integration.outbox
		                                 WHERE aggregate_id = $1 ORDER BY created_at`, connector)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []map[string]any
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			// The outbox stores the canonical envelope; the change is its payload.
			var envelope struct {
				EventName string         `json:"event_name"`
				Payload   map[string]any `json:"payload"`
			}
			_ = json.Unmarshal([]byte(raw), &envelope)
			if envelope.EventName != "integration.connector.result_codes_imported.v1" {
				t.Fatalf("unexpected event name %q", envelope.EventName)
			}
			out = append(out, envelope.Payload)
		}
		return out
	}

	entry := domrc.Entry{Code: "GENS-0013", CodeFamily: "CARRIER", Severity: domrc.SeverityError,
		Class: domrc.ClassBusinessRejection, Message: "Invalid MSISDN", SourceDocument: "GENS table"}
	req := resultcodeUC.ImportRequest{ConnectorID: connector, Actor: "ops@zoiko",
		SourceDocument: "GENS table", SourceVersion: "2026-10-21", Entries: []domrc.Entry{entry}}

	if _, err := uc.Import(ctx, req); err != nil {
		t.Fatal(err)
	}
	got := events()
	if len(got) != 1 || got[0]["actor"] != "ops@zoiko" || got[0]["source_version"] != "2026-10-21" {
		t.Fatalf("expected one evidence event naming the actor and source, got %v", got)
	}

	if _, err := uc.Import(ctx, req); err != nil {
		t.Fatal(err)
	}
	if n := len(events()); n != 1 {
		t.Fatalf("a no-op re-import must not emit an event; have %d", n)
	}

	// The change that matters: someone reclassifies a refusal as a success.
	req.Entries[0].Class = domrc.ClassSuccess
	req.Actor = "someone@zoiko"
	if _, err := uc.Import(ctx, req); err != nil {
		t.Fatal(err)
	}
	got = events()
	if len(got) != 2 || got[1]["actor"] != "someone@zoiko" {
		t.Fatalf("reclassifying a code must be evidenced with who did it: %v", got)
	}

	bad := req
	bad.Entries = []domrc.Entry{entry, {Code: "GENS-0250"}} // second row invalid
	if _, err := uc.Import(ctx, bad); err == nil {
		t.Fatal("an invalid import was accepted")
	}
	if n := len(events()); n != 2 {
		t.Fatalf("a refused import must emit nothing; have %d events", n)
	}
}
