package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"regexp"
	"strings"
	"testing"
	"time"
	"zoikonex/customer-account/internal/domain/consent"
	consentUC "zoikonex/customer-account/internal/usecase/consent"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	"zoikonex/customer-account/internal/usecase/facts"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/mailer"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	dom "zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/repository/postgres"
	uc "zoikonex/customer-account/internal/usecase/message"
)

// post is a customer with a confirmed email, a brand and a mail server that
// answers what the test says.
type post struct {
	*uc.Usecase
	t                      *testing.T
	pool                   *pgxpool.Pool
	ctx                    context.Context
	now                    time.Time
	tenant, brand, account string
	customer, party        string
	sent                   []mailer.Message
	answer                 error
	erased, noVault        bool
	bill                   error // what billing answers
}

func (p *post) SendMessage(_ context.Context, m mailer.Message) error {
	p.sent = append(p.sent, m)
	return p.answer
}

func (p *post) Read(_ context.Context, _, _, purpose string) (map[string]string, error) {
	switch {
	case purpose != piivault.PurposeServiceMessage:
		return nil, fmt.Errorf("purpose %q", purpose)
	case p.erased:
		return nil, piivault.ErrErased
	case p.noVault:
		return nil, piivault.ErrUnavailable
	}
	return map[string]string{"email": "customer@example.test"}, nil
}

func (p *post) PDF(_ context.Context, tenant, id string) ([]byte, error) {
	return []byte("%PDF- " + tenant + id), p.bill
}

func (p *post) CreditNotePDF(_ context.Context, tenant, id, note string) ([]byte, error) {
	return []byte("%PDF- " + tenant + id + note), p.bill
}

func (p *post) must(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *post) refused(err, want error) {
	p.t.Helper()
	if !errors.Is(err, want) {
		p.t.Fatalf("got %v, want %v", err, want)
	}
}

func (p *post) exec(sql string, args ...any) {
	p.t.Helper()
	_, err := p.pool.Exec(p.ctx, sql, args...)
	p.must(err)
}

func newPost(t *testing.T) *post {
	t.Helper()
	pool := postgres.TestPool(t)
	p := &post{t: t, pool: pool, ctx: context.Background(), tenant: uuid.NewString(), brand: uuid.NewString(), now: time.Now().UTC().Truncate(time.Second)}
	p.account = postgres.SeedAccount(t, pool, p.tenant, p.brand, "ACC-MSG", "10010")
	t.Cleanup(func() {
		for _, table := range []string{"message_attempts", "messages", "message_templates", "message_settings", "contact_methods", "safe_connections_cases"} {
			_, _ = pool.Exec(context.Background(), `DELETE FROM customer.`+table+` WHERE tenant_id = $1`, p.tenant)
		}
	})
	p.must(pool.QueryRow(p.ctx, `SELECT c.customer_id::text, c.party_id::text FROM customer.accounts a JOIN customer.customers c USING (customer_id)
		WHERE a.account_id = $1`, p.account).Scan(&p.customer, &p.party))
	p.exec(`INSERT INTO customer.contact_methods (party_id, tenant_id, contact_type, pii_token, masked_value, is_verified)
		VALUES ($1, $2, 'EMAIL', gen_random_uuid(), 'c***@example.test', TRUE)`, p.party, p.tenant)
	p.Usecase = uc.New(uc.Deps{Repo: postgres.NewMessageRepository(pool), Vault: p, Mail: p, Bills: p, Evidence: &memLedger{},
		Outbox: postgres.NewOutboxRepository(pool), Tx: postgres.NewTxManager(pool), Now: func() time.Time { return p.now }})
	return p
}

func (p *post) who(name string) uc.Who {
	return uc.Who{TenantID: p.tenant, Actor: name, Email: name + "@example.test"}
}

func (p *post) settings(version int, address string, second bool) *dom.Settings {
	p.t.Helper()
	s, err := p.SaveSettings(p.ctx, dom.Settings{TenantID: p.tenant, BrandID: p.brand, SenderName: "Brand Mobile", ReplyAddress: address,
		Locale: "en-US", SecondPerson: second, UpdatedBy: "owner", Reason: "test", Version: version})
	p.must(err)
	return s
}

func (p *post) confirm() {
	p.t.Helper()
	p.must(p.SendCode(p.ctx, p.tenant, p.brand))
	code := regexp.MustCompile(`\b[0-9]{8}\b`).FindString(p.sent[len(p.sent)-1].Text)
	_, err := p.Verify(p.ctx, p.who("owner"), p.brand, code)
	p.must(err)
}

func (p *post) draft(body string) *dom.Template {
	p.t.Helper()
	t, err := p.AddTemplate(p.ctx, dom.Template{TenantID: p.tenant, BrandID: p.brand, Kind: dom.PaymentWarning, Locale: "en-US",
		Subject: "{{brand_name}}: your bill", Body: body, CreatedBy: "writer"})
	p.must(err)
	return t
}

const warning = "Bill {{invoice_number}}: we have not received {{amount_due}}. We may suspend your line on {{suspend_on}}."

func (p *post) approved(body string) *dom.Template {
	p.t.Helper()
	t := p.draft(body)
	_, err := p.Test(p.ctx, p.who("writer"), t.ID)
	p.must(err)
	t, err = p.Approve(p.ctx, p.who("approver"), t.ID, "")
	p.must(err)
	return t
}

func (p *post) ask(ref, suspendOn string) *dom.Message {
	p.t.Helper()
	f := dom.Example()
	f.SuspendOn = suspendOn
	m, err := p.Request(p.ctx, dom.Message{TenantID: p.tenant, BrandID: p.brand, AccountID: p.account, Kind: dom.PaymentWarning, Reference: ref,
		Facts: f, RequestedBy: "dunning"})
	p.must(err)
	return m
}

func (p *post) work() { p.t.Helper(); p.must(p.Work(p.ctx, slog.New(slog.DiscardHandler))) }

// want compares a message's status, reason and tries in one line.
func (p *post) want(id, want string) *uc.Detail {
	p.t.Helper()
	d, err := p.Message(p.ctx, p.tenant, id)
	p.must(err)
	got := d.Status + " " + d.Reason
	for _, a := range d.Tries {
		got += " " + a.Outcome
	}
	if strings.TrimSpace(got) != want {
		p.t.Fatalf("%q, want %q", got, want)
	}
	return d
}

func TestMessageSenderMustBeConfirmed(t *testing.T) {
	p := newPost(t)
	s := p.settings(0, "help@brand.test", true)
	if s.Ready() || s.EvidenceID == "" {
		t.Fatalf("%+v", s)
	}
	_, err := p.SaveSettings(p.ctx, *s)
	p.must(err)
	_, err = p.SaveSettings(p.ctx, *s) // read before the last change
	p.refused(err, dom.ErrConflict)

	p.must(p.SendCode(p.ctx, p.tenant, p.brand))
	if m := p.sent[0]; m.To != "help@brand.test" || m.FromName != "Brand Mobile" || m.ReplyTo != "help@brand.test" || m.FromAddress != "" {
		t.Fatalf("code email %+v", m)
	}
	p.refused(p.SendCode(p.ctx, p.tenant, p.brand), dom.ErrTooSoon)
	for range 5 {
		_, err = p.Verify(p.ctx, p.who("owner"), p.brand, "nope")
		p.refused(err, dom.ErrWrongCode)
	}
	code := regexp.MustCompile(`\b[0-9]{8}\b`).FindString(p.sent[0].Text)
	_, err = p.Verify(p.ctx, p.who("owner"), p.brand, code)
	p.refused(err, dom.ErrWrongCode) // used up
	p.now = p.now.Add(2 * time.Minute)
	p.confirm()

	s, err = p.Settings(p.ctx, p.tenant, p.brand)
	p.must(err)
	if !s.Ready() {
		t.Fatal("not confirmed")
	}
	if s = p.settings(s.Version, "help@brand.test", false); !s.Ready() {
		t.Error("the same address lost its proof")
	}
	if s = p.settings(s.Version, "other@brand.test", false); s.Ready() {
		t.Error("a new address needs a new proof")
	}
	if m := p.ask("r", "2027-01-08"); m.Status != dom.NotSent || m.Reason != dom.SenderNotReady {
		t.Errorf("%+v", m)
	}
}

func TestMessageWordingIsTestedAndApproved(t *testing.T) {
	p := newPost(t)
	s := p.settings(0, "help@brand.test", true)
	d := p.draft(warning)
	_, err := p.Test(p.ctx, p.who("writer"), d.ID)
	p.refused(err, dom.ErrNotReady)
	p.confirm()
	_, err = p.Approve(p.ctx, p.who("approver"), d.ID, "")
	p.refused(err, dom.ErrConflict) // not tested
	_, err = p.Test(p.ctx, p.who("writer"), d.ID)
	p.must(err)
	if m := p.sent[len(p.sent)-1]; m.To != "writer@example.test" || m.Subject != "[Test] Brand Mobile: your bill" {
		t.Fatalf("test email %+v", m)
	}
	_, err = p.Approve(p.ctx, p.who("writer"), d.ID, "")
	p.refused(err, dom.ErrSecondPerson)
	admin := p.who("writer")
	admin.SuperAdmin = true
	first, err := p.Approve(p.ctx, admin, d.ID, "")
	p.must(err)
	if first.Status != dom.Approved || first.EvidenceID == "" {
		t.Fatalf("%+v", first)
	}
	if _, err := p.pool.Exec(p.ctx, `UPDATE customer.message_templates SET body = 'x' WHERE template_id = $1`, d.ID); err == nil {
		t.Error("approved wording could be changed")
	}

	second := p.approved(warning + " Please pay.")
	old, _, err := p.Preview(p.ctx, p.tenant, first.ID)
	p.must(err)
	if old.Status != dom.Replaced || second.Version != 2 {
		t.Errorf("old %s, new version %d", old.Status, second.Version)
	}
	_, _, err = p.Preview(p.ctx, uuid.NewString(), second.ID)
	p.refused(err, dom.ErrNotFound) // another tenant

	s, err = p.Settings(p.ctx, p.tenant, p.brand)
	p.must(err)
	p.settings(s.Version, "help@brand.test", false) // the tenant lets one person approve
	third := p.draft(warning)
	_, err = p.Test(p.ctx, p.who("writer"), third.ID)
	p.must(err)
	_, err = p.Approve(p.ctx, p.who("writer"), third.ID, "")
	p.must(err)
	_, err = p.Withdraw(p.ctx, p.who("writer"), third.ID, "wrong date")
	p.must(err)
	if m := p.ask("r", "2027-01-08"); m.Status != dom.NotSent || m.Reason != dom.NoTemplate {
		t.Errorf("sent without a wording: %+v", m)
	}
}

func TestMessageIsSentOnceAndLogged(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", true)
	p.confirm()
	early := p.ask("early", "2027-01-08")
	p.want(early.ID, "NOT_SENT NO_APPROVED_WORDING")
	w := p.approved(warning)
	p.sent = nil

	p.ask("early", "2027-01-09") // asked again: now it can go, with today's date
	p.ask("early", "2027-01-09")
	p.work()
	p.work()
	if m := p.ask("early", "2027-02-01"); m.Status != dom.Accepted || m.AcceptedAt == nil {
		t.Fatalf("%+v", m)
	}
	if len(p.sent) != 1 || p.sent[0].To != "customer@example.test" || !strings.Contains(p.sent[0].Text, "January 9, 2027") {
		t.Fatalf("sent %+v", p.sent)
	}
	d := p.want(early.ID, "ACCEPTED  ACCEPTED")
	if d.TemplateID != w.ID || d.Text.Body != p.sent[0].Text || d.Recipient != "c***@example.test" || d.ProviderRef != p.sent[0].MessageID {
		t.Errorf("log %+v", d)
	}
	_, err := p.Request(p.ctx, dom.Message{TenantID: p.tenant, BrandID: p.brand, AccountID: p.account, Kind: dom.LineRestored, Reference: "early", Facts: dom.Example(), RequestedBy: "x"})
	p.refused(err, dom.ErrConflict)
	_, err = p.Request(p.ctx, dom.Message{TenantID: uuid.NewString(), BrandID: p.brand, AccountID: p.account, Kind: dom.LineRestored, Reference: "o", Facts: dom.Example(), RequestedBy: "x"})
	p.refused(err, dom.ErrNotFound)

	// The customer says it never came.
	_, err = p.Resend(p.ctx, p.who("agent"), early.ID, "customer called")
	p.must(err)
	p.work()
	d = p.want(early.ID, "ACCEPTED  ACCEPTED ACCEPTED")
	if len(p.sent) != 2 || d.Tries[0].ResentBy != "" || d.Tries[1].ResentBy != "agent" || p.sent[0].MessageID == p.sent[1].MessageID {
		t.Errorf("resend %+v", d.Tries)
	}
	var events int
	p.must(p.pool.QueryRow(p.ctx, `SELECT COUNT(*) FROM customer.outbox WHERE aggregate_id = $1 AND event_type LIKE 'customer.message.%'
		AND payload_json->>'tenant_id' = $2 AND payload_json::text NOT LIKE '%customer@example.test%'`, early.ID, p.tenant).Scan(&events))
	if events != 3 {
		t.Errorf("%d events, want accepted, resent, accepted", events)
	}
}

func TestMessageUsesTheCustomersLanguage(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", true)
	p.confirm()
	p.approved(warning)
	u := consentUC.New(postgres.NewConsentRepository(p.pool), postgres.NewContactRepository(p.pool), nil,
		facts.Recorder{Evidence: &memLedger{}, Outbox: postgres.NewOutboxRepository(p.pool), Now: time.Now}, postgres.NewTxManager(p.pool))
	who := contactUC.Who{TenantID: p.tenant, CustomerID: p.customer, Actor: "agent"}
	p.refused(u.SetLanguage(p.ctx, who, "Spanish"), consent.ErrInvalid)
	p.must(u.SetLanguage(p.ctx, who, "es-US"))
	if v, err := u.View(p.ctx, who); err != nil || v.Language != "es-US" {
		t.Fatalf("%+v, %v", v, err)
	}
	last := func(ref string) string {
		p.sent = nil
		p.ask(ref, "2027-01-08")
		p.work()
		if len(p.sent) != 1 {
			t.Fatalf("%s: sent %+v", ref, p.sent)
		}
		return p.sent[0].Text
	}
	if s := last("not written in Spanish yet"); !strings.Contains(s, "January 8, 2027") {
		t.Errorf("%q", s)
	}
	es, err := p.AddTemplate(p.ctx, dom.Template{TenantID: p.tenant, BrandID: p.brand, Kind: dom.PaymentWarning, Locale: "es-US",
		Subject: "{{brand_name}}: su factura", Body: "Factura {{invoice_number}}: faltan {{amount_due}}. Podemos suspender su línea el {{suspend_on}}.", CreatedBy: "writer"})
	p.must(err)
	_, err = p.Test(p.ctx, p.who("writer"), es.ID)
	p.must(err)
	_, err = p.Approve(p.ctx, p.who("approver"), es.ID, "")
	p.must(err)
	if s := last("Spanish"); !strings.Contains(s, "su línea el 2027-01-08") {
		t.Errorf("%q", s)
	}
}

func TestMessageFailures(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", true)
	p.confirm()
	p.approved(warning)

	p.noVault = true
	a := p.ask("a", "2027-01-08").ID
	p.work()
	p.want(a, "QUEUED CONTACT_DETAILS_UNAVAILABLE RETRY")
	p.noVault, p.answer = false, errors.New("dial")
	p.work() // not due yet
	for range 4 {
		p.now = p.now.Add(7 * time.Hour)
		p.work()
	}
	p.want(a, "FAILED MAIL_SERVER_UNREACHABLE RETRY RETRY RETRY RETRY FAILED")
	p.answer = nil
	p.ask("a", "2027-01-20") // an event never revives it, a person does
	p.work()
	_, err := p.Resend(p.ctx, p.who("agent"), a, "")
	p.refused(err, dom.ErrInvalid)
	_, err = p.Resend(p.ctx, p.who("agent"), a, "server is back")
	p.must(err)
	p.work()
	if d := p.want(a, "ACCEPTED  RETRY RETRY RETRY RETRY FAILED ACCEPTED"); !strings.Contains(d.Text.Body, "January 20, 2027") {
		t.Errorf("an old date was sent: %q", d.Text.Body)
	}

	p.answer = fmt.Errorf("%w: %w", mailer.ErrRefused, &textproto.Error{Code: 550, Msg: "customer@example.test unknown"})
	b := p.ask("b", "2027-01-08").ID
	p.work()
	p.want(b, "FAILED MAIL_SERVER_ANSWERED_550 FAILED")

	p.answer = mailer.ErrOutcomeUnknown
	c := p.ask("c", "2027-01-08").ID
	p.work()
	p.want(c, "UNKNOWN NO_ANSWER_FROM_MAIL_SERVER UNKNOWN")

	// The server stopped in the middle of sending.
	p.answer = nil
	d := p.ask("d", "2027-01-08").ID
	p.exec(`UPDATE customer.messages SET status = 'SENDING', claimed_at = $2 WHERE message_id = $1`, d, p.now.Add(-time.Hour))
	n := len(p.sent)
	p.work()
	p.want(d, "UNKNOWN INTERRUPTED_WHILE_SENDING UNKNOWN")
	if len(p.sent) != n {
		t.Error("an interrupted message was sent again by itself")
	}
}

// A bill's email carries its PDF or does not leave.
func TestBillIsEmailedWithItsPDF(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", false)
	p.confirm()
	w, err := p.AddTemplate(p.ctx, dom.Template{TenantID: p.tenant, BrandID: p.brand, Kind: dom.BillReady, Locale: "en-US",
		Subject: "{{brand_name}}: bill {{invoice_number}}", Body: "{{bill_total}} is due on {{due_on}}.", CreatedBy: "writer"})
	p.must(err)
	_, err = p.Test(p.ctx, p.who("writer"), w.ID)
	p.must(err)
	_, err = p.Approve(p.ctx, p.who("writer"), w.ID, "")
	p.must(err)
	p.sent = nil

	ask := func(ref, bill string) (*dom.Message, error) {
		f := dom.Example()
		f.BillID = bill
		return p.Request(p.ctx, dom.Message{TenantID: p.tenant, BrandID: p.brand, AccountID: p.account, Kind: dom.BillReady, Reference: ref, Facts: f, RequestedBy: "billing"})
	}
	_, err = ask("no bill", "")
	p.refused(err, dom.ErrInvalid)

	id := uuid.NewString()
	p.bill = errors.New("billing is down")
	m, err := ask("a", id)
	p.must(err)
	p.work()
	p.want(m.ID, "QUEUED BILL_PDF_UNAVAILABLE RETRY")
	if len(p.sent) != 0 {
		t.Fatal("sent without the bill")
	}
	p.bill, p.now = nil, p.now.Add(time.Hour)
	p.work()
	if d := p.want(m.ID, "ACCEPTED  RETRY ACCEPTED"); d.Text.Body != "USD 25.00 is due on January 1, 2027." {
		t.Errorf("%q", d.Text.Body)
	}
	if a := p.sent[0].Attachment; a == nil || a.Name != "EXAMPLE-0001.pdf" || string(a.Body) != "%PDF- "+p.tenant+id {
		t.Errorf("attachment %+v", a)
	}

	p.bill = dom.ErrNotFound // cancelled since
	m, err = ask("b", uuid.NewString())
	p.must(err)
	p.work()
	p.want(m.ID, "NOT_SENT BILL_NOT_AVAILABLE NOT_SENT")
}

func TestCreditNoteIsEmailedWithItsPDF(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", false)
	p.confirm()
	w, err := p.AddTemplate(p.ctx, dom.Template{TenantID: p.tenant, BrandID: p.brand, Kind: dom.CreditNote, Locale: "en-US",
		Subject: "{{brand_name}}: credit note {{note_number}}", Body: "{{credit_total}} off bill {{invoice_number}}.", CreatedBy: "writer"})
	p.must(err)
	_, err = p.Test(p.ctx, p.who("writer"), w.ID)
	p.must(err)
	_, err = p.Approve(p.ctx, p.who("writer"), w.ID, "")
	p.must(err)
	p.sent = nil
	ask := func(note string) (*dom.Message, error) {
		f := dom.Example()
		f.BillID, f.NoteID = uuid.NewString(), note
		return p.Request(p.ctx, dom.Message{TenantID: p.tenant, BrandID: p.brand, AccountID: p.account, Kind: dom.CreditNote, Reference: "r" + note, Facts: f, RequestedBy: "billing"})
	}
	_, err = ask("")
	p.refused(err, dom.ErrInvalid)
	id := uuid.NewString()
	m, err := ask(id)
	p.must(err)
	p.work()
	if d := p.want(m.ID, "ACCEPTED  ACCEPTED"); d.Text.Body != "USD 25.00 off bill EXAMPLE-0001." {
		t.Errorf("%q", d.Text.Body)
	}
	if a := p.sent[0].Attachment; a == nil || a.Name != "EXAMPLE-CN-0001.pdf" || !strings.HasSuffix(string(a.Body), id) {
		t.Errorf("attachment %+v", a)
	}
}

func TestMessageIsWithheld(t *testing.T) {
	p := newPost(t)
	p.settings(0, "help@brand.test", true)
	p.confirm()
	p.approved(warning)
	p.sent = nil
	queued := p.ask("queued", "2027-01-08").ID
	p.exec(`INSERT INTO customer.safe_connections_cases (tenant_id, account_id, status, received_at, completed_at, due_at, dispose_after, handled_by)
		VALUES ($1, $2, 'COMPLETE', now(), now(), now() + interval '2 days', now() + interval '90 days', 't')`, p.tenant, p.account)
	p.work()
	p.want(queued, "NOT_SENT UNDER_REVIEW NOT_SENT")
	p.exec(`DELETE FROM customer.safe_connections_cases WHERE tenant_id = $1`, p.tenant)

	// A hold on one line's alerts holds the account's messages too.
	p.exec(`INSERT INTO customer.line_protections (protection_id, tenant_id, brand_id, account_id, msisdn) VALUES ($1, $1, $2, $3, '12025550123')`, p.tenant, p.brand, p.account)
	p.exec(`INSERT INTO customer.line_alert_holds (tenant_id, protection_id, placed_at, placed_by) VALUES ($1, $1, now(), 't')`, p.tenant)
	if m := p.ask("hold", "2027-01-08"); m.Reason != dom.UnderReview {
		t.Errorf("%+v", m)
	}
	p.exec(`DELETE FROM customer.line_alert_holds WHERE tenant_id = $1`, p.tenant)

	p.exec(`UPDATE customer.contact_methods SET is_verified = FALSE WHERE party_id = $1`, p.party)
	if m := p.ask("unverified", "2027-01-08"); m.Reason != dom.NoVerifiedEmail {
		t.Errorf("%+v", m)
	}
	p.exec(`UPDATE customer.contact_methods SET is_verified = TRUE WHERE party_id = $1`, p.party)
	p.erased = true
	gone := p.ask("gone", "2027-01-08").ID
	p.work()
	p.want(gone, "NOT_SENT CUSTOMER_ERASED NOT_SENT")
	if len(p.sent) != 0 {
		t.Fatalf("sent %+v", p.sent)
	}
}
