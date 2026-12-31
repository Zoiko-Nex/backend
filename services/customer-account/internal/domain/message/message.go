// Package message holds the rules for messages to customers: what each kind of
// message must say, each brand's own wording, and what happened to each message
// (closure items #20 and #21).
package message

import (
	"errors"
	"fmt"
	"html"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/money"
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	// ErrSecondPerson: the tenant asks for another person to approve.
	ErrSecondPerson = errors.New("the person who wrote this wording may not approve it: another person must")
	ErrTooSoon      = errors.New("a code was sent less than a minute ago")
	ErrWrongCode    = errors.New("the code is wrong, expired or used up: send a new one")
	// ErrNotReady: the brand's sender is not set or its address is not proved.
	ErrNotReady = errors.New("the brand's sender name and reply address are not set and confirmed yet")
)

func Invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

const ChannelEmail = "EMAIL"

// Categories. There is no marketing kind: marketing needs the customer's opt-in
// first (closure item #23). These kinds are about the customer's own service, so
// a marketing choice never stops them.
const Operational = "OPERATIONAL"

// Kinds.
const (
	BillReady      = "BILL_READY"
	CreditNote     = "CREDIT_NOTE"
	PaymentWarning = "PAYMENT_WARNING"
	LineSuspended  = "LINE_SUSPENDED"
	LineRestored   = "LINE_RESTORED"
	LineCancelled  = "LINE_CANCELLED"
	TicketReply    = "TICKET_REPLY"
)

// replyField is what staff wrote to the customer. It can have several lines, so
// it may not stand in a subject.
const replyField = "reply"

// BrandName is filled with the brand's sender name. Every message must use it:
// the customer must see which brand writes to them.
const BrandName = "brand_name"

// Kind is a message the platform sends. Fields are the facts its wording must
// give the customer, each written {{field}}.
type Kind struct {
	Code     string   `json:"kind"`
	Category string   `json:"category"`
	When     string   `json:"when"`
	Fields   []string `json:"fields"`
	// Attachment is the file that goes with the message, or "".
	Attachment string `json:"attachment,omitempty"`
}

// BillPDF attaches the bill named by the message's bill_id; CreditNotePDF the
// credit note on it named by note_id.
const (
	BillPDF       = "BILL_PDF"
	CreditNotePDF = "CREDIT_NOTE_PDF"
)

var Kinds = []Kind{
	{BillReady, Operational, "A bill was issued.", []string{BrandName, "invoice_number", "bill_total", "due_on"}, BillPDF},
	{CreditNote, Operational, "A credit note was made: less is owed on a bill, or money goes back.", []string{BrandName, "note_number", "credit_total", "invoice_number"}, CreditNotePDF},
	{PaymentWarning, Operational, "A bill is unpaid. Sent before the line may be suspended.", []string{BrandName, "invoice_number", "amount_due", "suspend_on"}, ""},
	{LineSuspended, Operational, "The line was suspended for the unpaid bill.", []string{BrandName, "invoice_number", "amount_due", "cancel_on"}, ""},
	{LineRestored, Operational, "The bill was paid and the line works again.", []string{BrandName, "invoice_number"}, ""},
	{LineCancelled, Operational, "The line was cancelled for the unpaid bill.", []string{BrandName, "invoice_number", "amount_due"}, ""},
	{TicketReply, Operational, "Staff answered the customer's support ticket.", []string{BrandName, "ticket_number", replyField}, ""},
}

func KindOf(code string) (Kind, error) {
	for _, k := range Kinds {
		if k.Code == code {
			return k, nil
		}
	}
	return Kind{}, Invalid("kind %q is not known", code)
}

// Facts are what a message is about. Dates are YYYY-MM-DD.
type Facts struct {
	BillID        string `json:"bill_id,omitempty"` // whose PDF is attached
	InvoiceNumber string `json:"invoice_number,omitempty"`
	NoteID        string `json:"note_id,omitempty"` // the credit note whose PDF is attached
	NoteNumber    string `json:"note_number,omitempty"`
	CreditTotal   *int64 `json:"credit_total_minor_units,omitempty"`
	BillTotal     *int64 `json:"bill_total_minor_units,omitempty"`
	DueOn         string `json:"due_on,omitempty"`
	AmountDue     *int64 `json:"amount_due_minor_units,omitempty"`
	CurrencyCode  string `json:"currency_code,omitempty"`
	SuspendOn     string `json:"suspend_on,omitempty"`
	CancelOn      string `json:"cancel_on,omitempty"`
	TicketNumber  string `json:"ticket_number,omitempty"`
	Reply         string `json:"reply,omitempty"`
}

// Example facts for the preview and the test email of a wording.
func Example() Facts {
	amount := int64(2500)
	return Facts{InvoiceNumber: "EXAMPLE-0001", NoteNumber: "EXAMPLE-CN-0001", CreditTotal: &amount, BillTotal: &amount, DueOn: "2027-01-01", AmountDue: &amount, CurrencyCode: "USD", SuspendOn: "2027-01-08", CancelOn: "2027-01-31",
		TicketNumber: "T-1001", Reply: "This is an example of an answer from your support team."}
}

// Values writes the kind's facts as the customer reads them. A missing one is an
// error: a message never leaves with a gap.
func (f Facts) Values(k Kind, locale, brand string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range k.Fields {
		var v string
		var err error
		switch name {
		case BrandName:
			v = brand
		case "invoice_number":
			v = strings.TrimSpace(f.InvoiceNumber)
		case "note_number":
			v = strings.TrimSpace(f.NoteNumber)
		case "credit_total":
			v, err = f.money(f.CreditTotal)
		case "ticket_number":
			v = f.TicketNumber
		case replyField:
			v = f.Reply
		case "amount_due":
			v, err = f.money(f.AmountDue)
		case "bill_total":
			v, err = f.money(f.BillTotal)
		case "due_on":
			v, err = day(f.DueOn, locale)
		case "suspend_on":
			v, err = day(f.SuspendOn, locale)
		case "cancel_on":
			v, err = day(f.CancelOn, locale)
		}
		if err != nil {
			return nil, Invalid("%s: %v", name, err)
		}
		if v == "" {
			return nil, Invalid("%s is required for %s", name, k.Code)
		}
		out[name] = v
	}
	return out, nil
}

func (f Facts) money(n *int64) (string, error) {
	if n == nil {
		return "", nil
	}
	m, err := money.New(*n, f.CurrencyCode)
	if err != nil {
		return "", err
	}
	return m.String(), nil
}

// day writes a date in words for English and as YYYY-MM-DD elsewhere, which no
// country reads the wrong way round.
func day(date, locale string) (string, error) {
	if date == "" {
		return "", nil
	}
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "", errors.New("must be a date as YYYY-MM-DD")
	}
	switch {
	case locale == "en-US":
		return t.Format("January 2, 2006"), nil
	case strings.HasPrefix(locale, "en"):
		return t.Format("2 January 2006"), nil
	}
	return date, nil
}

// ─── Sender ──────────────────────────────────────────────────────────────────

// Settings are one brand's sender. SendFromReply sends from the brand's own
// address; otherwise mail leaves from the platform's address under the brand's
// name, and replies go to the brand.
type Settings struct {
	TenantID      string     `json:"-"`
	BrandID       string     `json:"brand_id"`
	SenderName    string     `json:"sender_name"`
	ReplyAddress  string     `json:"reply_address"`
	SendFromReply bool       `json:"send_from_reply_address"`
	Locale        string     `json:"locale"`
	SecondPerson  bool       `json:"second_person_required"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	VerifiedBy    string     `json:"verified_by,omitempty"`
	UpdatedBy     string     `json:"updated_by"`
	Reason        string     `json:"reason"`
	EvidenceID    string     `json:"evidence_id"`
	Version       int        `json:"version"`

	CodeHash     string     `json:"-"`
	CodeSentAt   *time.Time `json:"-"`
	CodeAttempts int        `json:"-"`
}

var localeRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z]{2})?$`)

func Locale(l string) error {
	if !localeRe.MatchString(l) {
		return Invalid("locale must look like en-US")
	}
	return nil
}

func (s *Settings) Check() error {
	s.SenderName, s.ReplyAddress, s.Reason = strings.TrimSpace(s.SenderName), strings.TrimSpace(s.ReplyAddress), strings.TrimSpace(s.Reason)
	if s.BrandID == "" || s.UpdatedBy == "" || s.Reason == "" {
		return Invalid("brand_id, a person and a reason are required")
	}
	if n := len([]rune(s.SenderName)); n == 0 || n > 100 || strings.ContainsAny(s.SenderName, "\r\n{}") {
		return Invalid("sender_name must be 1 to 100 characters on one line")
	}
	if a, err := mail.ParseAddress(s.ReplyAddress); err != nil || a.Address != s.ReplyAddress || len(s.ReplyAddress) > 254 {
		return Invalid("reply_address must be an email address")
	}
	return Locale(s.Locale)
}

// SameAddress reports whether a proof of old still stands for s.
func (s *Settings) SameAddress(old *Settings) bool {
	return old != nil && s.ReplyAddress == old.ReplyAddress && s.SendFromReply == old.SendFromReply
}

func (s *Settings) Ready() bool { return s != nil && s.VerifiedAt != nil }

// ─── Wording ─────────────────────────────────────────────────────────────────

const (
	Draft     = "DRAFT"
	Approved  = "APPROVED"
	Replaced  = "REPLACED"
	Rejected  = "REJECTED"
	Withdrawn = "WITHDRAWN"
)

type Template struct {
	ID         string     `json:"template_id"`
	TenantID   string     `json:"-"`
	BrandID    string     `json:"brand_id"`
	Kind       string     `json:"kind"`
	Channel    string     `json:"channel"`
	Locale     string     `json:"locale"`
	Version    int        `json:"template_version"`
	Subject    string     `json:"subject"`
	Body       string     `json:"body"`
	Status     string     `json:"status"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	TestedBy   string     `json:"tested_by,omitempty"`
	TestedAt   *time.Time `json:"tested_at,omitempty"`
	DecidedBy  string     `json:"decided_by,omitempty"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
	Note       string     `json:"decision_note,omitempty"`
	EvidenceID string     `json:"evidence_id,omitempty"`
}

var fieldRe = regexp.MustCompile(`\{\{ *([a-z_]+) *\}\}`)

// Check refuses wording that leaves out a fact its kind must give, or uses one
// the kind does not have.
func (t *Template) Check() error {
	k, err := KindOf(t.Kind)
	if err != nil {
		return err
	}
	if t.BrandID == "" || t.CreatedBy == "" {
		return Invalid("brand_id and a person are required")
	}
	if err := Locale(t.Locale); err != nil {
		return err
	}
	t.Subject, t.Body = strings.TrimSpace(t.Subject), strings.TrimSpace(strings.ReplaceAll(t.Body, "\r\n", "\n"))
	if n := len([]rune(t.Subject)); n == 0 || n > 150 || strings.ContainsAny(t.Subject, "\r\n") {
		return Invalid("subject must be 1 to 150 characters on one line")
	}
	if n := len([]rune(t.Body)); n == 0 || n > 5000 {
		return Invalid("body must be 1 to 5000 characters")
	}
	for _, m := range fieldRe.FindAllStringSubmatch(t.Subject, -1) {
		if m[1] == replyField {
			return Invalid("{{%s}} may stand in the body only", replyField)
		}
	}
	used := map[string]bool{}
	for _, m := range fieldRe.FindAllStringSubmatch(t.Subject+"\n"+t.Body, -1) {
		if !slices.Contains(k.Fields, m[1]) {
			return Invalid("{{%s}} is not a field of %s: use %s", m[1], k.Code, strings.Join(k.Fields, ", "))
		}
		used[m[1]] = true
	}
	if rest := fieldRe.ReplaceAllString(t.Subject+"\n"+t.Body, ""); strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		return Invalid("a field must be written like {{invoice_number}}")
	}
	for _, f := range k.Fields {
		if !used[f] {
			return Invalid("the wording must tell the customer {{%s}}", f)
		}
	}
	return nil
}

// Text is a filled-in message.
type Text struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// Fill puts the values in, in one pass: a value that looks like a field stays
// as it is.
func (t *Template) Fill(values map[string]string) Text {
	fill := func(s string) string {
		return fieldRe.ReplaceAllStringFunc(s, func(f string) string { return values[fieldRe.FindStringSubmatch(f)[1]] })
	}
	return Text{Subject: fill(t.Subject), Body: fill(t.Body)}
}

func (x Text) HTML() string {
	var b strings.Builder
	for p := range strings.SplitSeq(x.Body, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(p), "\n", "<br>") + "</p>")
		}
	}
	return b.String()
}

// ─── Messages ────────────────────────────────────────────────────────────────

// Statuses. There is no "delivered": a mail server only says it took the
// message.
const (
	Queued   = "QUEUED"
	Sending  = "SENDING"
	Accepted = "ACCEPTED"
	Failed   = "FAILED"
	Unknown  = "UNKNOWN"
	NotSent  = "NOT_SENT"

	// Retry is an attempt's outcome only.
	Retry = "RETRY"
)

// Reasons.
const (
	SenderNotReady  = "SENDER_NOT_READY"
	NoTemplate      = "NO_APPROVED_WORDING"
	NoVerifiedEmail = "NO_VERIFIED_EMAIL"
	Erased          = "CUSTOMER_ERASED"
	// UnderReview is all anyone is told when a Safe Connections case or hold
	// stops a message (47 CFR 64.6400 and following).
	UnderReview  = "UNDER_REVIEW"
	NoAnswer     = "NO_ANSWER_FROM_MAIL_SERVER"
	Interrupted  = "INTERRUPTED_WHILE_SENDING"
	VaultDown    = "CONTACT_DETAILS_UNAVAILABLE"
	Unreachable  = "MAIL_SERVER_UNREACHABLE"
	MailNotSetUp = "MAIL_SERVER_NOT_SET"
	// BillGone: the bill was cancelled, or is not one that can be sent.
	BillGone        = "BILL_NOT_AVAILABLE"
	BillUnreachable = "BILL_PDF_UNAVAILABLE"
)

// waits are the pauses after each failed try; after the last one it has failed.
var waits = []time.Duration{5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// ClaimLimit: a message still SENDING after this was interrupted. Whether it
// left is not known, so it is not sent again by itself.
const ClaimLimit = 15 * time.Minute

type Message struct {
	ID          string     `json:"message_id"`
	TenantID    string     `json:"-"`
	BrandID     string     `json:"brand_id"`
	AccountID   string     `json:"account_id"`
	CustomerID  string     `json:"customer_id"`
	Kind        string     `json:"kind"`
	Channel     string     `json:"channel"`
	Reference   string     `json:"reference"`
	RequestedBy string     `json:"requested_by"`
	Facts       Facts      `json:"facts"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"`
	TemplateID  string     `json:"template_id,omitempty"`
	SenderName  string     `json:"sender_name,omitempty"`
	Recipient   string     `json:"masked_recipient,omitempty"`
	ProviderRef string     `json:"provider_reference,omitempty"`
	Attempts    int        `json:"attempts"`
	NextAttempt time.Time  `json:"-"`
	AcceptedAt  *time.Time `json:"accepted_at,omitempty"`
	ResentBy    string     `json:"resent_by,omitempty"`
	ResendWhy   string     `json:"resend_reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Attempt is one try, successful or not.
type Attempt struct {
	Outcome     string    `json:"outcome"`
	Reason      string    `json:"reason,omitempty"`
	TemplateID  string    `json:"template_id,omitempty"`
	Recipient   string    `json:"masked_recipient,omitempty"`
	ProviderRef string    `json:"provider_reference,omitempty"`
	ResentBy    string    `json:"resent_by,omitempty"`
	ResendWhy   string    `json:"resend_reason,omitempty"`
	At          time.Time `json:"at"`
}

// Outcome settles a try and returns what to log for it. RETRY goes back in the
// queue until the tries are used up.
func (m *Message) Outcome(outcome, reason string, now time.Time) Attempt {
	if outcome == Retry && m.Attempts > len(waits) {
		outcome = Failed
	}
	a := Attempt{Outcome: outcome, Reason: reason, TemplateID: m.TemplateID, Recipient: m.Recipient, ProviderRef: m.ProviderRef,
		ResentBy: m.ResentBy, ResendWhy: m.ResendWhy, At: now}
	m.Status, m.Reason = outcome, reason
	switch outcome {
	case Retry:
		m.Status, m.NextAttempt = Queued, now.Add(waits[m.Attempts-1])
	case Accepted:
		m.AcceptedAt, m.Reason = &now, ""
	}
	if outcome != Retry {
		m.ResentBy, m.ResendWhy = "", "" // the attempt keeps it
	}
	return a
}

// Target is who a message about an account goes to and what stands in the way.
type Target struct {
	CustomerID string
	Erased     bool
	Withheld   bool // a Safe Connections case or hold on the account
	EmailToken string
	Masked     string
	Locale     string // the customer's own choice, or ""
}

// Stop says why nothing may be sent to the target, or "". Safety comes first.
func (t Target) Stop() string {
	switch {
	case t.Withheld:
		return UnderReview
	case t.Erased:
		return Erased
	case t.EmailToken == "":
		return NoVerifiedEmail
	}
	return ""
}
