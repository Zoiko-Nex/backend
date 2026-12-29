// Package safeconnections runs line separation cases (47 CFR Part 64 Subpart
// II). Every change is recorded in the Evidence Ledger without any number or
// personal data; nothing is published as an event.
package safeconnections

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	lp "zoikonex/customer-account/internal/domain/lineprotection"
	sc "zoikonex/customer-account/internal/domain/safeconnections"
	"zoikonex/customer-account/internal/repository/postgres"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
)

// ProducerService names this service in the Evidence Ledger.
const ProducerService = "customer-account"

// DeadlineAlert is the alert attribute on every deadline report, so a log-based
// alert rule can match it without parsing the message.
const DeadlineAlert = "SAFE_CONNECTIONS_DEADLINE"

// ErrEvidenceUnavailable: the change could not be recorded, so it was not made.
var ErrEvidenceUnavailable = errors.New("the Evidence Ledger did not record the change")

// Lines is the line protection side: finding a protected line and holding
// its alerts.
type Lines interface {
	ProtectionFor(ctx context.Context, tenantID, msisdn string) (string, error)
	PlaceAlertHold(ctx context.Context, in lpUC.PlaceAlertHoldInput) (*lp.AlertHold, error)
}

// OpenInput is an intake taken by a handler.
type OpenInput struct {
	TenantID   string
	AccountID  string
	Lines      []sc.Line
	Checklist  sc.Checklist
	AuthStatus string
	AuthMethod string
	ReceivedAt time.Time // zero: now
	Actor      string
}

// UpdateInput changes an open case. Nil fields are left as they are.
type UpdateInput struct {
	TenantID   string
	CaseID     string
	Version    int
	Checklist  *sc.Checklist
	AuthStatus *string
	AuthMethod *string
	// LineChanges says which changes named lines need as part of the separation.
	LineChanges []sc.LineChange
	Actor       string
}

// CloseInput ends a case.
type CloseInput struct {
	TenantID            string
	CaseID              string
	Version             int
	Outcome             string
	Reason              string
	AlternativesOffered bool
	Actor               string
}

// NoticeInput records that a notice was given to the survivor.
type NoticeInput struct {
	TenantID string
	CaseID   string
	Version  int
	Kind     string
	SentAt   time.Time // zero: now
	Actor    string
}

// RetainInput keeps a case's detail beyond 90 days for a law enforcement
// request. End true returns it to the ordinary disposal.
type RetainInput struct {
	TenantID   string
	CaseID     string
	Version    int
	End        bool
	RequestRef string
	Until      time.Time
	Actor      string
}

type Usecase struct {
	repo     sc.Repository
	lines    Lines
	tx       postgres.TxManager
	evidence evidenceclient.Client
	now      func() time.Time
}

// New builds the usecase. ev nil refuses every write.
func New(repo sc.Repository, lines Lines, tx postgres.TxManager, ev evidenceclient.Client) *Usecase {
	return &Usecase{repo: repo, lines: lines, tx: tx, evidence: ev, now: time.Now}
}

// Open records an intake. Each named line that is a protected line gets a
// Safe Connections alert hold in the same transaction, so nothing about the
// request is announced on it (64.6402(h), (i)).
func (u *Usecase) Open(ctx context.Context, in OpenInput) (*sc.Case, error) {
	now := u.now().UTC()
	received := in.ReceivedAt.UTC()
	if in.ReceivedAt.IsZero() {
		received = now
	}
	if received.After(now) {
		return nil, sc.ErrInvalidReceivedAt
	}
	auth := in.AuthStatus
	if auth == "" {
		auth = sc.AuthPending
	}
	c := &sc.Case{TenantID: in.TenantID, AccountID: in.AccountID, Status: sc.StatusReceived, Lines: in.Lines,
		Checklist: in.Checklist, AuthStatus: auth, AuthMethod: in.AuthMethod, ReceivedAt: received,
		DueAt: sc.Deadline(received), DisposeAfter: received.Add(sc.DisposalAfter), HandledBy: in.Actor}
	if err := c.Validate(lp.NormalizeMSISDN); err != nil {
		return nil, err
	}
	// A request complete at intake was complete when it was received.
	c.Refresh(received)
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		for i := range c.Lines {
			id, err := u.lines.ProtectionFor(ctx, c.TenantID, c.Lines[i].MSISDN)
			if err != nil {
				return err
			}
			c.Lines[i].ProtectionID = id
		}
		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}
		for _, l := range c.Lines {
			if l.ProtectionID == "" {
				continue
			}
			_, err := u.lines.PlaceAlertHold(ctx, lpUC.PlaceAlertHoldInput{TenantID: c.TenantID, ProtectionID: l.ProtectionID,
				CaseRef: c.CaseID, Actor: in.Actor})
			if err != nil && !errors.Is(err, lp.ErrHoldExists) {
				return err
			}
		}
		return u.record(ctx, c, "OPENED", in.Actor)
	})
	if err != nil {
		return nil, err
	}
	u.mark(c)
	return c, nil
}

func (u *Usecase) Get(ctx context.Context, tenantID, caseID string) (*sc.Case, error) {
	c, err := u.repo.Get(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, sc.ErrNotFound
	}
	u.mark(c)
	return c, nil
}

// ListOpen lists open cases, the nearest deadline first.
func (u *Usecase) ListOpen(ctx context.Context, tenantID string, limit int) ([]sc.Case, error) {
	return u.list(ctx, u.repo.ListOpen, tenantID, limit)
}

// ListClosed lists closed cases whose detail is still held, the most recently
// closed first: the outcome notice and a law enforcement request come after
// closing.
func (u *Usecase) ListClosed(ctx context.Context, tenantID string, limit int) ([]sc.Case, error) {
	return u.list(ctx, u.repo.ListClosed, tenantID, limit)
}

func (u *Usecase) list(ctx context.Context, read func(context.Context, string, int) ([]sc.Case, error), tenantID string, limit int) ([]sc.Case, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	list, err := read(ctx, tenantID, limit)
	for i := range list {
		u.mark(&list[i])
	}
	return list, err
}

func (u *Usecase) Update(ctx context.Context, in UpdateInput) (*sc.Case, error) {
	return u.change(ctx, in.TenantID, in.CaseID, in.Version, "UPDATED", in.Actor, func(c *sc.Case) error {
		if !c.Open() {
			return sc.ErrClosed
		}
		if in.Checklist != nil {
			c.Checklist = *in.Checklist
		}
		if in.AuthStatus != nil {
			c.AuthStatus = *in.AuthStatus
		}
		if in.AuthMethod != nil {
			c.AuthMethod = *in.AuthMethod
		}
		if err := c.SetLineChanges(in.LineChanges, lp.NormalizeMSISDN); err != nil {
			return err
		}
		if err := c.Validate(lp.NormalizeMSISDN); err != nil {
			return err
		}
		c.Refresh(u.now().UTC())
		return nil
	})
}

func (u *Usecase) Close(ctx context.Context, in CloseInput) (*sc.Case, error) {
	return u.change(ctx, in.TenantID, in.CaseID, in.Version, "CLOSED", in.Actor, func(c *sc.Case) error {
		c.Missing = c.MissingElements()
		return c.Close(in.Outcome, in.Reason, in.AlternativesOffered, u.now().UTC())
	})
}

// RecordNotice records a notice given to the survivor, by the means and in
// the language they chose. Recorded once per kind.
func (u *Usecase) RecordNotice(ctx context.Context, in NoticeInput) (*sc.Case, error) {
	return u.change(ctx, in.TenantID, in.CaseID, in.Version, "NOTICE_"+in.Kind, in.Actor, func(c *sc.Case) error {
		at := in.SentAt.UTC()
		if in.SentAt.IsZero() {
			at = u.now().UTC()
		}
		if at.After(u.now().UTC()) {
			return sc.ErrInvalidReceivedAt
		}
		var field **time.Time
		switch in.Kind {
		case sc.NoticeSubmission:
			field = &c.SubmissionNoticeAt
		case sc.NoticeOutcome:
			if c.Open() {
				return sc.ErrCannotClose
			}
			field = &c.OutcomeNoticeAt
		case sc.NoticeFormalDate:
			field = &c.FormalNoticeDateAt
		default:
			return sc.ErrInvalidNotice
		}
		if *field != nil {
			return sc.ErrVersionConflict
		}
		*field = &at
		c.Missing = c.MissingElements()
		return nil
	})
}

// Retain keeps a case's detail beyond 90 days for a law enforcement request
// (64.6401(d)(2)), or ends that. The evidence shows the date, not the reference.
func (u *Usecase) Retain(ctx context.Context, in RetainInput) (*sc.Case, error) {
	action := "RETAINED"
	if in.End {
		action = "RETENTION_ENDED"
	}
	return u.change(ctx, in.TenantID, in.CaseID, in.Version, action, in.Actor, func(c *sc.Case) error {
		if in.End {
			return c.EndRetention()
		}
		return c.Retain(in.RequestRef, in.Until.UTC(), u.now().UTC(), lp.ValidCaseRef)
	})
}

// AtRisk lists open cases, of every tenant, due within DeadlineWarning or
// already overdue, for the deadline alert (64.6402(a), (e)).
func (u *Usecase) AtRisk(ctx context.Context) ([]sc.Case, error) {
	list, err := u.repo.ListAtRisk(ctx, u.now().UTC().Add(sc.DeadlineWarning), 100)
	for i := range list {
		u.mark(&list[i])
	}
	return list, err
}

// DisposeDue clears the submitted detail of cases received more than 90 days
// ago (64.6401(d)), except those kept for a law enforcement request, and returns how many were disposed. Disposal is the legal
// duty, so it commits first and never waits on the Evidence Ledger; each
// disposal is then recorded, and a recording failure is returned (logged by
// the caller) without undoing the disposal.
func (u *Usecase) DisposeDue(ctx context.Context) (int, error) {
	var done []sc.Case
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		done, err = u.repo.DisposeDue(ctx, u.now().UTC(), 100)
		return err
	})
	if err != nil {
		return 0, err
	}
	var errs []error
	for i := range done {
		if err := u.record(ctx, &done[i], "DISPOSED", "safe-connections-disposal"); err != nil {
			errs = append(errs, fmt.Errorf("case %s disposed but not recorded: %w", done[i].CaseID, err))
		}
	}
	return len(done), errors.Join(errs...)
}

func (u *Usecase) change(ctx context.Context, tenantID, caseID string, version int, action, actor string,
	apply func(*sc.Case) error) (*sc.Case, error) {
	var out *sc.Case
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.Get(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if c == nil {
			return sc.ErrNotFound
		}
		if c.DisposedAt != nil {
			return sc.ErrClosed
		}
		if c.Version != version {
			return sc.ErrVersionConflict
		}
		if err := apply(c); err != nil {
			return err
		}
		c.HandledBy = actor
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		out = c
		return u.record(ctx, c, action, actor)
	})
	if err != nil {
		return nil, err
	}
	u.mark(out)
	return out, nil
}

// record appends the change to the Evidence Ledger: status, dates and outcome
// only, never a number, a checklist answer or a contact detail.
func (u *Usecase) record(ctx context.Context, c *sc.Case, action, actor string) error {
	simChanges, portOuts, cancellations := 0, 0, 0
	for _, l := range c.Lines {
		if l.SIMChangeRequested {
			simChanges++
		}
		if l.PortOutRequested {
			portOuts++
		}
		if l.CancellationRequested {
			cancellations++
		}
	}
	payload := map[string]any{
		"case_id": c.CaseID, "tenant_id": c.TenantID, "action": action, "actor": actor, "status": c.Status,
		"auth_status": c.AuthStatus, "received_at": c.ReceivedAt, "completed_at": c.CompletedAt, "due_at": c.DueAt,
		"closed_at": c.ClosedAt, "close_reason": c.CloseReason, "alternatives_offered": c.AlternativesOffered,
		"line_count": len(c.Lines), "account_locked": c.LocksAccount(),
		"sim_changes_requested": simChanges, "port_outs_requested": portOuts, "cancellations_requested": cancellations, "retain_until": c.RetainUntil, "version": c.Version,
	}
	evidenceID, err := evidenceclient.Record(ctx, u.evidence, &evidenceclient.AppendRequest{
		AggregateType: "SafeConnectionsCase", AggregateID: c.CaseID, ProducerService: ProducerService,
		OccurredAt: u.now().UTC(), Payload: payload, CorrelationID: postgres.GetCorrelationID(ctx), TenantID: c.TenantID,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
	}
	return u.repo.SetEvidenceID(ctx, c.TenantID, c.CaseID, evidenceID)
}

func (u *Usecase) mark(c *sc.Case) {
	if c.Missing == nil {
		c.Missing = c.MissingElements()
	}
	c.Overdue = c.Open() && u.now().After(c.DueAt)
	c.AtRisk = c.Open() && u.now().After(c.DueAt.Add(-sc.DeadlineWarning))
	c.AccountLocked = c.LocksAccount()
}
