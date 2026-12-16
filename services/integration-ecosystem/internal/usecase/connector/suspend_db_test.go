package connector_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	uc "zoikonex/integration-ecosystem/internal/usecase/connector"
)

// Suspend, resume and the time limit survive the round trip through the
// database. Needs INTEGRATION_TEST_DSN migrated to at least 000034.
func TestSuspendResumeAndTimeoutAreStored(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	tenant, id := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO integration.connectors
		    (connector_id, tenant_id, connector_name, connector_type, provider_name, status, auth_type, vault_credential_path)
		VALUES ($1, $2, 'suspend test', 'MVNE_PLATFORM', 'nexus', 'SANDBOX', 'JWT_PASSWORD_GRANT', 'test/path')`, id, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.outbox WHERE aggregate_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.connectors WHERE connector_id = $1`, id)
	})

	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	u := uc.NewConnectorUsecase(postgres.NewConnectorRepository(pool), postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))

	if err := u.SuspendConnector(ctx, id, "test"); err != nil {
		t.Fatal(err)
	}
	if c, err := u.GetConnector(ctx, id); err != nil || c.Status != dom.StatusSuspended || c.SuspendedFrom != dom.StatusSandbox {
		t.Fatalf("stored %+v, err %v", c, err)
	}
	if err := u.ActivateConnector(ctx, id); !errors.Is(err, dom.ErrResumeFirst) {
		t.Fatalf("activation skipped certification: %v", err)
	}
	if status, err := u.ResumeConnector(ctx, id); err != nil || status != dom.StatusSandbox {
		t.Fatalf("resumed to %q, err %v", status, err)
	}
	if _, err := u.SetTimeout(ctx, id, 30000, "tester"); err != nil {
		t.Fatal(err)
	}
	if c, err := u.GetConnector(ctx, id); err != nil || c.TimeoutMs != 30000 || c.SuspendedFrom != "" || c.Status != dom.StatusSandbox {
		t.Fatalf("stored %+v, err %v", c, err)
	}
	other := context.WithValue(context.Background(), postgres.TenantIDKey, uuid.NewString())
	if _, err := u.ResumeConnector(other, id); !errors.Is(err, uc.ErrConnectorNotFound) {
		t.Fatalf("another tenant reached the connector: %v", err)
	}
}
