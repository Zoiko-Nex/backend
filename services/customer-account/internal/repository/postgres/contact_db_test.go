package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/emailcode"
	"zoikonex/customer-account/internal/repository/piivault"
	"zoikonex/customer-account/internal/repository/postgres"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
)

// memVault is a test double for the vault's three calls.
type memVault struct {
	held map[string]map[string]string // token -> fields
	of   map[string]string            // token -> subject
	gone map[string]bool              // erased subjects
	down bool
}

func (v *memVault) Store(_ context.Context, _, _, subject string, f map[string]string) (string, error) {
	switch {
	case v.down:
		return "", piivault.ErrUnavailable
	case v.gone[subject]:
		return "", piivault.ErrErased
	}
	t := uuid.NewString()
	v.held[t], v.of[t] = f, subject
	return t, nil
}

func (v *memVault) Read(_ context.Context, _, token, purpose string) (map[string]string, error) {
	if purpose != piivault.PurposeSecurityAlert {
		return nil, fmt.Errorf("purpose %q", purpose)
	}
	if v.gone[v.of[token]] {
		return nil, piivault.ErrErased
	}
	return v.held[token], nil
}

func (v *memVault) Erase(_ context.Context, _, token, _ string) error {
	if v.down {
		return piivault.ErrUnavailable
	}
	if s := v.of[token]; s != "" {
		v.gone[s] = true
	}
	return nil
}

type memLedger struct{ n int }

func (l *memLedger) Append(_ context.Context, r *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	l.n++
	return &evidenceclient.AppendResponse{EvidenceID: "ev-" + r.EventID}, nil
}
func (*memLedger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

type memMail struct{ to, text string }

func (m *memMail) Send(_ context.Context, to, _, _, text string) error {
	m.to, m.text = to, text
	return nil
}

func TestContactDetailsLiveInTheVault(t *testing.T) {
	pool := postgres.TestPool(t)
	tenant := uuid.NewString()
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	acct := postgres.SeedAccount(t, pool, tenant, uuid.NewString(), "ACC-CONTACT", "10010")
	var customer, party string
	if err := pool.QueryRow(ctx, `SELECT c.customer_id::text, c.party_id::text FROM customer.accounts a JOIN customer.customers c ON c.customer_id = a.customer_id
		WHERE a.account_id = $1`, acct).Scan(&customer, &party); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM customer.contact_methods WHERE party_id = $1`, party)
	})
	setStatus := func(s string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE customer.customers SET lifecycle_status = $2 WHERE customer_id = $1`, customer, s); err != nil {
			t.Fatal(err)
		}
	}
	vault := &memVault{held: map[string]map[string]string{}, of: map[string]string{}, gone: map[string]bool{}}
	mail, tx, ob := &memMail{}, postgres.NewTxManager(pool), postgres.NewOutboxRepository(pool)
	u := contactUC.New(postgres.NewContactRepository(pool), vault, &memLedger{}, mail, ob, tx)
	who := contactUC.Who{TenantID: tenant, CustomerID: customer, Actor: "agent@example.test"}
	none := contactUC.Replaced{}

	// A customer with service: refused until the FCC notice exists.
	setStatus("ACTIVE")
	if _, err := u.SaveMethod(ctx, who, "EMAIL", "a@example.test", none); !errors.Is(err, contact.ErrNoticeRequired) {
		t.Fatalf("change on an active customer: %v", err)
	}
	setStatus("DRAFT")

	first, err := u.SaveMethod(ctx, who, "EMAIL", "first@example.test", none)
	if err != nil {
		t.Fatal(err)
	}
	if first.Masked != "f***@example.test" || first.Verified || first.EvidenceID == "" || first.CreatedBy != who.Actor {
		t.Fatalf("added %+v", first)
	}
	if _, err := u.SaveMethod(ctx, who, "EMAIL", "second@example.test", none); !errors.Is(err, contact.ErrExists) {
		t.Fatalf("a second email: %v", err)
	}
	if _, err := u.SaveMethod(ctx, contactUC.Who{TenantID: uuid.NewString(), CustomerID: customer}, "PHONE", "+16465550100", none); !errors.Is(err, contact.ErrNotFound) {
		t.Fatalf("another tenant: %v", err)
	}
	vault.down = true
	if _, err := u.SaveMethod(ctx, who, "MOBILE", "+16465550100", none); !errors.Is(err, contactUC.ErrVaultUnavailable) {
		t.Fatalf("vault down: %v", err)
	}
	vault.down = false

	// Verification: wrong code, too soon, right code, five tries at most.
	code := regexp.MustCompile(`\b[0-9]{8}\b`)
	if err := u.SendCode(ctx, who, first.ID); err != nil || mail.to != "first@example.test" {
		t.Fatalf("send: %v to %q", err, mail.to)
	}
	if err := u.SendCode(ctx, who, first.ID); !errors.Is(err, contact.ErrTooSoon) {
		t.Fatalf("second code at once: %v", err)
	}
	for range emailcode.Attempts {
		if err := u.Verify(ctx, who, first.ID, "nope"); !errors.Is(err, contact.ErrWrongCode) {
			t.Fatalf("wrong code: %v", err)
		}
	}
	if err := u.Verify(ctx, who, first.ID, code.FindString(mail.text)); !errors.Is(err, contact.ErrWrongCode) {
		t.Fatalf("right code after five wrong ones: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer.contact_methods SET verification_sent_at = now() - interval '2 minutes' WHERE contact_method_id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := u.SendCode(ctx, who, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := u.Verify(ctx, who, first.ID, code.FindString(mail.text)); err != nil {
		t.Fatalf("right code: %v", err)
	}

	// Replacing keeps the earlier email; the new one is not verified.
	if _, err := u.SaveMethod(ctx, who, "EMAIL", "new@example.test", contactUC.Replaced{ID: first.ID, Version: 1}); !errors.Is(err, contact.ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := u.SaveMethod(ctx, who, "EMAIL", "new@example.test", contactUC.Replaced{ID: first.ID, Version: 2}); err != nil {
		t.Fatal(err)
	}
	// The seeded addresses are SHIPPING and BILLING.
	if _, err := u.SaveAddress(ctx, who, contact.AddressInput{Type: "BUSINESS", Line1: "1 Test St", City: "Testville", State: "ny", PostalCode: "10010", CountryCode: "us"}, none); err != nil {
		t.Fatal(err)
	}
	d, err := u.List(ctx, who)
	if err != nil || len(d.Methods) != 2 || d.Methods[0].Verified || d.Methods[0].Status != "ACTIVE" || !d.Methods[1].Verified || d.Methods[1].Status != "REPLACED" || len(d.Addresses) != 3 {
		t.Fatalf("list %+v, %v", d, err)
	}

	// No readable detail in this service's rows or events.
	var leaks int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM customer.contact_methods m WHERE party_id = $1::uuid AND to_jsonb(m)::text ~ 'first@|new@')
		+ (SELECT count(*) FROM customer.addresses a WHERE party_id = $1::uuid AND to_jsonb(a)::text ~ 'Test St|Testville')
		+ (SELECT count(*) FROM customer.outbox o WHERE payload_json::text ~ 'example.test' AND payload_json::text ~ $2 AND payload_json::text !~ 'agent@example.test')`,
		party, customer).Scan(&leaks); err != nil || leaks != 0 {
		t.Fatalf("%d rows hold a readable detail, %v", leaks, err)
	}

	// Erasure: nothing is marked erased while the vault is down; then the
	// details are gone and none can be added.
	customers := customerUC.NewCustomerUsecase(postgres.NewCustomerRepository(pool), ob, tx, customerUC.WithDetailsEraser(u))
	erase := func() error { return customers.EraseCustomer(ctx, tenant, customer, "", "ref-1", "", who.Actor) }
	erased := func() (n int) {
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM customer.customers WHERE customer_id = $1 AND erased_at IS NOT NULL`, customer).Scan(&n)
		return n
	}
	vault.down = true
	if err := erase(); !errors.Is(err, contactUC.ErrVaultUnavailable) || erased() != 0 {
		t.Fatalf("erase while the vault is down: %v, erased %d", err, erased())
	}
	vault.down = false
	other := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO customer.customers (customer_id, party_id, tenant_id, brand_id, customer_type) VALUES ($1,$2,$3,$4,'RETAIL')`, other, party, tenant, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := erase(); !errors.Is(err, contact.ErrSharedParty) || erased() != 0 {
		t.Fatalf("erase while another customer has the party: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM customer.customers WHERE customer_id = $1`, other); err != nil {
		t.Fatal(err)
	}
	if err := erase(); err != nil || erased() != 1 || !vault.gone[party] {
		t.Fatalf("erase: %v, erased %d, vault %v", err, erased(), vault.gone)
	}
	d, err = u.List(ctx, who)
	if err != nil || d.Methods[0].Masked != "" || d.Methods[0].Status != "ERASED" || d.Addresses[0].PostalCode != "" {
		t.Fatalf("after erasure: %+v, %v", d, err)
	}
	if _, err := u.SaveMethod(ctx, who, "PHONE", "+16465550100", none); !errors.Is(err, contact.ErrErased) {
		t.Fatalf("add after erasure: %v", err)
	}
}
