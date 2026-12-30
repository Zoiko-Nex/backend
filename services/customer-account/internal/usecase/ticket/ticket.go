// Package ticket runs support tickets (closure item 16).
package ticket

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/domain/record"
	dom "zoikonex/customer-account/internal/domain/ticket"
	"zoikonex/customer-account/internal/repository/postgres"
	"zoikonex/customer-account/internal/usecase/facts"
)

// LateAlert marks a missed target, so a log-based alert can match it.
const LateAlert = "TICKET_TARGET_MISSED"

// Messages emails a reply. The message usecase implements it.
type Messages interface {
	Request(ctx context.Context, m message.Message) (*message.Message, error)
}

// Elsewhere reads a customer's lines and orders from the services that own them.
type Elsewhere interface {
	Fill(ctx context.Context, tenantID, customerID string, accounts []string, withFraud bool, r *record.Record)
}

type Deps struct {
	Repo      dom.Repository
	Checks    record.Repository // the identity checks of the customer page
	Messages  Messages
	Elsewhere Elsewhere // nil: no line or order can be linked
	Facts     facts.Recorder
	Tx        postgres.TxManager
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase { return &Usecase{Deps: d} }

type Who struct {
	TenantID, Actor string
	// Manager may give tickets to others and take words out.
	Manager bool
}

// ErrManager: the action needs the manage permission.
var ErrManager = errors.New("you may not do this: it needs the permission to manage tickets")

func (u *Usecase) now() time.Time { return u.Facts.Now().UTC() }

func (u *Usecase) record(ctx context.Context, t *dom.Ticket, name, actor string, more map[string]any) error {
	// No words of the ticket: the ledger can never forget them.
	more["ticket_id"], more["ticket_number"], more["customer_id"], more["category"] = t.ID, t.Display, t.CustomerID, t.Category
	more["priority"], more["queue"], more["status"], more["assignee"], more["actor"] = t.Priority, t.Queue, t.Status, t.Assignee, actor
	id, err := u.Facts.Record(ctx, "Ticket", t.ID, name, t.TenantID, t.BrandID, more)
	if err == nil {
		t.EvidenceID = id
	}
	return err
}

// ─── Settings ────────────────────────────────────────────────────────────────

func (u *Usecase) Settings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	return u.Repo.Settings(ctx, tenantID, brandID)
}

// SaveSettings holds for tickets opened, reopened or given another priority
// from now on.
func (u *Usecase) SaveSettings(ctx context.Context, s dom.Settings) (*dom.Settings, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		if s.EvidenceID, err = u.Facts.Record(ctx, "TicketSettings", s.BrandID, "TicketSettingsSaved", s.TenantID, s.BrandID, map[string]any{
			"queues": s.Queues, "targets": s.Targets, "actor": s.UpdatedBy, "reason": s.Reason, "previous_version": s.Version}); err != nil {
			return err
		}
		return u.Repo.SaveSettings(ctx, &s)
	})
	return &s, err
}

// ─── Opening and reading ─────────────────────────────────────────────────────

// Opening is a new ticket and what the customer said.
type Opening struct {
	dom.Ticket
	Body      string `json:"body"`
	Protected bool   `json:"protected"`
}

// Open makes a ticket. Asking again with the same key answers the first one.
func (u *Usecase) Open(ctx context.Context, who Who, in Opening) (*Detail, error) {
	now := u.now()
	t := dom.Ticket{ID: uuid.NewString(), TenantID: who.TenantID, BrandID: in.BrandID, RequestKey: in.RequestKey, CustomerID: in.CustomerID,
		Channel: in.Channel, Category: in.Category, Priority: in.Priority, Queue: in.Queue, Subject: in.Subject, Status: dom.Open,
		CreatedBy: who.Actor, CreatedAt: now}
	body, err := dom.Text("body", in.Body, dom.MaxText)
	if err != nil {
		return nil, err
	}
	if err := dom.Key(t.RequestKey); err != nil {
		return nil, err
	}
	switch old, err := u.Repo.ByKey(ctx, who.TenantID, t.RequestKey); {
	case err == nil && (old.Subject != strings.TrimSpace(t.Subject) || old.CustomerID != t.CustomerID || old.CreatedBy != who.Actor):
		return nil, fmt.Errorf("%w: this Idempotency-Key belongs to another ticket", dom.ErrConflict)
	case err == nil:
		return u.Ticket(ctx, who, old.ID)
	case !errors.Is(err, dom.ErrNotFound):
		return nil, err
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if t.CustomerID != "" {
			h, err := u.holder(ctx, &t)
			if err != nil {
				return err
			}
			t.BrandID = h.BrandID
		} else if in.Protected {
			return message.Invalid("account details can be protected only on a ticket with a customer")
		}
		s, err := u.Repo.Settings(ctx, t.TenantID, t.BrandID)
		if err != nil {
			return err
		}
		if err := t.Check(s); err != nil {
			return err
		}
		t.Target(s, now)
		// The number is known only once the row is there, so the fact names the id.
		if t.EvidenceID, err = u.Facts.Record(ctx, "Ticket", t.ID, "TicketOpened", t.TenantID, t.BrandID, map[string]any{"ticket_id": t.ID,
			"customer_id": t.CustomerID, "channel": t.Channel, "category": t.Category, "priority": t.Priority, "queue": t.Queue,
			"answer_due_at": t.AnswerDue, "solve_due_at": t.SolveDue, "actor": who.Actor}); err != nil {
			return err
		}
		added, err := u.Repo.Add(ctx, &t)
		if err != nil {
			return err
		}
		if !added {
			return fmt.Errorf("%w: this ticket is being opened already", dom.ErrConflict)
		}
		return u.Repo.AddEntry(ctx, &dom.Entry{ID: uuid.NewString(), TenantID: t.TenantID, TicketID: t.ID, RequestKey: t.RequestKey,
			Kind: dom.FromCustomer, Channel: t.Channel, Body: body, Protected: in.Protected, CreatedBy: who.Actor, CreatedAt: now})
	})
	if err != nil {
		return nil, err
	}
	return u.Ticket(ctx, who, t.ID)
}

func (u *Usecase) holder(ctx context.Context, t *dom.Ticket) (*dom.Holder, error) {
	h, err := u.Repo.Holder(ctx, t.TenantID, t.CustomerID)
	switch {
	case err != nil:
		return nil, err
	case h.Erased:
		return nil, fmt.Errorf("%w: this customer's details were erased", dom.ErrConflict)
	case t.BrandID != "" && t.BrandID != h.BrandID:
		return nil, message.Invalid("the customer belongs to another brand")
	}
	return h, nil
}

func (u *Usecase) Tickets(ctx context.Context, tenantID string, f dom.Filter) ([]dom.Ticket, error) {
	return u.Repo.Tickets(ctx, tenantID, f)
}

// Detail is a ticket with everything said and done.
type Detail struct {
	dom.Ticket
	Entries []dom.Entry `json:"entries"`
	// CheckedUntil is when this member of staff's identity check of the
	// customer ends; nil when none is open.
	CheckedUntil *time.Time `json:"checked_until,omitempty"`
	CanManage    bool       `json:"can_manage"`
	Mine         bool       `json:"mine"`
}

// Ticket shows protected entries only on an open identity check, and only when
// that view was logged.
func (u *Usecase) Ticket(ctx context.Context, who Who, id string) (*Detail, error) {
	d := Detail{CanManage: who.Manager}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.Repo.Ticket(ctx, who.TenantID, id, false)
		if err != nil {
			return err
		}
		d.Ticket, d.Mine = *t, t.Assignee == who.Actor
		if d.Entries, err = u.Repo.Entries(ctx, who.TenantID, id); err != nil {
			return err
		}
		c, err := u.check(ctx, who, t)
		if err != nil {
			return err
		}
		if c != nil {
			d.CheckedUntil = c.OpenUntil
		}
		shown := false
		for i := range d.Entries {
			switch e := &d.Entries[i]; {
			case !e.Protected || e.RemovedAt != nil:
			case c == nil:
				e.Hidden, e.Body = true, ""
			default:
				shown = true
			}
		}
		if shown {
			return u.Checks.LogView(ctx, c)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// check answers the open identity check, or nil.
func (u *Usecase) check(ctx context.Context, who Who, t *dom.Ticket) (*record.Check, error) {
	if t.CustomerID == "" {
		return nil, nil
	}
	c, err := u.Checks.Latest(ctx, who.TenantID, t.CustomerID, who.Actor)
	if err != nil || !c.Open(u.now()) {
		return nil, err
	}
	return c, nil
}

// ─── Entries ─────────────────────────────────────────────────────────────────

// Write adds what was said, a note for staff, or an answer to the customer.
func (u *Usecase) Write(ctx context.Context, who Who, id string, e dom.Entry) (*Detail, error) {
	if !slices.Contains([]string{dom.FromCustomer, dom.Note, dom.Reply, dom.Answer}, e.Kind) {
		return nil, message.Invalid("kind must be CUSTOMER, NOTE, REPLY or ANSWER")
	}
	if err := dom.Key(e.RequestKey); err != nil {
		return nil, err
	}
	var err error
	if e.Body, err = dom.Text("body", e.Body, dom.MaxText); err != nil {
		return nil, err
	}
	switch e.Kind {
	case dom.Note:
		e.Channel = ""
	case dom.Reply:
		if e.Channel = "EMAIL"; e.Protected {
			return nil, message.Invalid("an email to the customer cannot be protected: leave the account details out")
		}
	default:
		if !slices.Contains(dom.Channels, e.Channel) {
			return nil, message.Invalid("channel must be one of %s", strings.Join(dom.Channels, ", "))
		}
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.Repo.Ticket(ctx, who.TenantID, id, true)
		if err != nil {
			return err
		}
		old, err := u.Repo.EntryByKey(ctx, id, e.RequestKey)
		if err != nil {
			return err
		}
		if old != nil {
			if old.Kind != e.Kind || old.CreatedBy != who.Actor || old.RemovedAt == nil && old.Body != e.Body {
				return fmt.Errorf("%w: this Idempotency-Key belongs to another entry", dom.ErrConflict)
			}
			return nil
		}
		if t.Status == dom.Closed {
			return fmt.Errorf("%w: this ticket is closed: open a new one", dom.ErrConflict)
		}
		if e.Protected && t.CustomerID == "" {
			return message.Invalid("account details can be protected only on a ticket with a customer")
		}
		e.ID, e.TenantID, e.TicketID, e.CreatedBy, e.CreatedAt = uuid.NewString(), t.TenantID, t.ID, who.Actor, u.now()
		if e.Kind == dom.Reply {
			if e.MessageID, err = u.email(ctx, t, &e); err != nil {
				return err
			}
		}
		if err := u.Repo.AddEntry(ctx, &e); err != nil {
			return err
		}
		if err := u.Facts.Event(ctx, "Ticket", t.ID, "TicketEntryAdded", t.TenantID, t.BrandID, map[string]any{"ticket_id": t.ID,
			"ticket_number": t.Display, "entry_id": e.ID, "kind": e.Kind, "channel": e.Channel, "message_id": e.MessageID, "actor": who.Actor}); err != nil {
			return err
		}
		if e.Kind == dom.FromCustomer && (t.Status == dom.Waiting || t.Status == dom.Solved) {
			return u.move(ctx, t, dom.InProgress, "The customer wrote or called again", who.Actor)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u.Ticket(ctx, who, id)
}

// email hands the reply to the message sender. When it cannot leave, nothing of
// it is kept: the ticket must not look answered.
func (u *Usecase) email(ctx context.Context, t *dom.Ticket, e *dom.Entry) (string, error) {
	if t.CustomerID == "" {
		return "", fmt.Errorf("%w: link the customer to the ticket first", dom.ErrConflict)
	}
	h, err := u.holder(ctx, t)
	if err != nil {
		return "", err
	}
	if h.Account == "" {
		return "", fmt.Errorf("%w: the customer has no account yet", dom.ErrConflict)
	}
	m, err := u.Messages.Request(ctx, message.Message{TenantID: t.TenantID, BrandID: t.BrandID, AccountID: h.Account, Kind: message.TicketReply,
		Reference: "ticket-entry:" + e.ID, Facts: message.Facts{TicketNumber: t.Display, Reply: e.Body}, RequestedBy: e.CreatedBy})
	if err != nil {
		return "", err
	}
	if m.Status == message.NotSent {
		return "", fmt.Errorf("%w: it cannot be sent now: %s", dom.ErrConflict, m.Reason)
	}
	return m.ID, nil
}

// ─── Changes ─────────────────────────────────────────────────────────────────

const (
	Take        = "TAKE"         // the ticket becomes mine
	Release     = "RELEASE"      // it is nobody's again
	Assign      = "ASSIGN"       // it becomes assignee's
	SetStatus   = "SET_STATUS"   // status, reason
	Place       = "PLACE"        // category, priority, queue
	Escalate    = "ESCALATE"     // reason
	Link        = "LINK"         // customer_id, order_id, line_id
	RemoveWords = "REMOVE_WORDS" // entry_id, reason
)

// Action is one change of a ticket.
type Action struct {
	Action   string  `json:"action"`
	Assignee string  `json:"assignee"`
	Status   string  `json:"status"`
	Reason   string  `json:"reason"`
	Category string  `json:"category"`
	Priority string  `json:"priority"`
	Queue    *string `json:"queue"`
	Customer string  `json:"customer_id"`
	Order    string  `json:"order_id"`
	Line     string  `json:"line_id"`
	Entry    string  `json:"entry_id"`

	lineLabel string
}

// Act makes one change and keeps who made it.
func (u *Usecase) Act(ctx context.Context, who Who, id string, a Action) (*Detail, error) {
	if a.Action == RemoveWords && !who.Manager || a.Action == Assign && !who.Manager {
		return nil, ErrManager
	}
	var err error
	if a.Action == Escalate || a.Action == RemoveWords || a.Action == SetStatus && a.Status == dom.Solved || a.Reason != "" {
		if a.Reason, err = dom.Text("reason", a.Reason, 500); err != nil {
			return nil, err
		}
	}
	if a.Action == Link && (a.Order != "" || a.Line != "") {
		// Other services are asked before the ticket is locked.
		if a.lineLabel, err = u.owned(ctx, who, id, a); err != nil {
			return nil, err
		}
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.Repo.Ticket(ctx, who.TenantID, id, true)
		if err != nil {
			return err
		}
		if t.Status == dom.Closed && a.Action != RemoveWords {
			return fmt.Errorf("%w: this ticket is closed: open a new one", dom.ErrConflict)
		}
		return u.act(ctx, who, t, a)
	})
	if err != nil {
		return nil, err
	}
	return u.Ticket(ctx, who, id)
}

func (u *Usecase) act(ctx context.Context, who Who, t *dom.Ticket, a Action) error {
	switch a.Action {
	case Take:
		if t.Assignee == who.Actor {
			return nil
		}
		if t.Assignee != "" && !who.Manager {
			return fmt.Errorf("%w: %s has this ticket", dom.ErrConflict, t.Assignee)
		}
		return u.assign(ctx, who, t, who.Actor)
	case Release:
		if t.Assignee == "" {
			return nil
		}
		if t.Assignee != who.Actor && !who.Manager {
			return ErrManager
		}
		return u.assign(ctx, who, t, "")
	case Assign:
		if at, err := mail.ParseAddress(a.Assignee); err != nil || at.Address != a.Assignee || len(a.Assignee) > 255 {
			return message.Invalid("assignee must be the email a member of staff signs in with")
		}
		return u.assign(ctx, who, t, a.Assignee)
	case SetStatus:
		return u.move(ctx, t, a.Status, a.Reason, who.Actor)
	case Place:
		return u.place(ctx, who, t, a)
	case Escalate:
		return u.escalate(ctx, t, "Escalated", a.Reason, who.Actor)
	case Link:
		return u.link(ctx, who, t, a)
	case RemoveWords:
		if uuid.Validate(a.Entry) != nil {
			return message.Invalid("entry_id must be a UUID")
		}
		if err := u.Repo.RemoveWords(ctx, t.TenantID, t.ID, a.Entry, who.Actor); err != nil {
			return err
		}
		return u.change(ctx, t, "TicketWordsRemoved", "Words taken out of an entry", a.Reason, who.Actor, map[string]any{"entry_id": a.Entry})
	}
	return message.Invalid("action %q is not known", a.Action)
}

// change saves the ticket, with a line in its history and the fact in the ledger.
func (u *Usecase) change(ctx context.Context, t *dom.Ticket, event, what, reason, actor string, more map[string]any) error {
	kind := dom.Change
	if event == "TicketEscalated" {
		kind = dom.Escalated
	}
	more["change"] = what
	if err := u.record(ctx, t, event, actor, more); err != nil {
		return err
	}
	if err := u.Repo.Save(ctx, t); err != nil {
		return err
	}
	return u.Repo.AddEntry(ctx, &dom.Entry{ID: uuid.NewString(), TenantID: t.TenantID, TicketID: t.ID, Kind: kind, Change: what, Body: reason,
		CreatedBy: actor, CreatedAt: u.now()})
}

func (u *Usecase) assign(ctx context.Context, who Who, t *dom.Ticket, to string) error {
	what := "Given to " + to
	if to == "" {
		what = "Given back by " + t.Assignee
	}
	before := t.Assignee
	t.Assignee = to
	if to != "" && t.Status == dom.Open {
		if err := t.Move(dom.InProgress, nil, u.now()); err != nil {
			return err
		}
	}
	return u.change(ctx, t, "TicketChanged", what, "", who.Actor, map[string]any{"previous_assignee": before})
}

func (u *Usecase) move(ctx context.Context, t *dom.Ticket, to, reason, actor string) error {
	s, err := u.Repo.Settings(ctx, t.TenantID, t.BrandID)
	if err != nil {
		return err
	}
	from := t.Status
	if err := t.Move(to, s, u.now()); err != nil {
		return err
	}
	event, more := "TicketChanged", map[string]any{"previous_status": from}
	switch {
	case to == dom.Solved:
		event = "TicketSolved"
		more["answered_at"], more["answer_due_at"], more["solved_at"], more["solve_due_at"] = t.AnsweredAt, t.AnswerDue, t.SolvedAt, t.SolveDue
		more["solved_late"], more["answered_late"] = t.SolveLate, t.AnswerLate || t.AnsweredAt != nil && t.AnswerDue != nil && t.AnsweredAt.After(*t.AnswerDue)
	case to == dom.Closed:
		event = "TicketClosed"
	case from == dom.Solved:
		event = "TicketReopened"
	}
	return u.change(ctx, t, event, from+" to "+to, reason, actor, more)
}

func (u *Usecase) place(ctx context.Context, who Who, t *dom.Ticket, a Action) error {
	s, err := u.Repo.Settings(ctx, t.TenantID, t.BrandID)
	if err != nil {
		return err
	}
	var what []string
	set := func(name string, now *string, v string) {
		if v != *now {
			what = append(what, fmt.Sprintf("%s: %s to %s", name, orNone(*now), orNone(v)))
			*now = v
		}
	}
	urgency := t.Priority
	if a.Category != "" {
		set("Category", &t.Category, a.Category)
	}
	if a.Priority != "" {
		set("Priority", &t.Priority, a.Priority)
	}
	if a.Queue != nil {
		set("Queue", &t.Queue, *a.Queue)
	}
	if len(what) == 0 {
		return nil
	}
	if a.Queue == nil {
		// The queue it stands in may have been taken off the brand's list since.
		s.Queues = append(s.Queues, t.Queue)
	}
	if err := t.CheckPlace(s); err != nil {
		return err
	}
	if t.Priority != urgency {
		t.Target(s, t.CreatedAt)
	}
	return u.change(ctx, t, "TicketChanged", strings.Join(what, ", "), a.Reason, who.Actor, map[string]any{})
}

func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

func (u *Usecase) escalate(ctx context.Context, t *dom.Ticket, what, reason, actor string) error {
	if t.Status == dom.Solved {
		return fmt.Errorf("%w: this ticket is solved", dom.ErrConflict)
	}
	if t.EscalatedAt == nil {
		now := u.now()
		t.EscalatedAt = &now
	}
	return u.change(ctx, t, "TicketEscalated", what, reason, actor, map[string]any{"answer_late": t.AnswerLate, "solve_late": t.SolveLate})
}

// owned checks that the order and the line are the customer's, and answers a
// label with the line's last digits. It needs the open identity check, as the customer page does.
func (u *Usecase) owned(ctx context.Context, who Who, id string, a Action) (string, error) {
	t, err := u.Repo.Ticket(ctx, who.TenantID, id, false)
	if err != nil {
		return "", err
	}
	if a.Customer != "" && t.CustomerID == "" {
		t.CustomerID = a.Customer
	}
	if t.CustomerID == "" {
		return "", fmt.Errorf("%w: link the customer to the ticket first", dom.ErrConflict)
	}
	c, err := u.check(ctx, who, t)
	if err != nil {
		return "", err
	}
	if c == nil {
		return "", record.ErrNotOpen
	}
	if u.Elsewhere == nil {
		return "", record.ErrLineService
	}
	accounts, err := u.Checks.Accounts(ctx, who.TenantID, t.CustomerID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	var r record.Record
	u.Elsewhere.Fill(ctx, who.TenantID, t.CustomerID, accounts, false, &r)
	if a.Order != "" && !slices.ContainsFunc(r.Orders, func(o record.Order) bool { return o.ID == a.Order }) {
		if slices.Contains(r.Missing, "orders") {
			return "", record.ErrLineService
		}
		return "", message.Invalid("this order is not one of the customer's latest")
	}
	if a.Line == "" {
		return "", nil
	}
	i := slices.IndexFunc(r.Lines, func(l record.Line) bool { return l.SIMID == a.Line })
	if i < 0 {
		if slices.Contains(r.Missing, "lines") {
			return "", record.ErrLineService
		}
		return "", message.Invalid("this line is not the customer's")
	}
	n := r.Lines[i].MSISDN
	return "ends " + n[max(0, len(n)-4):], nil
}

func (u *Usecase) link(ctx context.Context, who Who, t *dom.Ticket, a Action) error {
	var what []string
	if a.Customer != "" && a.Customer != t.CustomerID {
		if t.CustomerID != "" {
			return fmt.Errorf("%w: this ticket already has a customer: open a new one", dom.ErrConflict)
		}
		t.CustomerID = a.Customer
		if _, err := u.holder(ctx, t); err != nil {
			return err
		}
		what = append(what, "Customer linked")
	}
	if a.Order != "" && a.Order != t.OrderID {
		t.OrderID, what = a.Order, append(what, "Order linked")
	}
	if a.Line != "" && a.Line != t.LineID {
		t.LineID, t.Line, what = a.Line, a.lineLabel, append(what, "Line linked")
	}
	if len(what) == 0 {
		return nil
	}
	return u.change(ctx, t, "TicketChanged", strings.Join(what, ", "), "", who.Actor, map[string]any{"order_id": t.OrderID, "line_id": t.LineID})
}

// ─── Missed targets ──────────────────────────────────────────────────────────

// Start escalates tickets with a missed target every interval until ctx ends.
func (u *Usecase) Start(ctx context.Context, every time.Duration, logger *slog.Logger) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := u.EscalateLate(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Error("support tickets: missed targets could not be checked; it is tried again", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (u *Usecase) EscalateLate(ctx context.Context, logger *slog.Logger) error {
	for ctx.Err() == nil {
		var t *dom.Ticket
		var what string
		err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
			if t, err = u.Repo.NextLate(ctx, u.now()); err != nil || t == nil {
				return err
			}
			if what = t.NoteLate(u.now()); what == "" {
				return fmt.Errorf("ticket %s: no target is missed", t.ID) // never loop on it
			}
			return u.escalate(ctx, t, what, "", dom.System)
		})
		if err != nil || t == nil {
			return err
		}
		logger.Warn("a support ticket missed its target", slog.String("alert", LateAlert), slog.String("tenant_id", t.TenantID),
			slog.String("brand_id", t.BrandID), slog.String("ticket_id", t.ID), slog.String("target", what))
	}
	return ctx.Err()
}
