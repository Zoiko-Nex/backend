package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/domain/record"
	dom "zoikonex/customer-account/internal/domain/ticket"
	"zoikonex/customer-account/internal/repository/postgres"
	"zoikonex/customer-account/internal/usecase/facts"
	uc "zoikonex/customer-account/internal/usecase/ticket"
)

const someLine, someOrder = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

type owns struct{ missing []string }

func (o *owns) Fill(_ context.Context, _, _ string, _ []string, _ bool, r *record.Record) {
	if r.Missing = o.missing; r.Missing == nil {
		r.Lines, r.Orders = []record.Line{{SIMID: someLine, MSISDN: "15125550100"}}, []record.Order{{ID: someOrder}}
	}
}

// desk is a support desk on top of a brand that can send email.
type desk struct {
	*post
	*uc.Usecase
	owns owns
}

func newDesk(t *testing.T) *desk {
	d := &desk{post: newPost(t)}
	d.Usecase = uc.New(uc.Deps{Repo: postgres.NewTicketRepository(d.pool), Checks: postgres.NewRecordRepository(d.pool), Messages: d.post.Usecase,
		Elsewhere: &d.owns, Tx: postgres.NewTxManager(d.pool), Facts: facts.Recorder{Evidence: &memLedger{},
			Outbox: postgres.NewOutboxRepository(d.pool), Now: func() time.Time { return d.now }}})
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = d.pool.Exec(ctx, `ALTER TABLE customer.ticket_entries DISABLE TRIGGER trg_ticket_entry_fixed`)
		for _, table := range []string{"ticket_entries", "tickets", "ticket_settings"} {
			_, _ = d.pool.Exec(ctx, `DELETE FROM customer.`+table+` WHERE tenant_id = $1`, d.tenant)
		}
		_, _ = d.pool.Exec(ctx, `ALTER TABLE customer.ticket_entries ENABLE TRIGGER trg_ticket_entry_fixed`)
	})
	return d
}

func (d *desk) staff(name string) uc.Who {
	return uc.Who{TenantID: d.tenant, Actor: name + "@brand.test", Manager: name == "manager"}
}

func (d *desk) opening(key, customer string) uc.Opening {
	return uc.Opening{Ticket: dom.Ticket{BrandID: d.brand, RequestKey: key, CustomerID: customer, Channel: "PHONE", Category: "BILL", Priority: "HIGH",
		Subject: "Bill is too high"}, Body: "Asks about roaming calls", Protected: customer != ""}
}

func (d *desk) open(key, customer string) *uc.Detail {
	d.t.Helper()
	x, err := d.Open(d.ctx, d.staff("ann"), d.opening(key, customer))
	d.must(err)
	return x
}

func (d *desk) act(who, id string, a uc.Action) *uc.Detail {
	d.t.Helper()
	x, err := d.Act(d.ctx, d.staff(who), id, a)
	d.must(err)
	return x
}

func (d *desk) no(who, id string, a uc.Action, want error) {
	d.t.Helper()
	_, err := d.Act(d.ctx, d.staff(who), id, a)
	d.refused(err, want)
}

func (d *desk) passCheck(who string) {
	d.exec(`INSERT INTO customer.identity_checks (tenant_id, brand_id, customer_id, staff, method, status, open_until)
		VALUES ($1, $2, $3, $4, 'LINE_PIN', 'PASSED', $5)`, d.tenant, d.brand, d.customer, d.staff(who).Actor, d.now.Add(30*time.Minute))
}

func (d *desk) views() (n int) {
	d.must(d.pool.QueryRow(d.ctx, `SELECT COUNT(*) FROM customer.record_views WHERE tenant_id = $1`, d.tenant).Scan(&n))
	return n
}

func TestTicketProtectedWordsNeedTheCheck(t *testing.T) {
	d := newDesk(t)
	x := d.open("k1", d.customer)
	if x.Display != "T-1001" || x.Status != dom.Open || x.AnswerDue != nil || len(x.Entries) != 1 {
		t.Fatalf("%+v", x)
	}
	if e := x.Entries[0]; !e.Hidden || e.Body != "" || d.views() != 0 {
		t.Fatalf("shown without a check: %+v", e)
	}
	if again := d.open("k1", d.customer); again.ID != x.ID || len(again.Entries) != 1 {
		t.Fatal("asked twice, opened twice")
	}
	other := d.opening("k1", d.customer)
	other.Subject = "Something else"
	_, err := d.Open(d.ctx, d.staff("ann"), other)
	d.refused(err, dom.ErrConflict)

	d.no("ann", x.ID, uc.Action{Action: uc.Link, Line: someLine}, record.ErrNotOpen)
	d.passCheck("ann")
	x, err = d.Ticket(d.ctx, d.staff("ann"), x.ID)
	d.must(err)
	if x.CheckedUntil == nil || x.Entries[0].Body != "Asks about roaming calls" || d.views() != 1 {
		t.Fatalf("not shown after the check: %+v", x)
	}
	if bob, err := d.Ticket(d.ctx, d.staff("bob"), x.ID); err != nil || !bob.Entries[0].Hidden {
		t.Fatal("one person's check opened it for another", err)
	}
	x = d.act("ann", x.ID, uc.Action{Action: uc.Link, Line: someLine, Order: someOrder})
	if x.Line != "ends 0100" || x.LineID != someLine || x.OrderID != someOrder {
		t.Fatalf("%+v", x.Ticket)
	}
	d.no("ann", x.ID, uc.Action{Action: uc.Link, Line: uuid.NewString()}, dom.ErrInvalid)
	d.owns.missing = []string{"lines"}
	d.no("ann", x.ID, uc.Action{Action: uc.Link, Line: uuid.NewString()}, record.ErrLineService)

	// Another tenant sees nothing.
	_, err = d.Ticket(d.ctx, uc.Who{TenantID: uuid.NewString(), Actor: "ann@brand.test"}, x.ID)
	d.refused(err, dom.ErrNotFound)

	// A ticket without a customer keeps no protected words, and gets one later.
	loose := d.opening("k2", "")
	loose.Protected = true
	_, err = d.Open(d.ctx, d.staff("ann"), loose)
	d.refused(err, dom.ErrInvalid)
	y := d.open("k3", "")
	if y.Display != "T-1002" {
		t.Fatal(y.Display)
	}
	if y = d.act("ann", y.ID, uc.Action{Action: uc.Link, Customer: d.customer}); y.CustomerID != d.customer {
		t.Fatal("not linked")
	}
	d.no("ann", y.ID, uc.Action{Action: uc.Link, Customer: uuid.NewString()}, dom.ErrConflict)
	list, err := d.Tickets(d.ctx, d.tenant, dom.Filter{CustomerID: d.customer, Status: dom.OpenOnly, Limit: 10})
	d.must(err)
	if len(list) != 2 {
		t.Fatal(len(list))
	}
}

func TestTicketHandsAndStatus(t *testing.T) {
	d := newDesk(t)
	x := d.open("k1", d.customer)
	if x = d.act("ann", x.ID, uc.Action{Action: uc.Take}); x.Assignee != "ann@brand.test" || x.Status != dom.InProgress {
		t.Fatalf("%+v", x.Ticket)
	}
	d.no("bob", x.ID, uc.Action{Action: uc.Take}, dom.ErrConflict)
	d.no("bob", x.ID, uc.Action{Action: uc.Release}, uc.ErrManager)
	d.no("bob", x.ID, uc.Action{Action: uc.Assign, Assignee: "bob@brand.test"}, uc.ErrManager)
	d.no("manager", x.ID, uc.Action{Action: uc.Assign, Assignee: "Bob"}, dom.ErrInvalid)
	d.act("manager", x.ID, uc.Action{Action: uc.Assign, Assignee: "bob@brand.test"})
	d.act("bob", x.ID, uc.Action{Action: uc.Release})

	queue := "Bills"
	d.no("bob", x.ID, uc.Action{Action: uc.Place, Queue: &queue}, dom.ErrInvalid)
	s := dom.Settings{TenantID: d.tenant, BrandID: d.brand, Queues: []string{"Bills"}, Targets: map[string]dom.Target{"URGENT": {Answer: 10, Solve: 60}},
		Reason: "start", UpdatedBy: "manager"}
	saved, err := d.keep(s)
	d.must(err)
	_, err = d.keep(s) // saved from an old screen
	d.refused(err, dom.ErrConflict)
	s.Version, s.Reason = saved.Version, "again"
	if saved, err = d.keep(s); err != nil || saved.Version != 2 {
		t.Fatal(saved, err)
	}
	x = d.act("bob", x.ID, uc.Action{Action: uc.Place, Queue: &queue, Priority: "URGENT"})
	if x.Queue != "Bills" || !x.AnswerDue.Equal(x.CreatedAt.Add(10*time.Minute)) {
		t.Fatalf("%+v", x.Ticket)
	}
	list, err := d.Tickets(d.ctx, d.tenant, dom.Filter{BrandID: d.brand, Queue: "Bills", Unassigned: true, Number: 1001, Limit: 5})
	d.must(err)
	if len(list) != 1 {
		t.Fatal(len(list))
	}

	d.no("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.Solved}, dom.ErrInvalid) // says nothing
	x = d.act("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.Solved, Reason: "Explained the bill"})
	if x.SolvedAt == nil {
		t.Fatal("not solved")
	}
	// The customer calls again: it is open again.
	x, err = d.Write(d.ctx, d.staff("ann"), x.ID, dom.Entry{Kind: dom.FromCustomer, Channel: "PHONE", Body: "Still wrong", RequestKey: "e1"})
	d.must(err)
	if x.Status != dom.InProgress || x.SolvedAt != nil {
		t.Fatalf("%+v", x.Ticket)
	}
	d.act("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.Solved, Reason: "Credit given"})
	x = d.act("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.Closed})
	d.no("ann", x.ID, uc.Action{Action: uc.Take}, dom.ErrConflict)
	_, err = d.Write(d.ctx, d.staff("ann"), x.ID, dom.Entry{Kind: dom.Note, Body: "late", RequestKey: "e2"})
	d.refused(err, dom.ErrConflict)

	d.no("ann", x.ID, uc.Action{Action: uc.RemoveWords, Entry: x.Entries[0].ID, Reason: "wrong"}, uc.ErrManager)
	x = d.act("manager", x.ID, uc.Action{Action: uc.RemoveWords, Entry: x.Entries[0].ID, Reason: "A password was written"})
	if x.Entries[0].Body != dom.Removed || x.Entries[0].RemovedBy == "" {
		t.Fatalf("%+v", x.Entries[0])
	}
	if _, err := d.pool.Exec(d.ctx, `UPDATE customer.ticket_entries SET body = 'changed' WHERE entry_id = $1`, x.Entries[1].ID); err == nil {
		t.Fatal("an entry was changed")
	}
	if _, err := d.pool.Exec(d.ctx, `DELETE FROM customer.ticket_entries WHERE entry_id = $1`, x.Entries[1].ID); err == nil {
		t.Fatal("an entry was deleted")
	}
	var unknown int
	d.must(d.pool.QueryRow(d.ctx, `SELECT COUNT(*) FROM customer.outbox WHERE payload_json->>'tenant_id' = $1 AND (event_type LIKE '%unknown%'
		OR payload_json::text LIKE '%Still wrong%' OR payload_json::text LIKE '%roaming%')`, d.tenant).Scan(&unknown))
	if unknown != 0 {
		t.Fatal("an event has no name, or carries the words of a ticket")
	}
}

func (d *desk) keep(s dom.Settings) (*dom.Settings, error) {
	return d.Usecase.SaveSettings(d.ctx, s)
}

func TestTicketReplyIsEmailed(t *testing.T) {
	d := newDesk(t)
	x := d.open("k1", d.customer)
	reply := func(key string) (*uc.Detail, error) {
		return d.Write(d.ctx, d.staff("ann"), x.ID, dom.Entry{Kind: dom.Reply, Body: "We looked at it.\n\nIt is right.", RequestKey: key})
	}
	_, err := reply("r1")
	d.refused(err, dom.ErrConflict)
	if !strings.HasSuffix(err.Error(), message.SenderNotReady) {
		t.Fatal(err)
	}
	if now, err := d.Ticket(d.ctx, d.staff("ann"), x.ID); err != nil || len(now.Entries) != 1 || now.AnsweredAt != nil {
		t.Fatal("a reply that never left is on the ticket", err)
	}
	d.settings(0, "help@brand.test", false)
	d.confirm()
	bad := message.Template{TenantID: d.tenant, BrandID: d.brand, Kind: message.TicketReply, Locale: "en-US", Subject: "{{brand_name}} {{reply}}",
		Body: "{{ticket_number}}", CreatedBy: "w"}
	_, err = d.AddTemplate(d.ctx, bad)
	d.refused(err, message.ErrInvalid)
	bad.Subject, bad.Body = "{{brand_name}}: {{ticket_number}}", "{{reply}}"
	w, err := d.AddTemplate(d.ctx, bad)
	d.must(err)
	_, err = d.Test(d.ctx, d.who("w"), w.ID)
	d.must(err)
	_, err = d.Approve(d.ctx, d.who("w"), w.ID, "")
	d.must(err)

	x, err = reply("r2")
	d.must(err)
	if again, err := reply("r2"); err != nil || len(again.Entries) != 2 {
		t.Fatal("asked twice, answered twice", err)
	}
	if e := x.Entries[1]; x.AnsweredAt == nil || e.MessageStatus != message.Queued {
		t.Fatalf("%+v", e)
	}
	d.work()
	if last := d.sent[len(d.sent)-1]; last.Subject != "Brand Mobile: T-1001" || last.Text != "We looked at it.\n\nIt is right." {
		t.Fatalf("%+v", last)
	}
	// An email that failed is no answer.
	d.exec(`UPDATE customer.messages SET status = 'FAILED', reason = 'X' WHERE message_id = $1`, x.Entries[1].MessageID)
	if x, err = d.Ticket(d.ctx, d.staff("ann"), x.ID); err != nil || x.AnsweredAt != nil || x.Entries[1].MessageStatus != message.Failed {
		t.Fatalf("%+v %v", x, err)
	}
	// Erasing the customer takes the words out everywhere.
	d.must(postgres.NewContactRepository(d.pool).Clear(d.ctx, &contact.Holder{TenantID: d.tenant, CustomerID: d.customer, PartyID: d.party}, "p"))
	x, err = d.Ticket(d.ctx, d.staff("ann"), x.ID)
	d.must(err)
	m, err := d.Message(d.ctx, d.tenant, x.Entries[1].MessageID)
	d.must(err)
	if all, _ := json.Marshal([]any{x, m}); strings.Contains(string(all), "too high") || strings.Contains(string(all), "looked at it") || x.Entries[0].Body != dom.Erased {
		t.Fatalf("words left: %s", all)
	}
}

func TestTicketMissedTargets(t *testing.T) {
	d := newDesk(t)
	_, err := d.keep(dom.Settings{TenantID: d.tenant, BrandID: d.brand, Queues: []string{}, Reason: "r", UpdatedBy: "m",
		Targets: map[string]dom.Target{"HIGH": {Answer: 60, Solve: 120}}})
	d.must(err)
	x := d.open("k1", "")
	quiet := slog.New(slog.DiscardHandler)
	run := func(after time.Duration, escalations int) {
		t.Helper()
		d.now = d.now.Add(after)
		d.must(d.EscalateLate(d.ctx, quiet))
		x, err = d.Ticket(d.ctx, d.staff("ann"), x.ID)
		d.must(err)
		n := 0
		for _, e := range x.Entries {
			if e.Kind == dom.Escalated {
				n++
			}
		}
		if n != escalations {
			t.Fatalf("%d escalations, want %d", n, escalations)
		}
	}
	run(59*time.Minute, 0)
	run(2*time.Minute, 1)
	run(time.Minute, 1)
	d.act("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.Waiting})
	run(5*time.Hour, 1)
	d.act("ann", x.ID, uc.Action{Action: uc.SetStatus, Status: dom.InProgress})
	run(time.Minute, 1)
	run(2*time.Hour, 2)
	if !x.AnswerLate || !x.SolveLate || x.EscalatedAt == nil {
		t.Fatalf("%+v", x.Ticket)
	}
	list, err := d.Tickets(d.ctx, d.tenant, dom.Filter{Late: true, Limit: 5})
	d.must(err)
	if len(list) != 1 {
		t.Fatal(len(list))
	}
	d.no("ann", x.ID, uc.Action{Action: uc.Escalate}, dom.ErrInvalid)
	if !errors.Is(dom.ErrConflict, message.ErrConflict) {
		t.Fatal("tickets and messages answer with different errors")
	}
}
