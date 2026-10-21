package guardrail_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	guardrailUC "zoikonex/integration-ecosystem/internal/usecase/guardrail"
)

// Registering a UAT SIM is evidenced, and the MSISDN itself is written nowhere —
// not to the registry, not to the event.
func TestTestSubscriberIsEvidencedWithoutTheNumber(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	bg := context.Background()
	pool, err := pgxpool.New(bg, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tenant, connector := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(bg, `
		INSERT INTO integration.connectors
		    (connector_id, tenant_id, connector_name, connector_type, provider_name,
		     status, auth_type, vault_credential_path, scope_type)
		VALUES ($1, $2, 'uat test', 'MVNE_PLATFORM', 'nexus', 'DRAFT', 'JWT_PASSWORD_GRANT', 'p', 'PARTNER')`,
		connector, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(bg, `DELETE FROM integration.outbox WHERE aggregate_id = $1`, connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.connectors WHERE connector_id = $1`, connector)
	})

	repo := postgres.NewGuardrailRepository(pool)
	hasher, _ := domgr.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	uc := guardrailUC.NewUsecase(repo.TestSubscribers(), repo.RatePolicies(), repo.BrandAuthorizations(),
		hasher, postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))
	ctx := context.WithValue(bg, postgres.TenantIDKey, tenant)

	const msisdn = "2065550142"
	sub, err := uc.AddTestSubscriber(ctx, connector, "ops@zoiko", "UAT SIM 7",
		domgr.SubscriberRef{Type: domgr.IdentifierMSISDN, Value: msisdn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Last4 != "0142" {
		t.Fatalf("last4 = %q", sub.Last4)
	}

	var event string
	if err := pool.QueryRow(bg, `SELECT payload_json FROM integration.outbox WHERE aggregate_id = $1`, connector).Scan(&event); err != nil {
		t.Fatalf("no evidence event: %v", err)
	}
	if !strings.Contains(event, "test_subscriber_added") || !strings.Contains(event, "ops@zoiko") {
		t.Fatalf("event does not say what happened or who did it: %s", event)
	}

	var stored string
	_ = pool.QueryRow(bg, `SELECT row_to_json(s)::text FROM integration.connector_test_subscribers s WHERE connector_id = $1`, connector).Scan(&stored)
	for name, text := range map[string]string{"event": event, "registry row": stored} {
		if strings.Contains(text, msisdn) {
			t.Fatalf("the MSISDN was written to the %s: %s", name, text)
		}
	}
}
