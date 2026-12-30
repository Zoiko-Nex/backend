package postgres_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/identity-tenancy/internal/domain/piivault"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	"zoikonex/identity-tenancy/internal/repository/transit"
	"zoikonex/identity-tenancy/internal/testsupport/faketransit"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
	piiUC "zoikonex/identity-tenancy/internal/usecase/piivault"
)

// The vault against PostgreSQL. Needs INTEGRATION_TEST_DSN, a database at the
// newest identity-tenancy migration, and skips without it.
type vaultHarness struct {
	*piiUC.Usecase
	pool   *pgxpool.Pool
	keys   *faketransit.Server
	tenant string
	ctx    context.Context
}

func newVault(t *testing.T) *vaultHarness {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	keys := faketransit.New(t)
	outbox := postgres.NewOutboxRepository(pool)
	h := &vaultHarness{pool: pool, keys: keys, tenant: uuid.NewString()}
	h.ctx = context.WithValue(context.Background(), postgres.TenantIDKey, h.tenant)
	h.Usecase = piiUC.New(postgres.NewPIIVaultRepository(pool), transit.New(keys.URL, faketransit.Token, nil), outbox,
		auditUC.NewAuditUsecase(postgres.NewAuditTrailRepository(pool), outbox), postgres.NewTxManager(pool),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	return h
}

var caller = piiUC.Caller{ID: uuid.NewString(), IP: "192.0.2.1", UserAgent: "test"}

func (h *vaultHarness) store(t *testing.T, subject string, f dom.Fields) string {
	t.Helper()
	tok, err := h.Store(h.ctx, piiUC.StoreInput{TenantID: h.tenant, BrandID: uuid.NewString(), SubjectID: subject, Fields: f, Caller: caller})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h *vaultHarness) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPIIVaultStoreReadErase(t *testing.T) {
	h := newVault(t)
	subject := uuid.NewString()
	first := h.store(t, subject, dom.Fields{"first_name": "Testname", "email": "old@example.test", "date_of_birth": "1990-01-01"})
	second := h.store(t, subject, dom.Fields{"email": "new@example.test"})
	other := h.store(t, uuid.NewString(), dom.Fields{"email": "other@example.test"})
	if h.keys.Keys() != 2 {
		t.Fatalf("%d keys, want one per subject", h.keys.Keys())
	}

	// Nothing readable is in the database.
	if n := h.count(t, `SELECT count(*) FROM pii_vault.records WHERE tenant_id = $1::uuid
		AND (fields::text ILIKE '%example.test%' OR fields::text ILIKE '%Testname%')`, h.tenant); n != 0 {
		t.Fatalf("%d records hold a readable value", n)
	}

	// A purpose sees its own fields; an earlier token keeps its details.
	got, err := h.Read(h.ctx, h.tenant, first, "security_alert", caller)
	if err != nil || len(got) != 1 || got["email"] != "old@example.test" {
		t.Fatalf("security_alert read %v, %v", got, err)
	}
	if got, err := h.Read(h.ctx, h.tenant, first, "kyc", caller); err != nil || got["date_of_birth"] != "1990-01-01" {
		t.Fatalf("kyc read %v, %v", got, err)
	}
	// Both reads are on the audit trail, without the values.
	if n := h.count(t, `SELECT count(*) FROM audit.audit_trails WHERE tenant_id = $1::uuid AND event_type = 'PII_READ'
		AND payload_json->>'pii_token' = $2 AND payload_json->>'purpose' IN ('security_alert','kyc') AND payload_json::text NOT LIKE '%example.test%'`, h.tenant, first); n != 2 {
		t.Fatalf("%d reads recorded, want 2", n)
	}
	// Another tenant's token does not exist for this one.
	if _, err := h.Read(h.ctx, uuid.NewString(), first, "kyc", caller); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("another tenant read: %v", err)
	}
	// A value moved to another row does not decrypt.
	if _, err := h.pool.Exec(h.ctx, `UPDATE pii_vault.records SET fields = jsonb_set(fields, '{email}',
		(SELECT fields->'email' FROM pii_vault.records WHERE pii_token = $1::uuid)) WHERE pii_token = $2::uuid`, first, second); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Read(h.ctx, h.tenant, second, "security_alert", caller); err == nil {
		t.Fatal("a value copied from another record was read")
	}

	// Vault sealed: nothing is erased, and it can be asked again.
	h.keys.Seal(true)
	if err := h.Shred(h.ctx, h.tenant, first, "ERASURE_REQUEST", "ev-1", caller); !errors.Is(err, dom.ErrKeyUnavailable) {
		t.Fatalf("erase while sealed: %v", err)
	}
	h.keys.Seal(false)
	if s, err := h.Status(h.ctx, h.tenant, first); err != nil || s != dom.StatusActive {
		t.Fatalf("after a failed erasure: %s, %v", s, err)
	}
	for range 2 { // repeating is safe
		if err := h.Shred(h.ctx, h.tenant, first, "ERASURE_REQUEST", "ev-1", caller); err != nil {
			t.Fatal(err)
		}
	}
	for _, tok := range []string{first, second} {
		if _, err := h.Read(h.ctx, h.tenant, tok, "kyc", caller); !errors.Is(err, dom.ErrShredded) {
			t.Fatalf("read after erasure: %v", err)
		}
	}
	if h.keys.Keys() != 1 || h.count(t, `SELECT count(*) FROM pii_vault.subjects WHERE tenant_id = $1::uuid AND wrapped_dek IS NOT NULL`, h.tenant) != 1 {
		t.Fatal("the erased subject's key still exists")
	}
	if n := h.count(t, `SELECT count(*) FROM audit.outbox WHERE aggregate_id = $1::uuid AND event_type = 'identity.subject.erased.v1'`, subject); n != 1 {
		t.Fatalf("%d erasure events, want 1", n)
	}
	if got, err := h.Read(h.ctx, h.tenant, other, "security_alert", caller); err != nil || got["email"] != "other@example.test" {
		t.Fatalf("another subject after the erasure: %v, %v", got, err)
	}
	_, err = h.Store(h.ctx, piiUC.StoreInput{TenantID: h.tenant, BrandID: uuid.NewString(), SubjectID: subject, Fields: dom.Fields{"email": "x@example.test"}, Caller: caller})
	if !errors.Is(err, dom.ErrShredded) {
		t.Fatalf("stored again for an erased subject: %v", err)
	}
}

func TestPIIVaultFirstStoresAtTheSameTimeShareOneKey(t *testing.T) {
	h := newVault(t)
	subject := uuid.NewString()
	tokens := make([]string, 4)
	var wg sync.WaitGroup
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := h.Store(h.ctx, piiUC.StoreInput{TenantID: h.tenant, BrandID: uuid.NewString(), SubjectID: subject,
				Fields: dom.Fields{"phone": "555010000" + string(rune('0'+i))}, Caller: caller})
			if err != nil {
				t.Error(err)
			}
			tokens[i] = tok
		}()
	}
	wg.Wait()
	for i, tok := range tokens {
		got, err := h.Read(h.ctx, h.tenant, tok, "security_alert", caller)
		if err != nil || !strings.HasSuffix(got["phone"], string(rune('0'+i))) {
			t.Fatalf("token %d: %v, %v", i, got, err)
		}
	}
	if h.keys.Keys() != 1 {
		t.Fatalf("%d keys for one subject", h.keys.Keys())
	}
}

func TestPIIVaultStoresNothingWhileTheKeyServiceIsDown(t *testing.T) {
	h := newVault(t)
	h.keys.Seal(true)
	_, err := h.Store(h.ctx, piiUC.StoreInput{TenantID: h.tenant, BrandID: uuid.NewString(), SubjectID: uuid.NewString(), Fields: dom.Fields{"email": "x@example.test"}, Caller: caller})
	if !errors.Is(err, dom.ErrKeyUnavailable) {
		t.Fatalf("store while sealed: %v", err)
	}
	if n := h.count(t, `SELECT (SELECT count(*) FROM pii_vault.records WHERE tenant_id = $1::uuid) + (SELECT count(*) FROM pii_vault.subjects WHERE tenant_id = $1::uuid)`, h.tenant); n != 0 {
		t.Fatalf("%d rows left behind", n)
	}
}

func TestPIIVaultSearch(t *testing.T) {
	h := newVault(t)
	subject := uuid.NewString()
	name := h.store(t, subject, dom.Fields{"first_name": "Testname", "last_name": "Pe\u00f1a"})
	phone := h.store(t, subject, dom.Fields{"phone": "+16465550100"})
	h.store(t, uuid.NewString(), dom.Fields{"first_name": "Testname", "last_name": "Other"})
	find := func(tenant, field, value string) []string {
		t.Helper()
		got, err := h.Search(h.ctx, tenant, field, value, "agent@example.test", caller)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := find(h.tenant, "name", "testname PENA"); len(got) != 1 || got[0] != name {
		t.Errorf("full name: %v", got)
	}
	if got := find(h.tenant, "name", "Testname"); len(got) != 2 {
		t.Errorf("one word: %v", got)
	}
	if got := find(h.tenant, "phone", "646 555 0100"); len(got) != 1 || got[0] != phone {
		t.Errorf("phone: %v", got)
	}
	if got := find(uuid.NewString(), "name", "Testname"); len(got) != 0 {
		t.Errorf("another tenant found %v", got)
	}
	if n := h.count(t, `SELECT count(*) FROM audit.audit_trails WHERE tenant_id = $1::uuid AND event_type = 'PII_SEARCHED' AND payload_json::text NOT ILIKE '%testname%'`, h.tenant); n != 3 {
		t.Errorf("%d searches in the audit trail", n)
	}
	if n := h.count(t, `SELECT count(*) FROM pii_vault.search_index WHERE digest ILIKE '%testname%' OR digest LIKE '%5550100%'`); n != 0 {
		t.Error("the index holds a detail")
	}
	if err := h.Shred(h.ctx, h.tenant, name, "ERASURE_REQUEST", "ev", caller); err != nil {
		t.Fatal(err)
	}
	if got := find(h.tenant, "phone", "6465550100"); len(got) != 0 {
		t.Errorf("an erased subject was found: %v", got)
	}
	h.keys.Seal(true)
	if _, err := h.Search(h.ctx, h.tenant, "name", "Testname", "a", caller); !errors.Is(err, dom.ErrKeyUnavailable) {
		t.Errorf("sealed: %v", err)
	}
}
