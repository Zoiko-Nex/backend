// Package missedpayment holds the schedule an unpaid bill follows: try the
// payment again, suspend, then cancel. It decides what is due; a person does the
// suspend, cancel and restore at the carrier and records it here.
package missedpayment

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	// ErrHeld: an open dispute or review means nothing may be suspended or
	// cancelled now. ErrUnchecked: it could not be checked, so it is refused.
	ErrHeld      = errors.New("on hold")
	ErrUnchecked = errors.New("could not be checked")
	// ErrNotConfigured: this server lacks the service account or the ledger.
	ErrNotConfigured = errors.New("the missed-payment schedule is not configured on this server")
)

func Invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

const (
	Open      = "OPEN"
	Suspended = "SUSPENDED"
	Cancelled = "CANCELLED"
	Closed    = "CLOSED"

	Retry   = "RETRY"
	Suspend = "SUSPEND"
	Cancel  = "CANCEL"
	Restore = "RESTORE"

	ToDo    = "TO_DO"
	Started = "STARTED"
	Done    = "DONE"
	NotMade = "NOT_MADE"
	Dropped = "DROPPED"

	// HoldReview covers a fraud case and an account lock without saying which:
	// the reason for a lock is confidential (47 CFR 64.6400 and following).
	HoldDispute = "DISPUTE"
	HoldReview  = "UNDER_REVIEW"
	HoldUnknown = "CHECK_FAILED"
)

// Schedule is in days after the bill.
type Schedule struct {
	WarnDay    int // the customer is warned before a suspension
	RetryDays  []int
	SuspendDay int
	CancelDay  int
}

// DefaultSchedule was decided for both US brands on 2026-12-28, except the
// warning day: that is the earliest useful one, so the customer has the most
// time to pay. A tenant may change its own.
var DefaultSchedule = Schedule{WarnDay: 1, RetryDays: []int{1, 3, 5}, SuspendDay: 7, CancelDay: 30}

func (s Schedule) Check() error {
	last := 0
	for _, d := range s.RetryDays {
		if d <= last {
			return Invalid("retry days must be positive and in rising order")
		}
		last = d
	}
	if s.SuspendDay <= last {
		return Invalid("the suspend day must come after the last retry day")
	}
	if s.WarnDay < 0 || s.WarnDay >= s.SuspendDay {
		return Invalid("the warning day must come before the suspend day")
	}
	if s.CancelDay <= s.SuspendDay {
		return Invalid("the cancel day must come after the suspend day")
	}
	return nil
}

type Settings struct {
	TenantID, BrandID string
	Timezone          string
	Enabled           bool
	StartsOn          *time.Time
	Schedule
	ApprovedBy string
	Reason     string
	Version    int
}

func (s Settings) Check() error {
	if strings.TrimSpace(s.Timezone) == "" {
		return Invalid("timezone is required")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return Invalid("timezone %q is not known", s.Timezone)
	}
	if s.BrandID == "" || s.ApprovedBy == "" || strings.TrimSpace(s.Reason) == "" {
		return Invalid("brand_id, a person and a reason are required")
	}
	return s.Schedule.Check()
}

// Date is t's date in the brand's time zone.
func (s Settings) Date(t time.Time) (time.Time, error) {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.Time{}, Invalid("timezone %q is not known", s.Timezone)
	}
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), nil
}

// Plan is a plan on the bill, the line it is for and its state in billing.
type Plan struct {
	SubscriptionID string `json:"subscription_id"`
	LineReference  string `json:"line_reference"`
	PlanName       string `json:"plan_name"`
	Status         string `json:"status"`
	MissedPayment  bool   `json:"suspended_for_missed_payment"`
}

const planCancelled = "CANCELLED"

// Bill is an unpaid bill, as billing reports it.
type Bill struct {
	InvoiceID     string     `json:"invoice_id"`
	InvoiceNumber string     `json:"invoice_number"`
	AccountID     string     `json:"account_id"`
	CustomerID    string     `json:"customer_id"`
	Region        string     `json:"data_residency_region"`
	Outstanding   int64      `json:"outstanding_minor_units"`
	CurrencyCode  string     `json:"currency_code"`
	IssuedAt      time.Time  `json:"issued_at"`
	DueDate       *time.Time `json:"due_date"`
	Plans         []Plan     `json:"plans"`
}

// Running reports whether a plan on the bill has not been cancelled. Without
// one there is no line to suspend: the debt stays in billing.
func (b Bill) Running() bool {
	return slices.ContainsFunc(b.Plans, func(p Plan) bool { return p.Status != planCancelled })
}

// AlreadySuspended reports whether an earlier missed bill has already suspended
// every running plan on this one.
func (b Bill) AlreadySuspended() bool {
	return b.Running() && !slices.ContainsFunc(b.Plans, func(p Plan) bool { return p.Status != planCancelled && !p.MissedPayment })
}

// Case is one missed bill following its schedule.
type Case struct {
	ID, TenantID, BrandID string
	Bill
	DayZero time.Time
	Schedule
	Status      string
	Hold        string
	Warning     Warning
	LateFee     LateFee
	SuspendedOn *time.Time
	PaidAt      *time.Time
	ClosedAt    *time.Time
	Version     int
	Steps       []Step
}

type Step struct {
	ID, TenantID, CaseID string
	Kind                 string
	Day                  int
	DueOn                time.Time
	Status               string
	Note                 string
	CarrierReference     string
	StartedBy            string
	StartedAt            *time.Time
	DoneBy               string
	DoneAt               *time.Time
	EvidenceID           string
	// What the customer was told once the step was done.
	NoticeMessageID, NoticeStatus, NoticeReason string
}

// NewCase starts the count on the latest of the day the bill was issued, the day
// it was due and the day the brand's schedule was switched on: a customer is
// never late for a bill they had not been given.
func NewCase(s Settings, b Bill) (*Case, error) {
	zero, err := s.Date(b.IssuedAt)
	if err != nil {
		return nil, err
	}
	for _, d := range []*time.Time{b.DueDate, s.StartsOn} {
		if d != nil && d.After(zero) {
			zero = *d
		}
	}
	return &Case{TenantID: s.TenantID, BrandID: s.BrandID, Bill: b, DayZero: zero, Schedule: s.Schedule, Status: Open,
		Warning: Warning{Round: 1}, Version: 1}, nil
}

// CountFrom moves the count of a bill that is not suspended yet to the day the
// brand's schedule was switched on again. An earlier warning named an earlier
// date, so it no longer counts.
func (c *Case) CountFrom(startsOn *time.Time) {
	if c.Status == Open && startsOn != nil && startsOn.After(c.DayZero) {
		c.DayZero = *startsOn
		c.ForgetWarning()
	}
}

// Step finds the case's step of a kind, or nil.
func (c *Case) Step(kind string, day int) *Step {
	for i := range c.Steps {
		if c.Steps[i].Kind == kind && c.Steps[i].Day == day {
			return &c.Steps[i]
		}
	}
	return nil
}

func (c *Case) on(day int) time.Time { return c.DayZero.AddDate(0, 0, day) }

// CancelOn leaves the full time between the two days after the real suspension,
// so a line suspended late is not cancelled early.
func (c *Case) CancelOn() time.Time {
	on := c.on(c.CancelDay)
	if c.SuspendedOn != nil {
		if late := c.SuspendedOn.AddDate(0, 0, c.CancelDay-c.SuspendDay); late.After(on) {
			on = late
		}
	}
	return on
}

// Due lists the steps that have fallen due by today and are not on the case yet.
// A line is suspended only after the customer was warned, and cancelled only
// after it was suspended.
func (c *Case) Due(today time.Time) []Step {
	var out []Step
	add := func(kind string, day int, on time.Time) {
		if on.After(today) {
			return
		}
		if s := c.Step(kind, day); s == nil || s.Status == Dropped {
			out = append(out, Step{TenantID: c.TenantID, CaseID: c.ID, Kind: kind, Day: day, DueOn: on, Status: ToDo})
		}
	}
	switch {
	case c.PaidAt != nil:
	case c.Status == Open:
		for _, d := range c.RetryDays {
			add(Retry, d, c.on(d))
		}
		if c.Warning.On != nil {
			add(Suspend, 0, c.SuspendOn(today))
		}
	case c.Status == Suspended:
		add(Cancel, 0, c.CancelOn())
	}
	return out
}

// Complete moves the case on once the carrier has done the step.
func (c *Case) Complete(kind string, today, now time.Time) error {
	from := map[string]string{Suspend: Open, Cancel: Suspended, Restore: Suspended}[kind]
	if from == "" || c.Status != from {
		return fmt.Errorf("%w: a %s bill has no %s to record", ErrConflict, strings.ToLower(c.Status), strings.ToLower(kind))
	}
	switch kind {
	case Suspend:
		c.Status, c.SuspendedOn = Suspended, &today
	case Cancel:
		c.Status, c.ClosedAt = Cancelled, &now
	case Restore:
		c.Status, c.ClosedAt = Closed, &now
	}
	return nil
}

// Busy reports whether a person is in the middle of a carrier step.
func (c *Case) Busy() bool {
	return slices.ContainsFunc(c.Steps, func(s Step) bool { return s.Status == Started })
}
