// Package privacy holds the rules for a customer's request for a copy of their
// data or for its erasure, and for legal holds (closure item 34).
package privacy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalid      = errors.New("invalid privacy request")
	ErrNotFound     = errors.New("no such privacy request or legal hold")
	ErrExists       = errors.New("the customer already has an open request of this kind")
	ErrState        = errors.New("the request is not at this step any more: read it again")
	ErrNotVerified  = errors.New("check the customer's identity first, with an emailed code or a line PIN")
	ErrHold         = errors.New("the customer is under a legal hold, so nothing may be erased")
	ErrHoldExists   = errors.New("the customer is already under a legal hold")
	ErrLinesOn      = errors.New("the customer still has a line that is not turned off: turn it off first")
	ErrOwes         = errors.New("the customer still has a bill to pay: settle it first, or refuse the request because the details must be kept")
	ErrUnreadable   = errors.New("the customer's lines or bills could not be read in full, so nothing was erased: try again")
	ErrTooMany      = errors.New("the customer has too many lines or bills to check them all here, so nothing was erased: ask the ZoikoNex team")
	ErrIncomplete   = errors.New("the last copy is missing a part that could not be read: make it again")
	ErrNoCopy       = errors.New("make the copy first")
	ErrSecondPerson = errors.New("another person must approve this erasure, not whoever recorded it or checked the customer")
)

const (
	Export = "EXPORT"
	Erase  = "ERASE"

	Open      = "OPEN"
	Carrier   = "CARRIER"
	Done      = "DONE"
	Refused   = "REFUSED"
	Withdrawn = "WITHDRAWN"

	// AnswerDays is how long there is to answer. It is inside both the month of
	// GDPR Article 12(3), February included, and the 45 days of the CCPA
	// (Cal. Civ. Code 1798.130).
	AnswerDays = 28

	// oldest is how far back a request may be dated when it is recorded.
	oldest = 60
)

// Refusals are the reasons a request can be refused for.
var Refusals = map[string]bool{"NOT_VERIFIED": true, "MUST_KEEP": true, "OTHER": true}

// Request is one privacy request.
type Request struct {
	ID         string `json:"request_id"`
	TenantID   string `json:"-"`
	BrandID    string `json:"brand_id"`
	CustomerID string `json:"customer_id"`
	// Customer is the masked name.
	Customer      string     `json:"masked_name,omitempty"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	ReceivedOn    string     `json:"received_on"`
	DueOn         string     `json:"due_on"`
	CheckID       string     `json:"-"`
	Verified      bool       `json:"verified"`
	CheckedBy     string     `json:"checked_by,omitempty"`
	ExportedAt    *time.Time `json:"exported_at,omitempty"`
	ExportedBy    string     `json:"exported_by,omitempty"`
	ExportMissing string     `json:"export_missing,omitempty"`
	ErasedAt      *time.Time `json:"erased_at,omitempty"`
	ErasedBy      string     `json:"erased_by,omitempty"`
	Refusal       string     `json:"refusal,omitempty"`
	Note          string     `json:"note,omitempty"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
	ClosedBy      string     `json:"closed_by,omitempty"`
	EvidenceID    string     `json:"evidence_id"`
	Version       int        `json:"-"`
	CreatedBy     string     `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
}

// New checks a request as it is recorded. receivedOn "" is today.
func New(kind, receivedOn string, now time.Time) (*Request, error) {
	if kind != Export && kind != Erase {
		return nil, fmt.Errorf("%w: kind must be EXPORT or ERASE", ErrInvalid)
	}
	today := now.UTC().Truncate(24 * time.Hour)
	day := today
	if receivedOn != "" {
		var err error
		if day, err = time.Parse(time.DateOnly, receivedOn); err != nil {
			return nil, fmt.Errorf("%w: received_on must be a date", ErrInvalid)
		}
		// One day ahead: it may be tomorrow where the staff are.
		if day.After(today.AddDate(0, 0, 1)) || day.Before(today.AddDate(0, 0, -oldest)) {
			return nil, fmt.Errorf("%w: received_on must be in the last %d days", ErrInvalid, oldest)
		}
	}
	return &Request{Kind: kind, Status: Open, ReceivedOn: day.Format(time.DateOnly), DueOn: day.AddDate(0, 0, AnswerDays).Format(time.DateOnly)}, nil
}

// MayExport reports whether a copy may be made now.
func (r *Request) MayExport() error {
	switch {
	case r.Kind != Export || r.Status != Open:
		return ErrState
	case !r.Verified:
		return ErrNotVerified
	}
	return nil
}

// MayErase reports whether actor may approve the erasure. alone: no second
// person is needed.
func (r *Request) MayErase(actor string, alone bool) error {
	switch {
	case r.Kind != Erase || r.Status != Open:
		return ErrState
	case !r.Verified:
		return ErrNotVerified
	case !alone && (actor == r.CreatedBy || actor == r.CheckedBy):
		return ErrSecondPerson
	}
	return nil
}

// Close ends the request. Done needs its work finished; an erasure can only be
// refused or withdrawn before it happened.
func (r *Request) Close(status, refusal, note, actor string, now time.Time) error {
	note, err := CleanText(note)
	if err != nil {
		return err
	}
	switch status {
	case Done:
		switch {
		case r.Kind == Export && r.Status == Open && r.ExportedAt == nil:
			return ErrNoCopy
		case r.Kind == Export && r.Status == Open && r.ExportMissing != "":
			return ErrIncomplete
		case r.Kind == Export && r.Status != Open, r.Kind == Erase && r.Status != Carrier:
			return ErrState
		}
		refusal = ""
	case Refused, Withdrawn:
		if r.Status != Open {
			return ErrState
		}
		if status == Withdrawn {
			refusal = ""
		} else if !Refusals[refusal] {
			return fmt.Errorf("%w: refusal must be NOT_VERIFIED, MUST_KEEP or OTHER", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: status must be DONE, REFUSED or WITHDRAWN", ErrInvalid)
	}
	r.Status, r.Refusal, r.Note, r.ClosedAt, r.ClosedBy = status, refusal, note, &now, actor
	return nil
}

// CleanText checks a reason or note.
func CleanText(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < 5 || n > 500 {
		return "", fmt.Errorf("%w: write a note of 5 to 500 letters", ErrInvalid)
	}
	return s, nil
}

// Hold is a legal hold.
type Hold struct {
	ID         string     `json:"hold_id"`
	Reason     string     `json:"reason"`
	PlacedBy   string     `json:"placed_by"`
	PlacedAt   time.Time  `json:"placed_at"`
	LiftReason string     `json:"lift_reason,omitempty"`
	LiftedBy   string     `json:"lifted_by,omitempty"`
	LiftedAt   *time.Time `json:"lifted_at,omitempty"`
	EvidenceID string     `json:"evidence_id"`
}

// Copy is what the customer is given: tables of plain text, so that it can be
// read by a person and by a program. Each column is chosen on purpose: names of
// staff, their notes and internal ids stay out.
type Copy struct {
	RequestID string    `json:"request_id"`
	MadeAt    time.Time `json:"made_at"`
	Sections  []Section `json:"sections"`
	// NotIncluded says what is kept but not in the copy.
	NotIncluded []string `json:"not_included"`
	// Missing: parts that could not be read, so the copy is not finished.
	Missing []string `json:"missing"`
	// Newest: parts of which only the newest entries are in the copy.
	Newest []string `json:"newest_only"`
}

type Section struct {
	Title   string     `json:"title"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// Repository stores requests, holds and the tenant's setting. Every method runs
// in the caller's transaction.
type Repository interface {
	// Add answers ErrExists when one of the kind is open.
	Add(ctx context.Context, r *Request) error
	// Lock reads the request and locks it until the transaction ends.
	Lock(ctx context.Context, tenantID, id string) (*Request, error)
	Save(ctx context.Context, r *Request) error
	OfCustomer(ctx context.Context, tenantID, customerID string) ([]Request, error)
	// Waiting lists the tenant's requests that are not closed, first due first.
	Waiting(ctx context.Context, tenantID string) ([]Request, error)

	Holds(ctx context.Context, tenantID, customerID string) ([]Hold, error)
	// Held reports whether any customer with the same party is under a hold.
	Held(ctx context.Context, tenantID, partyID string) (bool, error)
	AddHold(ctx context.Context, tenantID, brandID, customerID string, h *Hold) error
	LiftHold(ctx context.Context, tenantID, customerID string, h *Hold) error

	SecondPerson(ctx context.Context, tenantID string) (bool, error)
	SaveSecondPerson(ctx context.Context, tenantID string, required bool, actor, evidenceID string) error
}
