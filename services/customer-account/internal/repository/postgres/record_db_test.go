package postgres_test

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/record"
	"zoikonex/customer-account/internal/repository/postgres"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
)

// careVault also lets customer care read a name.
type careVault struct{ *memVault }

func (v careVault) Read(ctx context.Context, tenant, token, purpose string) (map[string]string, error) {
	if purpose == piivault.PurposeCustomerCare {
		f := map[string]string{"first_name": "Testname", "last_name": "Person"}
		maps.Copy(f, v.held[token])
		return f, nil
	}
	return v.memVault.Read(ctx, tenant, token, purpose)
}

type elsewhere struct{ accounts, calls int }

func (e *elsewhere) Fill(_ context.Context, _, _ string, accounts []string, _ bool, r *record.Record) {
	e.accounts, e.calls = len(accounts), e.calls+1
	r.Missing = append(r.Missing, "payments")
}

// lines answers for ordering and billing.
type lines struct {
	sent []record.LineRequest
	box  *record.Shipment
	plan record.LinePlan
}

func (l *lines) ESIMCode(_ context.Context, _, _, _ string, c *record.Check, _ string) (*record.ESIMCode, error) {
	return &record.ESIMCode{MediaType: c.Method}, nil
}
func (l *lines) LineUsage(context.Context, string, string, string) (*record.LineUsage, error) {
	return &record.LineUsage{Allowances: []record.Allowance{{Category: "DATA"}}}, nil
}

func (l *lines) Line(context.Context, string, string, string) (*record.LineFacts, error) {
	return &record.LineFacts{References: []string{"ref"}}, nil
}
func (l *lines) LinePlan(_ context.Context, _, _ string, refs []string, product, _ string) (*record.LinePlan, error) {
	p := l.plan
	if len(refs) != 1 || product == "" {
		p.NewPlan = nil
	}
	return &p, nil
}
func (l *lines) ChangeLine(_ context.Context, _, _ string, r record.LineRequest) error {
	l.sent = append(l.sent, r)
	return nil
}
func (l *lines) RequestShipment(_ context.Context, _, _ string, r record.ShipmentRequest) error {
	l.box = &record.Shipment{AddressID: r.AddressID, Area: r.Area, Status: record.ToPack, Reason: r.CheckMethod}
	return nil
}
func (l *lines) Shipment(context.Context, string, string, string) (*record.Shipment, error) {
	return l.box, nil
}
func (l *lines) CloseLineAction(context.Context, string, string, string, string, string) error {
	return nil
}

func TestCustomerPageOpensAfterTheCheck(t *testing.T) {
	pool := postgres.TestPool(t)
	tenant := uuid.NewString()
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
	acct := postgres.SeedAccount(t, pool, tenant, uuid.NewString(), "ACC-"+uuid.NewString()[:8], "10010")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var customer, party string
	if err := pool.QueryRow(ctx, `UPDATE customer.customers c SET lifecycle_status = 'DRAFT' FROM customer.accounts a
		WHERE a.account_id = $1 AND c.customer_id = a.customer_id RETURNING c.customer_id::text, c.party_id::text`, acct).Scan(&customer, &party); err != nil {
		t.Fatal(err)
	}
	mail := &memMail{}
	vault := careVault{&memVault{held: map[string]map[string]string{}, of: map[string]string{}, gone: map[string]bool{}}}
	contacts := contactUC.New(postgres.NewContactRepository(pool), vault, &memLedger{}, mail, postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))
	other := &elsewhere{}
	u := contactUC.NewIdentity(contacts, postgres.NewRecordRepository(pool), other)
	who := func(staff string) contactUC.Who {
		return contactUC.Who{TenantID: tenant, CustomerID: customer, Actor: staff}
	}
	page := func(staff string, open bool) *contactUC.Page {
		t.Helper()
		p, err := u.Page(ctx, who(staff), false)
		if err != nil || (p.Record != nil) != open {
			t.Fatalf("%s: open %v, want %v, %v", staff, p != nil && p.Record != nil, open, err)
		}
		return p
	}
	wants := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) || (want == nil && err != nil) {
			t.Fatalf("%s: %v, want %v", what, err, want)
		}
	}

	if p := page("a", false); p.Email != "" || p.EmailProblem == "" || p.HasPIN {
		t.Fatalf("nothing on file: %+v", p)
	}
	wants("no email", u.SendCheckCode(ctx, who("a")), record.ErrNoEmail)
	wants("no PIN", u.ConfirmPIN(ctx, who("a"), "482913"), record.ErrNoPIN)
	m, err := contacts.SaveMethod(ctx, who("adder"), "EMAIL", "first@example.test", contactUC.Replaced{})
	wants("add email", err, nil)
	wants("an unconfirmed email", u.SendCheckCode(ctx, who("a")), record.ErrNoEmail)
	exec(`UPDATE customer.contact_methods SET is_verified = TRUE WHERE contact_method_id = $1`, m.ID)

	wants("an email of their own", u.SendCheckCode(ctx, who("adder")), record.ErrOwnEmail)

	// The code, read out by the customer.
	wants("send", u.SendCheckCode(ctx, who("a")), nil)
	code := regexp.MustCompile(`\b[0-9]{8}\b`).FindString(mail.text)
	if mail.to != "first@example.test" || code == "" {
		t.Fatalf("mail to %q: %q", mail.to, mail.text)
	}
	wants("send again at once", u.SendCheckCode(ctx, who("a")), contact.ErrTooSoon)
	if p := page("a", false); p.Check == nil || p.Check.Status != record.Sent || p.Email != "f***@example.test" {
		t.Fatalf("waiting for the code: %+v", p)
	}
	wants("wrong code", u.ConfirmCode(ctx, who("a"), "00000000"), record.ErrWrong)
	wants("a colleague's code", u.ConfirmCode(ctx, who("b"), code), record.ErrWrong)
	if other.calls != 0 {
		t.Fatal("other services were asked before the check passed")
	}
	wants("right code", u.ConfirmCode(ctx, who("a"), code), nil)
	p := page("a", true)
	if p.Record.Name != "Testname Person" || !p.Record.FraudHidden || strings.Join(p.Record.Missing, ",") != "payments" || other.accounts != 1 {
		t.Fatalf("page %+v, accounts %d", p.Record, other.accounts)
	}
	page("b", false) // the check is for one member of staff
	if _, err := u.Page(ctx, contactUC.Who{TenantID: uuid.NewString(), CustomerID: customer, Actor: "a"}, false); !errors.Is(err, contact.ErrNotFound) {
		t.Fatalf("another tenant: %v", err)
	}
	wants("the code again", u.ConfirmCode(ctx, who("a"), code), record.ErrWrong)
	page("a", true)

	// A change to a line goes out on that check, and on nobody else's.
	ask := func(staff, kind string, edit func(*record.LineRequest)) error {
		r := record.LineRequest{RequestKey: "k", SIMID: "s", Kind: kind, Reason: "customer asked", CheckID: "made up", Actor: "made up"}
		if edit != nil {
			edit(&r)
		}
		return u.ChangeLine(ctx, who(staff), r)
	}
	wants("lines not set up", ask("a", record.LineSuspend, nil), record.ErrLineService)
	svc := &lines{plan: record.LinePlan{Plan: &record.Plan{ID: "sub"}, NewPlan: &record.NewPlan{PlanName: "Big", Monthly: 3000, CurrencyCode: "USD"}}}
	u.SetLines(svc)
	wants("without a check", ask("b", record.LineSuspend, nil), record.ErrNotOpen)
	if _, err := u.LineQuote(ctx, who("b"), "s", "", ""); !errors.Is(err, record.ErrNotOpen) {
		t.Fatalf("a quote without a check: %v", err)
	}
	if _, err := u.LineUsage(ctx, who("b"), "s"); !errors.Is(err, record.ErrNotOpen) {
		t.Fatalf("usage without a check: %v", err)
	}
	if _, err := u.ESIMCode(ctx, who("b"), "s"); !errors.Is(err, record.ErrNotOpen) {
		t.Errorf("eSIM code without a check: %v", err)
	}
	if got, err := u.LineUsage(ctx, who("a"), "s"); err != nil || len(got.Allowances) != 1 {
		t.Fatalf("usage: %+v, %v", got, err)
	}
	wants("closing without a check", u.CloseLineAction(ctx, who("b"), "x", "looked at it"), record.ErrNotOpen)
	wants("no reason", ask("a", record.LineSuspend, func(r *record.LineRequest) { r.Reason = " " }), record.ErrInvalid)
	toPlan := func(price int64) func(*record.LineRequest) {
		return func(r *record.LineRequest) {
			r.ProductID, r.PriceRuleID, r.ToldMonthly, r.ToldCurrency = "p", "r", price, "USD"
		}
	}
	wants("another price than the customer was told", ask("a", record.LineChangePlan, toPlan(2500)), record.ErrLineChange)
	if len(svc.sent) != 0 {
		t.Fatalf("sent %+v", svc.sent)
	}
	wants("plan change", ask("a", record.LineChangePlan, toPlan(3000)), nil)
	if r := svc.sent[0]; r.PlanName != "Big" || r.SubscriptionID != "sub" || r.CheckID != p.Check.ID || r.CheckMethod != record.ByEmailCode || r.Actor != "a" {
		t.Fatalf("sent %+v", r)
	}
	svc.plan.MissedPayment = true
	wants("resume before paying", ask("a", record.LineResume, nil), record.ErrLineChange)
	svc.plan = record.LinePlan{}
	wants("plan change without a plan in billing", ask("a", record.LineChangePlan, toPlan(3000)), record.ErrLineChange)
	wants("suspend without a plan in billing", ask("a", record.LineSuspend, nil), nil)

	// A SIM card goes to an address of the customer, on the same check.
	home, err := contacts.SaveAddress(ctx, who("a"), contact.AddressInput{Type: "BUSINESS", Line1: "1 Test St", City: "New York", State: "NY",
		PostalCode: "10010", CountryCode: "US"}, contactUC.Replaced{})
	wants("add an address", err, nil)
	box := record.ShipmentRequest{RequestKey: "k", AddressID: home.ID, Reason: "lost the old card"}
	wants("sending not set up", u.SendSIM(ctx, who("a"), box), record.ErrLineService)
	u.SetShipments(svc)
	wants("sending without a check", u.SendSIM(ctx, who("b"), box), record.ErrNotOpen)
	elsewhereTo := box
	elsewhereTo.AddressID = uuid.NewString()
	wants("an address that is not theirs", u.SendSIM(ctx, who("a"), elsewhereTo), record.ErrNoAddress)
	wants("send a SIM", u.SendSIM(ctx, who("a"), box), nil)
	if svc.box == nil || svc.box.Area != "NY 10010 US" || svc.box.Reason != record.ByEmailCode {
		t.Fatalf("asked for %+v", svc.box)
	}
	label, err := u.ShippingLabel(ctx, who("packer"), "parcel")
	if err != nil || label.Name != "Testname Person" || label.Line1 != "1 Test St" || label.City != "New York" || label.PostalCode != "10010" {
		t.Fatalf("label %+v, %v", label, err)
	}
	svc.box.Status = "SENT"
	_, err = u.ShippingLabel(ctx, who("packer"), "parcel")
	wants("the address of a parcel already sent", err, record.ErrNotToPack)

	wants("close", u.Close(ctx, who("a")), nil)
	page("a", false)

	// The line PIN, and a request kept back because of a confidential hold.
	hash, _ := bcrypt.GenerateFromPassword([]byte("482913"), bcrypt.MinCost)
	line := func(number string) (id string) {
		if err := pool.QueryRow(ctx, `INSERT INTO customer.line_protections (tenant_id, brand_id, account_id, msisdn, pin_hash, pin_set_at, pin_set_by) VALUES ($1, $2, $3, $4, $5, NOW(), 'setter')
			RETURNING protection_id::text`, tenant, uuid.NewString(), acct, number, string(hash)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO customer.protection_requests (tenant_id, protection_id, request_type, msisdn, answered_code, reason) VALUES ($1, $2, 'PORT_OUT', $3, 'HOLD', 'TEST')`, tenant, id, number)
		return id
	}
	line("16465550100")
	held := line("16465550101")
	exec(`INSERT INTO customer.line_alert_holds (tenant_id, protection_id, placed_at, placed_by) VALUES ($1, $2, NOW(), 'x')`, tenant, held)
	wants("a PIN of their own", u.ConfirmPIN(ctx, who("setter"), "482913"), record.ErrNoPIN)
	wants("wrong PIN", u.ConfirmPIN(ctx, who("b"), "111111"), record.ErrWrong)
	wants("right PIN", u.ConfirmPIN(ctx, who("b"), "482913"), nil)
	if p := page("b", true); len(p.Record.Requests) != 1 || p.Record.Requests[0].MSISDN != "16465550100" {
		t.Fatalf("requests %+v", p.Record.Requests)
	}

	// Without the customer: a permission and a reason. Checks end by themselves.
	wants("not allowed", u.OpenWithout(ctx, who("c"), false, "billing query"), record.ErrNotAllowed)
	wants("no reason", u.OpenWithout(ctx, who("c"), true, " "), record.ErrInvalid)
	wants("with a reason", u.OpenWithout(ctx, who("c"), true, "billing query"), nil)
	page("c", true)
	wants("a new SIM without the customer", ask("c", record.LineChangeSIM, nil), record.ErrNeedsCustomer)
	wants("a SIM card without the customer", u.SendSIM(ctx, who("c"), box), record.ErrNeedsCustomer)
	wants("suspend without the customer", ask("c", record.LineSuspend, nil), nil)
	exec(`UPDATE customer.identity_checks SET open_until = NOW() - interval '1 second' WHERE tenant_id = $1 AND staff = 'c'`, tenant)
	page("c", false)

	// A new email proves nothing for 30 days.
	n, err := contacts.SaveMethod(ctx, who("a"), "EMAIL", "second@example.test", contactUC.Replaced{ID: m.ID, Version: m.Version})
	wants("replace email", err, nil)
	exec(`UPDATE customer.contact_methods SET is_verified = TRUE WHERE contact_method_id = $1`, n.ID)
	wants("a new email", u.SendCheckCode(ctx, who("d")), record.ErrNewEmail)

	// Two wrong so far. Five stop everyone, also the right PIN.
	for range 3 {
		wants("wrong PIN", u.ConfirmPIN(ctx, who("d"), "111111"), record.ErrWrong)
	}
	wants("locked", u.ConfirmPIN(ctx, who("e"), "482913"), record.ErrLocked)

	var views int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM customer.record_views WHERE tenant_id = $1`, tenant).Scan(&views); err != nil || views != 4 {
		t.Errorf("%d views logged, %v", views, err)
	}
	for _, q := range []string{`DELETE FROM customer.record_views WHERE tenant_id = $1`, `DELETE FROM customer.identity_checks WHERE tenant_id = $1`} {
		if _, err := pool.Exec(ctx, q, tenant); err == nil {
			t.Error("the log could be deleted")
		}
	}
}
