// Package record holds the rules of the customer page (closure item 12): the
// customer's identity is checked before staff see their lines, bills, payments
// and orders (47 CFR 64.2010).
//
// The page shows no call or message details. Before it ever does, the rule for
// those applies: a password, or a call or letter to the number or address of
// record. An emailed code is not enough.
package record

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalid     = errors.New("invalid identity check")
	ErrNoEmail     = errors.New("the customer has no confirmed email that a code may go to")
	ErrNewEmail    = errors.New("the email was changed less than 30 days ago, so a code to it proves nothing: use the line PIN")
	ErrOwnEmail    = errors.New("you added this email yourself in the last 30 days, so a colleague must make this check")
	ErrNoPIN       = errors.New("no line of the customer has a PIN that you can check")
	ErrWrong       = errors.New("that is not right")
	ErrLocked      = errors.New("too many wrong tries for this customer: wait an hour")
	ErrNotAllowed  = errors.New("you may not open the page without checking the customer")
	ErrUnavailable = errors.New("the identity check cannot be used right now")
)

const (
	ByEmailCode     = "EMAIL_CODE"
	ByLinePIN       = "LINE_PIN"
	WithoutCustomer = "WITHOUT_CUSTOMER"

	Sent   = "SENT"
	Passed = "PASSED"
	Failed = "FAILED"
	Ended  = "ENDED"

	// OpenFor is how long one check opens the page, for the member of staff who
	// made it only.
	OpenFor = 30 * time.Minute
	// MaxWrong wrong answers for one customer within WrongWindow, from all staff
	// together, stop further checks.
	MaxWrong    = 5
	WrongWindow = time.Hour
	// Shown is how many of each kind the page shows.
	Shown = 50
)

// Check is one identity check.
type Check struct {
	ID        string     `json:"check_id"`
	Method    string     `json:"method"`
	Status    string     `json:"status"`
	OpenUntil *time.Time `json:"open_until,omitempty"`

	TenantID, BrandID, CustomerID, Staff string `json:"-"`

	Reason      string     `json:"-"`
	CodeHash    string     `json:"-"`
	CodeExpires *time.Time `json:"-"`
	WrongTries  int        `json:"-"`
	EvidenceID  string     `json:"-"`
	CreatedAt   time.Time  `json:"-"`
}

// Open reports whether the check lets the page be shown.
func (c *Check) Open(now time.Time) bool {
	return c != nil && c.Status == Passed && c.OpenUntil != nil && now.Before(*c.OpenUntil)
}

// CleanReason checks why the page is opened without the customer.
func CleanReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if len(reason) < 5 || len(reason) > 200 {
		return "", fmt.Errorf("%w: write why, in 5 to 200 letters", ErrInvalid)
	}
	return reason, nil
}

// Line is a phone line. Its SIM number is masked.
type Line struct {
	SIMID     string    `json:"sim_id"`
	MSISDN    string    `json:"msisdn"`
	SIM       string    `json:"masked_iccid"`
	SIMType   string    `json:"sim_type"`
	Status    string    `json:"status"`
	AccountID string    `json:"account_id"`
	CreatedAt time.Time `json:"created_at"`
}

type Order struct {
	ID        string    `json:"id"`
	OrderType string    `json:"order_type"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Bill struct {
	ID            string     `json:"invoice_id"`
	Number        string     `json:"invoice_number"`
	Status        string     `json:"status"`
	PaymentStatus string     `json:"payment_status"`
	Total         int64      `json:"total_minor_units"`
	Outstanding   int64      `json:"outstanding_minor_units"`
	CurrencyCode  string     `json:"currency_code"`
	IssuedAt      *time.Time `json:"issued_at,omitempty"`
	DueDate       *time.Time `json:"due_date,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type Plan struct {
	ID            string `json:"subscription_id"`
	LineReference string `json:"line_reference"`
	Name          string `json:"plan_name"`
	Amount        int64  `json:"amount_minor_units"`
	CurrencyCode  string `json:"currency_code"`
	Status        string `json:"status"`
	StartedOn     string `json:"started_on"`
	NextBillOn    string `json:"next_bill_on"`
}

type Payment struct {
	ID           string    `json:"payment_intent_id"`
	Status       string    `json:"status"`
	Simulated    bool      `json:"simulated"`
	Amount       int64     `json:"amount_minor_units"`
	CurrencyCode string    `json:"currency_code"`
	InvoiceID    string    `json:"invoice_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type FraudCase struct {
	ID         string    `json:"id"`
	CaseType   string    `json:"case_type"`
	Status     string    `json:"status"`
	DetectedAt time.Time `json:"detected_at"`
}

// Request is a request to move a number away or change its SIM. Requests on a
// line with a confidential alert hold are left out.
type Request struct {
	ID           string    `json:"request_id"`
	Kind         string    `json:"request_type"`
	MSISDN       string    `json:"msisdn"`
	Answer       string    `json:"answered_code"`
	ReviewStatus string    `json:"review_status"`
	CreatedAt    time.Time `json:"created_at"`
}

type Message struct {
	ID        string    `json:"message_id"`
	Kind      string    `json:"kind"`
	Channel   string    `json:"channel"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Record is what the page shows once the customer's identity was checked.
type Record struct {
	Name  string `json:"name"`
	Lines []Line `json:"lines"`
	// LineActions are changes to lines, newest first.
	LineActions []LineAction `json:"line_actions"`
	Orders      []Order      `json:"orders"`
	// Shipments are SIM cards sent to the customer; Addresses is where one can go.
	Shipments []Shipment  `json:"shipments"`
	Addresses []Address   `json:"addresses"`
	Bills     []Bill      `json:"bills"`
	Plans     []Plan      `json:"plans"`
	Payments  []Payment   `json:"payments"`
	Requests  []Request   `json:"requests"`
	Messages  []Message   `json:"messages"`
	Fraud     []FraudCase `json:"fraud_cases"`
	// FraudHidden: this member of staff may not see fraud cases.
	FraudHidden bool `json:"fraud_hidden"`
	// Missing names the parts that could not be read, so that an empty list is
	// never mistaken for "there is nothing".
	Missing []string `json:"missing"`
}

// MarshalJSON writes empty lists as [], not null.
func (r Record) MarshalJSON() ([]byte, error) {
	type plain Record
	fill(&r.Lines)
	fill(&r.LineActions)
	fill(&r.Orders)
	fill(&r.Shipments)
	fill(&r.Addresses)
	fill(&r.Bills)
	fill(&r.Plans)
	fill(&r.Payments)
	fill(&r.Requests)
	fill(&r.Messages)
	fill(&r.Fraud)
	fill(&r.Missing)
	return json.Marshal(plain(r))
}

func fill[T any](s *[]T) {
	if *s == nil {
		*s = []T{}
	}
}

// Repository keeps the checks and the log of views.
type Repository interface {
	// Latest answers the member of staff's newest check of the customer, or nil.
	Latest(ctx context.Context, tenantID, customerID, staff string) (*Check, error)
	WrongSince(ctx context.Context, tenantID, customerID string, from time.Time) (int, error)
	Add(ctx context.Context, c *Check) error
	// Save writes the status, tries, end and evidence of a check.
	Save(ctx context.Context, c *Check) error
	// PINs answers the PIN hashes of the customer's lines, without those that
	// this member of staff set after since.
	PINs(ctx context.Context, tenantID, customerID, staff string, since time.Time) ([]string, error)
	// NameToken answers the vault token of the customer's name.
	NameToken(ctx context.Context, tenantID, customerID string) (string, error)
	Accounts(ctx context.Context, tenantID, customerID string) ([]string, error)
	Requests(ctx context.Context, tenantID, customerID string) ([]Request, error)
	Messages(ctx context.Context, tenantID, customerID string) ([]Message, error)
	LogView(ctx context.Context, c *Check) error
}
