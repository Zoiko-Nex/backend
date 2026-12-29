// Package ticket holds the rules of support tickets (closure item 16, TMF621).
//
// A ticket can be opened and read without the customer's identity check, so it
// must not give away account details: an entry that holds them is marked
// protected and is shown only to staff whose check of that customer is open.
//
// Safe Connections requests are never tickets (47 CFR 64.6400 and following):
// there is no category for them, and they have their own restricted cases.
package ticket

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"zoikonex/customer-account/internal/domain/message"
)

// Tickets answer with the same errors as messages: a reply is one.
var (
	ErrInvalid  = message.ErrInvalid
	ErrNotFound = message.ErrNotFound
	ErrConflict = message.ErrConflict
)

const (
	Open       = "OPEN"
	InProgress = "IN_PROGRESS"
	Waiting    = "WAITING_CUSTOMER"
	Solved     = "SOLVED"
	Closed     = "CLOSED"
)

// next is where a ticket may go. A closed one stays closed.
var next = map[string][]string{
	Open:       {InProgress, Waiting, Solved},
	InProgress: {Waiting, Solved},
	Waiting:    {InProgress, Solved},
	Solved:     {InProgress, Closed},
}

var (
	Channels   = []string{"PHONE", "EMAIL", "CHAT", "WEBSITE", "STORE", "SOCIAL", "LETTER"}
	Categories = []string{"BILL", "PAYMENT", "SERVICE_PROBLEM", "SIM_OR_DEVICE", "PLAN", "NUMBER_TRANSFER", "ORDER", "FRAUD", "PRIVACY", "COMPLAINT", "OTHER"}
	Priorities = []string{"LOW", "NORMAL", "HIGH", "URGENT"}
)

// Entry kinds. The first four are written by staff.
const (
	FromCustomer = "CUSTOMER" // what the customer said or wrote
	Note         = "NOTE"     // for staff only
	Reply        = "REPLY"    // emailed to the customer
	Answer       = "ANSWER"   // told to the customer another way, such as by phone
	Change       = "CHANGE"
	Escalated    = "ESCALATED"
)

const (
	// Removed and Erased stand where words were taken out.
	Removed = "[removed]"
	Erased  = "[erased]"
	// System is who acts when nobody does.
	System = "ZoikoNex"
	// MaxText is the longest entry, in characters.
	MaxText = 4000
)

type Ticket struct {
	ID         string `json:"ticket_id"`
	TenantID   string `json:"-"`
	BrandID    string `json:"brand_id"`
	Number     int64  `json:"-"`
	RequestKey string `json:"-"`
	CustomerID string `json:"customer_id,omitempty"`
	// Customer is the masked name, such as "A*** B***".
	Customer string `json:"masked_name,omitempty"`
	OrderID  string `json:"order_id,omitempty"`
	LineID   string `json:"line_id,omitempty"`
	Line     string `json:"line_label,omitempty"`
	Channel  string `json:"channel"`
	Category string `json:"category"`
	Priority string `json:"priority"`
	Queue    string `json:"queue,omitempty"`
	Subject  string `json:"subject"`
	Status   string `json:"status"`
	Assignee string `json:"assignee,omitempty"`

	// AnsweredAt is the first time the customer got an answer. An email that
	// failed is not one.
	AnsweredAt   *time.Time `json:"answered_at,omitempty"`
	AnswerDue    *time.Time `json:"answer_due_at,omitempty"`
	SolveDue     *time.Time `json:"solve_due_at,omitempty"`
	AnswerLate   bool       `json:"answer_late"`
	SolveLate    bool       `json:"solve_late"`
	WaitingSince *time.Time `json:"waiting_since,omitempty"`
	EscalatedAt  *time.Time `json:"escalated_at,omitempty"`
	SolvedAt     *time.Time `json:"solved_at,omitempty"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	EvidenceID   string     `json:"-"`
	Version      int        `json:"version"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`

	Display string `json:"ticket_number"`
}

// NumberText is the number as the customer reads it.
func NumberText(n int64) string { return fmt.Sprintf("T-%d", n) }

type Entry struct {
	ID         string `json:"entry_id"`
	TicketID   string `json:"-"`
	TenantID   string `json:"-"`
	RequestKey string `json:"-"`
	Kind       string `json:"kind"`
	Channel    string `json:"channel,omitempty"`
	// Change says what changed, for CHANGE and ESCALATED.
	Change string `json:"change,omitempty"`
	Body   string `json:"body,omitempty"`
	// Protected: it holds account details. Hidden: they are not shown now.
	Protected     bool       `json:"protected"`
	Hidden        bool       `json:"hidden"`
	MessageID     string     `json:"message_id,omitempty"`
	MessageStatus string     `json:"message_status,omitempty"`
	MessageReason string     `json:"message_reason,omitempty"`
	RemovedBy     string     `json:"removed_by,omitempty"`
	RemovedAt     *time.Time `json:"removed_at,omitempty"`
	CreatedBy     string     `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
}

func oneOf(name, v string, all []string) error {
	if !slices.Contains(all, v) {
		return message.Invalid("%s must be one of %s", name, strings.Join(all, ", "))
	}
	return nil
}

var digits = regexp.MustCompile(`(?:\d[ -]?){14,15}\d`)

// Text checks words staff write. A card number may not be kept (PCI DSS 3), so
// it is refused; a SIM or phone number does not look like one.
func Text(name, v string, limit int) (string, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	if n := len([]rune(v)); n == 0 || n > limit {
		return "", message.Invalid("%s must be 1 to %d characters", name, limit)
	}
	for _, m := range digits.FindAllStringIndex(v, -1) {
		if m[0] > 0 && isDigit(v[m[0]-1]) || m[1] < len(v) && isDigit(v[m[1]]) {
			continue // part of a longer number, such as a SIM number
		}
		if card(v[m[0]:m[1]]) {
			return "", message.Invalid("%s has what looks like a card number: take it out", name)
		}
	}
	return v, nil
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func card(s string) bool {
	s = strings.NewReplacer(" ", "", "-", "").Replace(s)
	if len(s) == 15 && !strings.HasPrefix(s, "34") && !strings.HasPrefix(s, "37") || len(s) == 16 && (s[0] < '2' || s[0] > '6') {
		return false
	}
	sum := 0
	for i := range len(s) {
		d := int(s[len(s)-1-i] - '0')
		if i%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// Check refuses a new ticket that cannot be kept.
func (t *Ticket) Check(s *Settings) (err error) {
	if t.BrandID == "" || t.CreatedBy == "" {
		return message.Invalid("brand_id and a person are required")
	}
	if err := Key(t.RequestKey); err != nil {
		return err
	}
	if t.Subject, err = Text("subject", t.Subject, 150); err != nil {
		return err
	}
	if strings.Contains(t.Subject, "\n") {
		return message.Invalid("subject must be one line")
	}
	if err := oneOf("channel", t.Channel, Channels); err != nil {
		return err
	}
	return t.CheckPlace(s)
}

// CheckPlace checks what may be changed later: category, priority and queue.
func (t *Ticket) CheckPlace(s *Settings) error {
	if err := oneOf("category", t.Category, Categories); err != nil {
		return err
	}
	if err := oneOf("priority", t.Priority, Priorities); err != nil {
		return err
	}
	if t.Queue != "" && !slices.Contains(s.Queues, t.Queue) {
		return message.Invalid("queue %q is not one of the brand's", t.Queue)
	}
	return nil
}

func Key(k string) error {
	if k == "" || len(k) > 255 {
		return message.Invalid("the Idempotency-Key header is required, up to 255 characters")
	}
	return nil
}

// Target sets when the ticket should be answered and solved, counted from.
func (t *Ticket) Target(s *Settings, from time.Time) {
	x := s.Targets[t.Priority]
	due := func(minutes int) *time.Time {
		if minutes == 0 {
			return nil
		}
		at := from.Add(time.Duration(minutes) * time.Minute)
		return &at
	}
	t.AnswerDue, t.SolveDue = due(x.Answer), due(x.Solve)
}

// Move puts the ticket in another status. While it waits for the customer the
// time to solve it stands still.
func (t *Ticket) Move(to string, s *Settings, now time.Time) error {
	if !slices.Contains(next[t.Status], to) {
		return fmt.Errorf("%w: a ticket that is %s cannot become %s", ErrConflict, t.Status, to)
	}
	if t.WaitingSince != nil {
		if t.SolveDue != nil {
			later := t.SolveDue.Add(now.Sub(*t.WaitingSince))
			t.SolveDue = &later
		}
		t.WaitingSince = nil
	}
	switch {
	case to == Waiting:
		t.WaitingSince = &now
	case to == Solved:
		t.SolvedAt, t.EscalatedAt = &now, nil
		t.SolveLate = t.SolveLate || t.SolveDue != nil && now.After(*t.SolveDue)
	case to == Closed:
		t.ClosedAt = &now
	case t.Status == Solved: // opened again: the time to solve it starts anew
		answer := t.AnswerDue
		t.Target(s, now)
		t.AnswerDue, t.SolvedAt, t.SolveLate = answer, nil, false
	}
	t.Status = to
	return nil
}

// NoteLate marks one missed target that was not marked yet and says which, or "".
func (t *Ticket) NoteLate(now time.Time) string {
	switch {
	case t.Status == Solved || t.Status == Closed:
		return ""
	case !t.AnswerLate && t.AnsweredAt == nil && t.AnswerDue != nil && now.After(*t.AnswerDue):
		t.AnswerLate = true
		return "The first answer is late"
	case !t.SolveLate && t.WaitingSince == nil && t.SolveDue != nil && now.After(*t.SolveDue):
		t.SolveLate = true
		return "It is not solved in time"
	}
	return ""
}

// Target is how long staff have, in minutes. 0: no target.
type Target struct {
	Answer int `json:"answer_minutes"`
	Solve  int `json:"solve_minutes"`
}

// Settings are one brand's queues and targets. The brand sets them: the
// platform has no targets of its own.
type Settings struct {
	TenantID   string            `json:"-"`
	BrandID    string            `json:"brand_id"`
	Queues     []string          `json:"queues"`
	Targets    map[string]Target `json:"targets"`
	Reason     string            `json:"reason,omitempty"`
	UpdatedBy  string            `json:"updated_by,omitempty"`
	EvidenceID string            `json:"-"`
	Version    int               `json:"version"` // 0: never saved
}

func (s *Settings) Check() error {
	s.Reason = strings.TrimSpace(s.Reason)
	if s.BrandID == "" || s.UpdatedBy == "" || s.Reason == "" || len([]rune(s.Reason)) > 500 {
		return message.Invalid("brand_id, a person and a reason of up to 500 characters are required")
	}
	if len(s.Queues) > 30 {
		return message.Invalid("30 queues at most")
	}
	seen := map[string]bool{}
	for i, q := range s.Queues {
		q = strings.TrimSpace(q)
		if n := len([]rune(q)); n == 0 || n > 50 || strings.ContainsAny(q, "\r\n") || seen[strings.ToLower(q)] {
			return message.Invalid("each queue needs its own name of 1 to 50 characters")
		}
		s.Queues[i], seen[strings.ToLower(q)] = q, true
	}
	const year = 366 * 24 * 60
	for p, x := range s.Targets {
		if err := oneOf("priority", p, Priorities); err != nil {
			return err
		}
		if x.Answer < 0 || x.Solve < 0 || x.Answer > year || x.Solve > year {
			return message.Invalid("a target must be 0 to %d minutes", year)
		}
		if x.Answer > 0 && x.Solve > 0 && x.Answer > x.Solve {
			return message.Invalid("%s: the time to answer is longer than the time to solve", p)
		}
	}
	return nil
}
