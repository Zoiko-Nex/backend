package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/privacy"
	"zoikonex/customer-account/internal/domain/record"
	"zoikonex/customer-account/internal/domain/ticket"
	"zoikonex/customer-account/internal/repository/postgres"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
	"zoikonex/customer-account/internal/usecase/facts"
	privacyUC "zoikonex/customer-account/internal/usecase/privacy"
)

// fullVault answers what is kept, for any purpose.
type fullVault struct{ *memVault }

func (v fullVault) Read(_ context.Context, _, token, _ string) (map[string]string, error) {
	return v.held[token], nil
}

// others answers for the other services.
type others struct{ has record.Record }

func (o *others) Fill(_ context.Context, _, _ string, _ []string, _ bool, r *record.Record) {
	r.Lines, r.Bills, r.LineActions, r.Missing = o.has.Lines, o.has.Bills, o.has.LineActions, o.has.Missing
}

func TestPrivacyRequests(t *testing.T) {
	pool := postgres.TestPool(t)
	tenant := uuid.NewString()
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	acct := postgres.SeedAccount(t, pool, tenant, uuid.NewString(), "ACC-"+uuid.NewString()[:8], "10010")
	var customer, party, brand string
	if err := pool.QueryRow(ctx, `UPDATE customer.customers c SET lifecycle_status = 'DRAFT' FROM customer.accounts a WHERE a.account_id = $1 AND c.customer_id = a.customer_id
		RETURNING c.customer_id::text, c.party_id::text, c.brand_id::text`, acct).Scan(&customer, &party, &brand); err != nil {
		t.Fatal(err)
	}
	vault := fullVault{&memVault{held: map[string]map[string]string{}, of: map[string]string{}, gone: map[string]bool{}}}
	ob, tx, ledger := postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool), &memLedger{}
	contacts := contactUC.New(postgres.NewContactRepository(pool), vault, ledger, &memMail{}, ob, tx)
	if _, err := contacts.SaveMethod(ctx, contactUC.Who{TenantID: tenant, CustomerID: customer, Actor: "a"}, "EMAIL", "person@example.test", contactUC.Replaced{}); err != nil {
		t.Fatal(err)
	}
	elsewhere := &others{}
	checks, tickets := postgres.NewRecordRepository(pool), postgres.NewTicketRepository(pool)
	u := privacyUC.New(privacyUC.Deps{Repo: postgres.NewPrivacyRepository(pool), Customers: postgres.NewContactRepository(pool), Checks: checks,
		Accounts: postgres.NewAccountRepository(pool), Consents: postgres.NewConsentRepository(pool), Tickets: tickets,
		Eraser: customerUC.NewCustomerUsecase(postgres.NewCustomerRepository(pool), ob, tx, customerUC.WithDetailsEraser(contacts)),
		Vault:  vault, Elsewhere: elsewhere, Facts: facts.Recorder{Evidence: ledger, Outbox: ob, Now: time.Now}, Tx: tx})
	ann, bob := privacyUC.Who{TenantID: tenant, Actor: "ann"}, privacyUC.Who{TenantID: tenant, Actor: "bob", MayApprove: true}
	wants := func(name string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", name, err, want)
		}
	}
	check := func(method string) {
		t.Helper()
		until := time.Now().Add(time.Minute)
		c := &record.Check{ID: uuid.NewString(), TenantID: tenant, BrandID: brand, CustomerID: customer, Staff: "ann", Method: method, Status: record.Passed,
			OpenUntil: &until, Reason: "asked by letter", EvidenceID: "ev", CreatedAt: time.Now()}
		if err := checks.Add(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	tk := &ticket.Ticket{ID: uuid.NewString(), TenantID: tenant, BrandID: brand, RequestKey: uuid.NewString(), CustomerID: customer, Channel: "PHONE",
		Category: "BILL", Priority: "NORMAL", Subject: "My bill", Status: ticket.Open, EvidenceID: "ev", CreatedBy: "ann", CreatedAt: at}
	if _, err := tickets.Add(ctx, tk); err != nil {
		t.Fatal(err)
	}
	for kind, body := range map[string]string{ticket.FromCustomer: "I was charged twice", ticket.Note: "sounds angry"} {
		if err := tickets.AddEntry(ctx, &ticket.Entry{ID: uuid.NewString(), TenantID: tenant, TicketID: tk.ID, Kind: kind, Body: body, Protected: true, CreatedBy: "ann", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}

	// The copy: only after the customer proved who they are.
	copyReq, err := u.Open(ctx, ann, customer, privacy.Export, "")
	wants("open", err, nil)
	_, err = u.Open(ctx, ann, customer, privacy.Export, "")
	wants("a second one", err, privacy.ErrExists)
	_, err = u.Open(ctx, privacyUC.Who{TenantID: uuid.NewString(), Actor: "x"}, customer, privacy.Export, "")
	wants("another tenant", err, contact.ErrNotFound)
	_, err = u.Export(ctx, ann, customer, copyReq.ID)
	wants("copy with no check", err, privacy.ErrNotVerified)
	check(record.WithoutCustomer)
	wants("page opened without the customer", u.Verify(ctx, ann, customer, copyReq.ID), privacy.ErrNotVerified)
	time.Sleep(2 * time.Millisecond)
	check(record.ByLinePIN)
	wants("somebody else's check", u.Verify(ctx, bob, customer, copyReq.ID), privacy.ErrNotVerified)
	wants("verify", u.Verify(ctx, ann, customer, copyReq.ID), nil)

	elsewhere.has = record.Record{Missing: []string{"bills"}, Lines: []record.Line{{MSISDN: "+16465550100", SIM: "***1234", Status: "ACTIVATED"}},
		LineActions: []record.LineAction{{Kind: "SUSPEND", Reason: "staff words", RequestedBy: "staff@example.test"}}}
	c, err := u.Export(ctx, ann, customer, copyReq.ID)
	wants("copy with a part missing", err, nil)
	wants("closing it", u.Close(ctx, ann, customer, copyReq.ID, privacy.Done, "", "Given in the store"), privacy.ErrIncomplete)
	text, _ := json.Marshal(c)
	for _, has := range []string{"person@example.test", "I was charged twice", "My bill", "+16465550100"} {
		if !strings.Contains(string(text), has) {
			t.Errorf("the copy lacks %q: %s", has, text)
		}
	}
	for _, not := range []string{"sounds angry", "staff words", "staff@example.test"} {
		if strings.Contains(string(text), not) {
			t.Errorf("the copy shows %q", not)
		}
	}
	elsewhere.has.Missing = nil
	_, err = u.Export(ctx, ann, customer, copyReq.ID)
	wants("whole copy", err, nil)
	wants("close", u.Close(ctx, ann, customer, copyReq.ID, privacy.Done, "", "Given in the store"), nil)
	if _, err := pool.Exec(ctx, `UPDATE customer.privacy_requests SET note = 'x' WHERE request_id = $1`, copyReq.ID); err == nil {
		t.Fatal("a closed request was changed")
	}

	// Erasure: another person, no hold, no line on, no bill to pay.
	erase, err := u.Open(ctx, ann, customer, privacy.Erase, "")
	if err != nil || !erase.Verified {
		t.Fatalf("open right after the check: %+v, %v", erase, err)
	}
	wants("the same person", u.Erase(ctx, ann, customer, erase.ID), privacy.ErrSecondPerson)
	wants("hold", u.Hold(ctx, bob, customer, "Court order 7"), nil)
	wants("second hold", u.Hold(ctx, bob, customer, "Court order 8"), privacy.ErrHoldExists)
	wants("under a hold", u.Erase(ctx, bob, customer, erase.ID), privacy.ErrHold)
	v, err := u.View(ctx, bob, customer)
	if err != nil || len(v.Holds) != 1 || len(v.Requests) != 2 || !v.SecondPerson || v.Checked {
		t.Fatalf("view %+v, %v", v, err)
	}
	wants("lift", u.Lift(ctx, bob, customer, v.Holds[0].ID, "Case ended"), nil)
	wants("line on", u.Erase(ctx, bob, customer, erase.ID), privacy.ErrLinesOn)
	elsewhere.has.Lines[0].Status = "TERMINATED"
	elsewhere.has.Bills = []record.Bill{{Outstanding: 100}}
	wants("owes", u.Erase(ctx, bob, customer, erase.ID), privacy.ErrOwes)
	elsewhere.has.Bills, elsewhere.has.Missing = nil, []string{"lines"}
	wants("lines not readable", u.Erase(ctx, bob, customer, erase.ID), privacy.ErrUnreadable)
	elsewhere.has.Missing = nil
	vault.down = true
	wants("vault down", u.Erase(ctx, bob, customer, erase.ID), contactUC.ErrVaultUnavailable)
	vault.down = false
	if vault.gone[party] {
		t.Fatal("erased too early")
	}
	if w, err := u.Waiting(ctx, bob); err != nil || len(w) != 1 || w[0].ID != erase.ID {
		t.Fatalf("waiting %+v, %v", w, err)
	}
	wants("erase", u.Erase(ctx, bob, customer, erase.ID), nil)
	if v, err = u.View(ctx, bob, customer); err != nil || !vault.gone[party] || v.Requests[0].Status != privacy.Carrier || v.Requests[0].ErasedBy != "bob" {
		t.Fatalf("after erasure %+v, %v", v, err)
	}
	wants("erase again", u.Erase(ctx, bob, customer, erase.ID), contact.ErrErased)
	wants("carrier asked", u.Close(ctx, ann, customer, erase.ID, privacy.Done, "", "Carrier case 55"), nil)
	_, err = u.Open(ctx, ann, customer, privacy.Export, "")
	wants("after erasure", err, contact.ErrErased)

	wants("setting", u.SetSecondPerson(ctx, bob, false), nil)
	if v, err = u.View(ctx, bob, customer); err != nil || v.SecondPerson {
		t.Fatalf("setting not kept: %v", err)
	}
	var leaks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM customer.outbox WHERE payload_json::text ~ 'Court order|person@example|Carrier case|customer.unknown' AND payload_json::text ~ $1`,
		tenant).Scan(&leaks); err != nil || leaks != 0 {
		t.Fatalf("%d events hold a typed note, a detail or no name, %v", leaks, err)
	}
}
