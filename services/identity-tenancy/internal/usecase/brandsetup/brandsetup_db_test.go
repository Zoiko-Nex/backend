package brandsetup_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/identity-tenancy/internal/domain/brandsetup"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	"zoikonex/identity-tenancy/internal/usecase/audit"
	"zoikonex/identity-tenancy/internal/usecase/brandsetup"
)

func TestBrandSetupNeedsASecondPersonAndKeepsEveryVersion(t *testing.T) {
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
	outbox := postgres.NewOutboxRepository(pool)
	uc := brandsetup.New(postgres.NewBrandSetupRepository(pool), outbox, audit.NewAuditUsecase(postgres.NewAuditTrailRepository(pool), outbox), postgres.NewTxManager(pool))
	tenant, brand := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO tenancy.tenants (id, name, domain_suffix, status) VALUES ($1::uuid, 'T', $2, 'Active')`, []any{tenant, tenant + ".example"}},
		{`INSERT INTO tenancy.brands (id, tenant_id, name, code_name) VALUES ($1::uuid, $2::uuid, 'B', 'b')`, []any{brand, tenant}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	ann, bob := brandsetup.Who{TenantID: tenant, Actor: uuid.NewString()}, brandsetup.Who{TenantID: tenant, Actor: uuid.NewString()}
	content := func(seller string) dom.Content {
		return dom.Content{Companies: map[string]dom.Company{"SELLER": {LegalName: seller, Address: "1 Road", Proof: "Terms v1"}, "MERCHANT": {}}}
	}
	if _, err := uc.Propose(ctx, brandsetup.Who{TenantID: uuid.NewString(), Actor: uuid.NewString()}, brand, content("X"), "r"); !errors.Is(err, dom.ErrBrandNotFound) {
		t.Fatalf("another tenant's brand: %v", err)
	}
	first, err := uc.Propose(ctx, ann, brand, content("First Inc"), "start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.Propose(ctx, bob, brand, content("Other"), "r"); !errors.Is(err, dom.ErrOpenProposal) {
		t.Fatalf("two open changes: %v", err)
	}
	if _, err := uc.Decide(ctx, ann, brand, first.ID, true, ""); !errors.Is(err, dom.ErrSecondPerson) {
		t.Fatalf("approved alone: %v", err)
	}
	if v, err := uc.View(ctx, tenant, brand); err != nil || v.InForce != nil || v.Proposed == nil || len(v.Missing) != 13 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := uc.Decide(ctx, bob, brand, first.ID, true, "checked"); err != nil {
		t.Fatal(err)
	}
	if err := uc.SetRule(ctx, ann, false, "one person company"); err != nil {
		t.Fatal(err)
	}
	second, err := uc.Propose(ctx, ann, brand, content("Second Inc"), "sold")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.Decide(ctx, ann, brand, second.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.Decide(ctx, bob, brand, second.ID, false, "late"); !errors.Is(err, dom.ErrDecided) {
		t.Fatalf("decided twice: %v", err)
	}
	v, err := uc.View(ctx, tenant, brand)
	if err != nil || v.InForce.Version != 2 || v.InForce.Content.Companies["SELLER"].LegalName != "Second Inc" || len(v.InForce.Content.Companies) != 1 ||
		len(v.Earlier) != 1 || v.Earlier[0].Status != dom.Replaced || v.Earlier[0].DecidedBy != bob.Actor || len(v.Missing) != 12 || v.Rule.SecondPerson {
		t.Fatalf("%+v %v", v, err)
	}
	if terms, err := uc.Terms(ctx, tenant, brand); err != nil || terms.Seller != "Second Inc" {
		t.Fatalf("terms %+v %v", terms, err)
	}
	if terms, err := uc.Terms(ctx, uuid.NewString(), brand); err != nil || terms.Seller != "" {
		t.Fatalf("another tenant read the terms: %+v %v", terms, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenancy.brand_setups SET content = '{}' WHERE setup_id = $1::uuid`, first.ID); err == nil || !strings.Contains(err.Error(), "never changed") {
		t.Fatalf("an old version was changed: %v", err)
	}
	sells := func(want bool, when string) {
		t.Helper()
		if ok, err := uc.CanSell(ctx, tenant, brand); err != nil || ok != want {
			t.Fatalf("%s: can sell = %v, %v", when, ok, err)
		}
	}
	sells(true, "nothing chosen")
	if _, err := uc.CanSell(ctx, uuid.NewString(), brand); !errors.Is(err, dom.ErrBrandNotFound) {
		t.Fatalf("another tenant asked: %v", err)
	}
	if err := uc.SetSelling(ctx, brandsetup.Who{TenantID: uuid.NewString(), Actor: ann.Actor}, brand, true, "r"); !errors.Is(err, dom.ErrBrandNotFound) {
		t.Fatalf("another tenant chose: %v", err)
	}
	if err := uc.SetSelling(ctx, ann, brand, true, "launch rule"); err != nil {
		t.Fatal(err)
	}
	sells(false, "setup not complete")
	full := func(from string) dom.Content {
		c := dom.Content{Companies: map[string]dom.Company{}, Contacts: map[string]dom.Contact{}, Documents: map[string]dom.Document{}}
		for _, k := range dom.Roles {
			c.Companies[k] = dom.Company{LegalName: "A", Address: "B", Proof: "C"}
		}
		for _, k := range dom.ContactKinds {
			c.Contacts[k] = dom.Contact{Email: "a@example.com"}
		}
		for _, k := range dom.DocumentKinds {
			c.Documents[k] = dom.Document{Version: "1", URL: "https://a.example", EffectiveFrom: from}
		}
		return c
	}
	for _, step := range []struct {
		from string
		want bool
	}{{"2999-01-01", false}, {"2026-01-01", true}} {
		s, err := uc.Propose(ctx, ann, brand, full(step.from), "complete")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := uc.Decide(ctx, ann, brand, s.ID, true, ""); err != nil {
			t.Fatal(err)
		}
		sells(step.want, "terms from "+step.from)
	}
	if v, err := uc.View(ctx, tenant, brand); err != nil || !v.Selling.SetupRequired || len(v.Selling.NotReady) != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	var entries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit.audit_trails WHERE tenant_id = $1::uuid`, tenant).Scan(&entries); err != nil || entries != 10 {
		t.Fatalf("audit entries = %d, %v", entries, err)
	}
}

func TestHalfFilledSetupIsRefused(t *testing.T) {
	for name, c := range map[string]dom.Content{
		"empty":        {},
		"unknown role": {Companies: map[string]dom.Company{"OWNER": {LegalName: "A", Address: "B", Proof: "C"}}},
		"no proof":     {Companies: map[string]dom.Company{"SELLER": {LegalName: "A", Address: "B"}}},
		"plain http":   {Documents: map[string]dom.Document{"TERMS": {Version: "1", URL: "http://a.example", EffectiveFrom: "2026-01-01"}}},
		"no date":      {Documents: map[string]dom.Document{"TERMS": {Version: "1", URL: "https://a.example"}}},
		"not an email": {Contacts: map[string]dom.Contact{"SUPPORT": {Email: "nobody"}}},
	} {
		var invalid dom.Invalid
		if err := c.Check(); !errors.As(err, &invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
