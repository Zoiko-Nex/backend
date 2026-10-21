package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// testPool connects to a real, migrated database when INTEGRATION_TEST_DSN is
// set, and skips otherwise. Repository behaviour that lives in SQL — upserts,
// unique indexes, tenant predicates — cannot be tested against a mock.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func tenantCtx(tenantID string) context.Context {
	return context.WithValue(context.Background(), TenantIDKey, tenantID)
}

func createTestConnector(t *testing.T, pool *pgxpool.Pool, tenantID string) string {
	t.Helper()
	id := uuid.NewString()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO integration.connectors
		    (connector_id, tenant_id, connector_name, connector_type, provider_name,
		     status, auth_type, vault_credential_path, scope_type)
		VALUES ($1, $2, 'result-code test', 'MVNE_PLATFORM', 'nexus',
		        'DRAFT', 'JWT_PASSWORD_GRANT', 'test/path', 'PARTNER')`, id, tenantID)
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.connectors WHERE connector_id = $1`, id)
	})
	return id
}

func gens(code, message string, class resultcode.Class, severity resultcode.Severity) resultcode.Entry {
	return resultcode.Entry{Code: code, CodeFamily: "CARRIER", Severity: severity, Class: class,
		Message: message, SourceDocument: "MVNOC GENS table (test)"}
}

func TestResultCodeImportIsIdempotentAndVersioned(t *testing.T) {
	pool := testPool(t)
	repo := NewResultCodeRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	doc := []resultcode.Entry{
		gens("GENS-0013", "Invalid MSISDN", resultcode.ClassBusinessRejection, resultcode.SeverityError),
		gens("GENS-0322", "Product cannot be added", resultcode.ClassBusinessRejection, resultcode.SeverityError),
		func() resultcode.Entry {
			e := gens("GENS-0322", "SLO is auto added", resultcode.ClassSuccess, resultcode.SeverityWarning)
			e.MessageMatch = "is auto added"
			return e
		}(),
	}

	res, err := repo.Import(ctx, connector, "ops@zoiko", doc)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if res.Created != 3 || res.Updated != 0 || res.Unchanged != 0 {
		t.Fatalf("first import = %+v, want 3 created", res)
	}

	res, err = repo.Import(ctx, connector, "ops@zoiko", doc)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if res.Unchanged != 3 {
		t.Fatalf("re-importing the same document must change nothing, got %+v", res)
	}

	doc[0].ActionToFix = "Verify the MSISDN and resubmit"
	res, err = repo.Import(ctx, connector, "ops2@zoiko", doc)
	if err != nil {
		t.Fatalf("corrected import: %v", err)
	}
	if res.Updated != 1 || res.Unchanged != 2 {
		t.Fatalf("corrected import = %+v, want 1 updated", res)
	}

	rows, err := repo.ForCode(ctx, connector, "GENS-0013")
	if err != nil || len(rows) != 1 {
		t.Fatalf("ForCode = %v, %v", rows, err)
	}
	if rows[0].Version != 2 || rows[0].UpdatedBy != "ops2@zoiko" || rows[0].CreatedBy != "ops@zoiko" {
		t.Fatalf("version/audit not maintained: %+v", rows[0])
	}

	both, err := repo.ForCode(ctx, connector, "GENS-0322")
	if err != nil || len(both) != 2 {
		t.Fatalf("GENS-0322 should have its default and its message-specific row, got %d", len(both))
	}
	if picked := resultcode.Select(both, "SLO is auto added for WFC"); picked == nil || picked.Severity != resultcode.SeverityWarning {
		t.Fatalf("message match did not select the warning row: %+v", picked)
	}
}

func TestResultCodeImportIsTenantScoped(t *testing.T) {
	pool := testPool(t)
	repo := NewResultCodeRepository(pool)
	owner := uuid.NewString()
	connector := createTestConnector(t, pool, owner)

	doc := []resultcode.Entry{gens("GENS-0013", "Invalid MSISDN", resultcode.ClassBusinessRejection, resultcode.SeverityError)}
	if _, err := repo.Import(tenantCtx(owner), connector, "ops", doc); err != nil {
		t.Fatalf("owner import: %v", err)
	}

	other := tenantCtx(uuid.NewString())
	if _, err := repo.Import(other, connector, "intruder", doc); !errors.Is(err, resultcode.ErrConnectorUnknown) {
		t.Fatalf("another tenant must not be able to write this connector's registry, got %v", err)
	}
	rows, err := repo.List(other, connector)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("another tenant read %d rows of this connector's registry", len(rows))
	}
}

func TestResultCodeImportIsAtomic(t *testing.T) {
	pool := testPool(t)
	repo := NewResultCodeRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	bad := []resultcode.Entry{
		gens("GENS-0013", "Invalid MSISDN", resultcode.ClassBusinessRejection, resultcode.SeverityError),
		gens("GENS-0250", "", resultcode.ClassNotFound, resultcode.SeverityError), // no message
	}
	if _, err := repo.Import(ctx, connector, "ops", bad); !errors.Is(err, resultcode.ErrIncomplete) {
		t.Fatalf("got %v, want ErrIncomplete", err)
	}
	rows, _ := repo.List(ctx, connector)
	if len(rows) != 0 {
		t.Fatalf("a rejected import must write nothing, found %d rows", len(rows))
	}
}

// The shipped reference file must import cleanly into the real schema: column
// lengths and constraints are only enforced here.
func TestReferenceResultCodesImport(t *testing.T) {
	pool := testPool(t)
	repo := NewResultCodeRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)

	raw, err := os.ReadFile("../../../reference-data/nexus/result-codes.json")
	if err != nil {
		t.Fatalf("read reference data: %v", err)
	}
	var doc struct {
		ResultCodes []resultcode.Entry `json:"result_codes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	res, err := repo.Import(ctx, connector, "ops@zoiko", doc.ResultCodes)
	if err != nil {
		t.Fatalf("reference file refused by the database: %v", err)
	}
	if res.Created != len(doc.ResultCodes) {
		t.Fatalf("imported %+v of %d rows", res, len(doc.ResultCodes))
	}
	again, err := repo.Import(ctx, connector, "ops@zoiko", doc.ResultCodes)
	if err != nil || again.Unchanged != len(doc.ResultCodes) {
		t.Fatalf("re-importing the reference file must be a no-op: %+v, %v", again, err)
	}
}
