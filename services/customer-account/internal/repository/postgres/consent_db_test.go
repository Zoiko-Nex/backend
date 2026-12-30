package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/domain/consent"
	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/repository/postgres"
	consentUC "zoikonex/customer-account/internal/usecase/consent"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	"zoikonex/customer-account/internal/usecase/facts"
)

// brandTerms answers for identity-tenancy.
type brandTerms struct {
	version string
	down    bool
}

func (b *brandTerms) Terms(context.Context, string, string) (consent.Terms, error) {
	if b.down {
		return consent.Terms{}, consent.ErrTermsUnavailable
	}
	return consent.Terms{Seller: "Seller Inc", Documents: map[string]consent.Document{
		"TERMS": {Version: b.version, URL: "https://brand.example/terms", EffectiveFrom: "2026-01-01"}}}, nil
}

func TestConsentKeepsTheExactVersionAndIsNeverChanged(t *testing.T) {
	pool := postgres.TestPool(t)
	tenant := uuid.NewString()
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	acct := postgres.SeedAccount(t, pool, tenant, uuid.NewString(), "ACC-"+uuid.NewString()[:8], "10010")
	var customer string
	if err := pool.QueryRow(ctx, `SELECT customer_id::text FROM customer.accounts WHERE account_id = $1`, acct).Scan(&customer); err != nil {
		t.Fatal(err)
	}
	terms := &brandTerms{version: "1"}
	recorder := facts.Recorder{Evidence: &memLedger{}, Outbox: postgres.NewOutboxRepository(pool), Now: time.Now}
	uc := func(f facts.Recorder) *consentUC.Usecase {
		return consentUC.New(postgres.NewConsentRepository(pool), postgres.NewContactRepository(pool), terms, f, postgres.NewTxManager(pool))
	}
	u := uc(recorder)
	who := contactUC.Who{TenantID: tenant, CustomerID: customer, Actor: "agent"}
	agree := func(version string) consent.Input {
		return consent.Input{How: "PAPER", Proof: "Form 7", Choices: []consent.Choice{{Topic: "TERMS", Action: consent.Agreed, Version: version}, {Topic: "MARKETING_TEXT", Action: consent.Agreed}}}
	}
	refused := func(name string, u *consentUC.Usecase, who contactUC.Who, in consent.Input, want error) {
		t.Helper()
		if _, err := u.Record(ctx, who, in); !errors.Is(err, want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	refused("a version that is not in use", u, who, agree("0"), consent.ErrTermsChanged)
	refused("another tenant", u, contactUC.Who{TenantID: uuid.NewString(), CustomerID: customer}, agree("1"), contact.ErrNotFound)
	refused("no ledger", uc(facts.Recorder{Outbox: recorder.Outbox, Now: time.Now}), who, agree("1"), facts.ErrEvidenceUnavailable)
	if v, err := u.View(ctx, who); err != nil || len(v.Records) != 0 || len(v.Outstanding) != 1 {
		t.Fatalf("before: %+v %v", v, err)
	}
	if _, err := u.Record(ctx, who, agree("1")); err != nil {
		t.Fatal(err)
	}
	v, err := u.View(ctx, who)
	if err != nil || len(v.Records) != 2 || len(v.Outstanding) != 0 {
		t.Fatalf("after: %+v %v", v, err)
	}
	r := v.Records[1]
	if r.Topic != "TERMS" || r.Version != "1" || r.URL != "https://brand.example/terms" || r.EffectiveFrom != "2026-01-01" || r.Seller != "Seller Inc" ||
		r.Proof != "Form 7" || r.EvidenceID == "" || r.RecordedBy != "agent" {
		t.Fatalf("kept %+v", r)
	}

	// New terms: the earlier agreement does not cover them.
	terms.version = "2"
	if v, err = u.View(ctx, who); err != nil || len(v.Outstanding) != 1 {
		t.Fatalf("new terms: %+v %v", v, err)
	}
	// Without the terms nothing is guessed, and marketing can still be stopped.
	terms.down = true
	refused("terms not readable", u, who, agree("2"), consent.ErrTermsUnavailable)
	if _, err := u.Record(ctx, who, consent.Input{How: "PHONE", Choices: []consent.Choice{{Topic: "MARKETING_TEXT", Action: consent.Refused}}}); err != nil {
		t.Fatal(err)
	}
	if v, err = u.View(ctx, who); err != nil || v.Terms != nil || len(v.Records) != 3 || v.Records[0].Action != consent.Refused {
		t.Fatalf("stopped: %+v %v", v, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM customer.consent_records WHERE customer_id = $1`, customer); err == nil || !strings.Contains(err.Error(), "never changed") {
		t.Fatalf("a consent record was deleted: %v", err)
	}
}
