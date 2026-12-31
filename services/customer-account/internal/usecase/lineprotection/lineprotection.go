// Package lineprotection answers port-out validations and SIM-change checks
// and manages each line's protection: transfer PIN, port-out lock and
// SIM-change lock (D08, backend #196).
package lineprotection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"golang.org/x/crypto/bcrypt"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	"zoikonex/customer-account/internal/domain/account"
	dom "zoikonex/customer-account/internal/domain/lineprotection"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

// ProducerService names customer-account in the Evidence Ledger.
const ProducerService = "customer-account"

// ErrEvidenceUnavailable: the Evidence Ledger is not configured or did not
// record the change. Nothing is written without its evidence (D08 A6), so the
// caller holds the port-out or refuses the SIM change, as for any failure.
var ErrEvidenceUnavailable = errors.New("the evidence ledger could not record this change")

// AccountReader reads the account a protection belongs to.
type AccountReader interface {
	GetByID(ctx context.Context, tenantID, accountID string) (*account.Account, error)
}

// Usecase is the line-protection API of customer-account.
type Usecase interface {
	ValidatePortOut(ctx context.Context, req dom.PortOutRequest) (dom.Decision, error)
	CheckSIMChange(ctx context.Context, in LineCheck) (dom.Decision, error)
	// ConfirmSIMChange rechecks an allowed SIM-change request right before the
	// carrier call. Only ALLOWED lets the change be sent.
	ConfirmSIMChange(ctx context.Context, tenantID, requestID string) (dom.Decision, error)
	// CheckCancellation and ConfirmCancellation are the same two steps for a
	// line cancellation, which only the account lock refuses (64.6402(k)).
	CheckCancellation(ctx context.Context, in LineCheck) (dom.Decision, error)
	ConfirmCancellation(ctx context.Context, tenantID, requestID string) (dom.Decision, error)
	// AlertEmail is the verified email to alert when the SMS alert for a
	// request on this line could not be delivered (D08 A3.3).
	AlertEmail(ctx context.Context, tenantID, msisdn string) (string, error)
	ListOpenRequests(ctx context.Context, tenantID string, limit int) ([]dom.RequestRecord, error)
	ResolveRequest(ctx context.Context, tenantID, requestID, note, resolvedBy string) (*dom.RequestRecord, error)

	CreateProtection(ctx context.Context, in CreateProtectionInput) (*dom.Protection, error)
	GetProtection(ctx context.Context, tenantID, protectionID string) (*dom.Protection, error)
	ListProtections(ctx context.Context, tenantID, accountID string) ([]dom.Protection, error)
	ChangeProtection(ctx context.Context, in ChangeProtectionInput) (*dom.Protection, error)

	// SummariseRequests counts requests of one type recorded in [from, to).
	SummariseRequests(ctx context.Context, tenantID, requestType string, from, to time.Time) (*dom.RequestSummary, error)
	RecordMeasure(ctx context.Context, m *dom.Measure) error
	ListMeasures(ctx context.Context, tenantID string, from, to time.Time) ([]dom.Measure, error)
	RetireMeasure(ctx context.Context, in RetireMeasureInput) (*dom.Measure, error)

	// Safe Connections alert holds. Placing and releasing one is recorded in
	// the Evidence Ledger but never published as an event.
	PlaceAlertHold(ctx context.Context, in PlaceAlertHoldInput) (*dom.AlertHold, error)
	ReleaseAlertHold(ctx context.Context, in ReleaseAlertHoldInput) (*dom.AlertHold, error)
	ListAlertHolds(ctx context.Context, tenantID, protectionID string) ([]dom.AlertHold, error)
	// AlertWithheld tells the alert sender whether to stay silent about a line.
	AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error)
	// AccountHeld tells the missed-payment schedule whether to leave an account
	// alone.
	AccountHeld(ctx context.Context, tenantID, accountID string) (bool, error)
	// ProtectionFor returns the id of the active protection for a number, or
	// "" when the number is not a protected line.
	ProtectionFor(ctx context.Context, tenantID, msisdn string) (string, error)
	// NumberChanged moves the locks and PIN of a customer's line to its new
	// number. Repeating it, or a line without protection, changes nothing.
	NumberChanged(ctx context.Context, in NumberChange) error
}

// NumberChange is a number the carrier replaced.
type NumberChange struct {
	TenantID, CustomerID, OldMSISDN, NewMSISDN, Actor string
}

// RetireMeasureInput ends a measure. Version is the version the caller read.
type RetireMeasureInput struct {
	TenantID  string
	MeasureID string
	Version   int
	RetiredAt time.Time
	Reason    string
	Actor     string
}

// LineCheck asks whether a change may be sent to the carrier for a line.
type LineCheck struct {
	TenantID    string
	ConnectorID string
	MSISDN      string
}

// LockChange turns one lock on or off; Reason is required either way.
type LockChange struct {
	Locked bool
	Reason string
}

// CreateProtectionInput registers a line. PIN and the locks are optional: a
// line without a PIN is held (never released) on a port-out until one is set.
type CreateProtectionInput struct {
	TenantID  string
	AccountID string
	MSISDN    string
	PIN       string
	PortOut   *LockChange
	SIMChange *LockChange
	Actor     string
}

// ChangeProtectionInput sets a new PIN and/or either lock. Version is the
// version the caller read; a stale version is refused.
type ChangeProtectionInput struct {
	TenantID     string
	ProtectionID string
	Version      int
	PIN          *string
	PortOut      *LockChange
	SIMChange    *LockChange
	Actor        string
}

type usecase struct {
	repo     dom.Repository
	accounts AccountReader
	outbox   outbox.OutboxRepository
	tx       postgres.TxManager
	evidence evidenceclient.Client // nil: every write is refused
	details  DetailReader          // nil: no alert email can be looked up
	now      func() time.Time
	hash     func(pin string) (string, error)
	match    dom.PINMatcher
}

// DetailReader reads personal details from the vault. piivault.Client
// implements it.
type DetailReader interface {
	Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error)
}

// New builds the usecase with bcrypt for PINs. ev may be nil (ledger not
// configured): reads still work, every write is refused.
func New(repo dom.Repository, accounts AccountReader, ob outbox.OutboxRepository, tx postgres.TxManager, ev evidenceclient.Client, details DetailReader) Usecase {
	return &usecase{
		repo: repo, accounts: accounts, outbox: ob, tx: tx, evidence: ev, details: details,
		now: time.Now,
		hash: func(pin string) (string, error) {
			b, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
			return string(b), err
		},
		match: func(hash, pin string) bool {
			return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil
		},
	}
}

// ValidatePortOut decides and records a port-out validation in one
// transaction. If it cannot be recorded it returns an error and the caller
// answers its own fallback (never 7A): a released number always leaves a record.
func (u *usecase) ValidatePortOut(ctx context.Context, req dom.PortOutRequest) (dom.Decision, error) {
	msisdn, known, err := requestNumber(req.MSISDN)
	if err != nil {
		return dom.Decision{}, err
	}
	return u.decide(ctx, dom.TypePortOut, req.TenantID, req.ConnectorID, msisdn, known,
		func(ctx context.Context, line *dom.Line) (dom.Decision, error) {
			failures := 0
			if line != nil {
				if failures, err = u.repo.CountFailures(ctx, req.TenantID, msisdn, u.now().Add(-dom.FailureWindow)); err != nil {
					return dom.Decision{}, err
				}
			}
			return dom.DecidePortOut(req, line, failures, u.match), nil
		})
}

func (u *usecase) AlertEmail(ctx context.Context, tenantID, msisdn string) (string, error) {
	n, err := dom.NormalizeMSISDN(msisdn)
	if err != nil {
		return "", err
	}
	token, err := u.repo.AlertEmailToken(ctx, tenantID, n)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", dom.ErrNoAlertContact
	}
	if u.details == nil {
		return "", piivault.ErrUnavailable
	}
	f, err := u.details.Read(ctx, tenantID, token, piivault.PurposeSecurityAlert)
	if errors.Is(err, piivault.ErrErased) || (err == nil && f["email"] == "") {
		return "", dom.ErrNoAlertContact
	}
	return f["email"], err
}

// CheckSIMChange decides and records whether a SIM change may be sent. A
// failure to record is an error, so the caller refuses the change.
func (u *usecase) CheckSIMChange(ctx context.Context, in LineCheck) (dom.Decision, error) {
	return u.check(ctx, dom.TypeSIMChange, in, simChangeRule)
}

func (u *usecase) ConfirmSIMChange(ctx context.Context, tenantID, requestID string) (dom.Decision, error) {
	return u.confirm(ctx, dom.TypeSIMChange, tenantID, requestID, simChangeRule)
}

func (u *usecase) CheckCancellation(ctx context.Context, in LineCheck) (dom.Decision, error) {
	return u.check(ctx, dom.TypeCancellation, in, u.cancellationRule(in.TenantID))
}

func (u *usecase) ConfirmCancellation(ctx context.Context, tenantID, requestID string) (dom.Decision, error) {
	return u.confirm(ctx, dom.TypeCancellation, tenantID, requestID, u.cancellationRule(tenantID))
}

// rule decides a request against the line as it is now (nil: not protected).
type rule func(ctx context.Context, line *dom.Line) (dom.Decision, error)

func simChangeRule(_ context.Context, line *dom.Line) (dom.Decision, error) {
	return dom.DecideSIMChange(line), nil
}

func (u *usecase) cancellationRule(tenantID string) rule {
	return func(ctx context.Context, line *dom.Line) (dom.Decision, error) {
		anyLocked := false
		if line == nil {
			var err error
			if anyLocked, err = u.repo.AnyAccountLocked(ctx, tenantID); err != nil {
				return dom.Decision{}, err
			}
		}
		return dom.DecideCancellation(line, anyLocked), nil
	}
}

func (u *usecase) check(ctx context.Context, requestType string, in LineCheck, r rule) (dom.Decision, error) {
	msisdn, known, err := requestNumber(in.MSISDN)
	if err != nil {
		return dom.Decision{}, err
	}
	return u.decide(ctx, requestType, in.TenantID, in.ConnectorID, msisdn, known, r)
}

// requestNumber normalises the number of an incoming request. A number that is
// not a US number is kept as its digits so an agent sees it, but is never
// looked up (known false). A request with no digits at all is refused.
func requestNumber(raw string) (msisdn string, known bool, err error) {
	if n, err := dom.NormalizeMSISDN(raw); err == nil {
		return n, true, nil
	}
	if d := digitsOnly(raw, 15); d != "" {
		return d, false, nil
	}
	return "", false, dom.ErrInvalidMSISDN
}

// decide reads the line, decides, records the request and publishes its event,
// all in one transaction.
func (u *usecase) decide(ctx context.Context, requestType, tenantID, connectorID, msisdn string, known bool, r rule) (dom.Decision, error) {
	var decision dom.Decision
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var line *dom.Line
		if known {
			var err error
			if line, err = u.repo.ActiveLine(ctx, tenantID, msisdn); err != nil {
				return err
			}
		}
		d, err := r(ctx, line)
		if err != nil {
			return err
		}
		decision = d
		rec := &dom.RequestRecord{
			RequestType: requestType, TenantID: tenantID, MSISDN: msisdn, ConnectorID: connectorID,
			AnsweredCode: d.Code, Reason: d.Reason, ReviewStatus: d.Review,
			CorrelationID: postgres.GetCorrelationID(ctx),
		}
		if line != nil {
			rec.BrandID, rec.ProtectionID = line.Protection.BrandID, line.Protection.ProtectionID
		}
		if err := u.repo.RecordRequest(ctx, rec); err != nil {
			return err
		}
		decision.RequestID = rec.RequestID
		eventType := "customer.protection_request.answered.v1"
		if d.Review == dom.ReviewOpen {
			// The agent alert: a held request waits for a person.
			eventType = "customer.protection_request.held.v1"
		}
		return u.publish(ctx, "ProtectionRequest", rec.RequestID, eventType, requestEvent(rec))
	})
	if err != nil {
		return dom.Decision{}, err
	}
	return decision, nil
}

// confirm rechecks an allowed request of one type. It runs in one transaction with the request row locked, so
// two rechecks of one request are recorded one after the other.
func (u *usecase) confirm(ctx context.Context, requestType, tenantID, requestID string, r rule) (dom.Decision, error) {
	var decision dom.Decision
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		v, err := u.repo.GetRequest(ctx, tenantID, requestID)
		if err != nil {
			return err
		}
		if v == nil {
			return dom.ErrNotFound
		}
		if v.RequestType != requestType || v.AnsweredCode != dom.AnswerAllowed {
			return dom.ErrNotConfirmable
		}
		line, err := u.repo.ActiveLine(ctx, tenantID, v.MSISDN)
		if err != nil {
			return err
		}
		current, err := r(ctx, line)
		if err != nil {
			return err
		}
		decision = dom.Confirm(v, line, current)
		now := u.now().UTC()
		v.ConfirmedAt, v.ConfirmCode, v.ConfirmReason = &now, decision.Code, decision.Reason
		if err := u.repo.RecordConfirmation(ctx, v); err != nil {
			return err
		}
		ev := requestEvent(v)
		ev["confirm_code"], ev["confirm_reason"], ev["confirmed_at"] = v.ConfirmCode, v.ConfirmReason, now
		return u.publish(ctx, "ProtectionRequest", v.RequestID, "customer.protection_request.confirmed.v1", ev)
	})
	if err != nil {
		return dom.Decision{}, err
	}
	return decision, nil
}

func (u *usecase) ListOpenRequests(ctx context.Context, tenantID string, limit int) ([]dom.RequestRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.ListOpenRequests(ctx, tenantID, limit)
}

func (u *usecase) ResolveRequest(ctx context.Context, tenantID, requestID, note, resolvedBy string) (*dom.RequestRecord, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, dom.ErrNoteRequired
	}
	var out *dom.RequestRecord
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		v, err := u.repo.GetRequest(ctx, tenantID, requestID)
		if err != nil {
			return err
		}
		if v == nil {
			return dom.ErrNotFound
		}
		now := u.now().UTC()
		v.ResolvedAt, v.ResolvedBy, v.ResolutionNote = &now, resolvedBy, note
		if err := u.repo.ResolveRequest(ctx, v); err != nil {
			return err
		}
		v.ReviewStatus = dom.ReviewResolved
		out = v
		return u.publish(ctx, "ProtectionRequest", v.RequestID, "customer.protection_request.resolved.v1", requestEvent(v))
	})
	return out, err
}

func (u *usecase) CreateProtection(ctx context.Context, in CreateProtectionInput) (*dom.Protection, error) {
	msisdn, err := dom.NormalizeMSISDN(in.MSISDN)
	if err != nil {
		return nil, err
	}
	p := &dom.Protection{TenantID: in.TenantID, AccountID: in.AccountID, MSISDN: msisdn,
		CreatedBy: in.Actor, UpdatedBy: in.Actor, CorrelationID: postgres.GetCorrelationID(ctx)}
	changes, err := u.apply(p, &in.PIN, in.PortOut, in.SIMChange, in.Actor, true)
	if err != nil {
		return nil, err
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.accounts.GetByID(ctx, in.TenantID, in.AccountID)
		if err != nil {
			return err
		}
		if a == nil {
			return dom.ErrAccountNotFound
		}
		p.BrandID = a.BrandID
		if err := u.repo.CreateProtection(ctx, p); err != nil {
			return err
		}
		return u.publish(ctx, "LineProtection", p.ProtectionID, "customer.line_protection.created.v1", protectionEvent(p, changes))
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (u *usecase) GetProtection(ctx context.Context, tenantID, protectionID string) (*dom.Protection, error) {
	p, err := u.repo.GetProtection(ctx, tenantID, protectionID)
	if err == nil && p == nil {
		err = dom.ErrNotFound
	}
	return p, err
}

func (u *usecase) ListProtections(ctx context.Context, tenantID, accountID string) ([]dom.Protection, error) {
	return u.repo.ListProtectionsByAccount(ctx, tenantID, accountID)
}

func (u *usecase) ChangeProtection(ctx context.Context, in ChangeProtectionInput) (*dom.Protection, error) {
	var out *dom.Protection
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetProtection(ctx, in.TenantID, in.ProtectionID)
		if err != nil {
			return err
		}
		if p == nil {
			return dom.ErrNotFound
		}
		if p.Version != in.Version {
			return dom.ErrVersionConflict
		}
		changes, err := u.apply(p, in.PIN, in.PortOut, in.SIMChange, in.Actor, false)
		if err != nil {
			return err
		}
		out = p
		if !changes.any() {
			return nil
		}
		p.UpdatedBy = in.Actor
		if err := u.repo.UpdateProtection(ctx, p); err != nil {
			return err
		}
		return u.publish(ctx, "LineProtection", p.ProtectionID, "customer.line_protection.changed.v1", protectionEvent(p, changes))
	})
	return out, err
}

func (u *usecase) NumberChanged(ctx context.Context, in NumberChange) error {
	old, err := dom.NormalizeMSISDN(in.OldMSISDN)
	if err != nil {
		return err
	}
	msisdn, err := dom.NormalizeMSISDN(in.NewMSISDN)
	if err != nil {
		return err
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.MoveNumber(ctx, in.TenantID, in.CustomerID, old, msisdn, in.Actor)
		if err != nil || p == nil {
			return err
		}
		event := protectionEvent(p, changeSet{})
		event["old_msisdn_masked"] = dom.MaskMSISDN(old)
		return u.publish(ctx, "LineProtection", p.ProtectionID, "customer.line_protection.number_changed.v1", event)
	})
}

type changeSet struct{ pin, portOut, simChange bool }

func (c changeSet) any() bool { return c.pin || c.portOut || c.simChange }

// apply sets a PIN and the locks on p. On creation a lock is applied only when
// turned on; on a change only when its state differs.
func (u *usecase) apply(p *dom.Protection, pin *string, portOut, simChange *LockChange, actor string, creating bool) (changeSet, error) {
	var c changeSet
	if pin != nil && (!creating || *pin != "") {
		if err := u.setPIN(p, *pin); err != nil {
			return c, err
		}
		c.pin = true
	}
	now := u.now().UTC()
	if portOut != nil && (portOut.Locked != p.PortOutLocked || (creating && portOut.Locked)) {
		reason, err := lockReason(portOut.Reason)
		if err != nil {
			return c, err
		}
		p.PortOutLocked, p.PortLockChangedAt, p.PortLockChangedBy, p.PortLockReason = portOut.Locked, &now, actor, reason
		c.portOut = true
	}
	if simChange != nil && (simChange.Locked != p.SIMChangeLocked || (creating && simChange.Locked)) {
		reason, err := lockReason(simChange.Reason)
		if err != nil {
			return c, err
		}
		p.SIMChangeLocked, p.SIMLockChangedAt, p.SIMLockChangedBy, p.SIMLockReason = simChange.Locked, &now, actor, reason
		c.simChange = true
	}
	return c, nil
}

func lockReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", dom.ErrInvalidReason
	}
	return reason, nil
}

func (u *usecase) setPIN(p *dom.Protection, pin string) error {
	pin = strings.TrimSpace(pin)
	if err := dom.ValidatePIN(pin); err != nil {
		return err
	}
	h, err := u.hash(pin)
	if err != nil {
		return err
	}
	now := u.now().UTC()
	p.PINHash, p.PINSetAt = h, &now
	return nil
}

// publish records the change in the Evidence Ledger, stores the evidence id
// on the row, then writes the event to the outbox with that id. It runs inside
// the caller's transaction: if the ledger refuses, nothing is committed. If the
// commit fails after the ledger recorded, the ledger keeps evidence of an
// attempt, which is not a change of state.
func (u *usecase) publish(ctx context.Context, aggregateType, aggregateID, eventType string, payload map[string]any) error {
	payload["event_type"] = eventType
	evidenceID, err := u.recordEvidence(ctx, aggregateType, aggregateID, payload)
	if err != nil {
		return err
	}
	payload["evidence_id"] = evidenceID
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: aggregateType, AggregateID: aggregateID,
		EventType: eventType, PayloadJSON: string(body), Status: "PENDING",
	})
}

// recordEvidence appends the change to the Evidence Ledger and stamps the
// returned id on the row. Without a real id the change is refused.
func (u *usecase) recordEvidence(ctx context.Context, aggregateType, aggregateID string, payload map[string]any) (string, error) {
	tenantID, _ := payload["tenant_id"].(string)
	brandID, _ := payload["brand_id"].(string)
	evidenceID, err := evidenceclient.Record(ctx, u.evidence, &evidenceclient.AppendRequest{
		AggregateType: aggregateType, AggregateID: aggregateID, ProducerService: ProducerService,
		OccurredAt: u.now().UTC(), Payload: payload,
		CorrelationID: postgres.GetCorrelationID(ctx), TenantID: tenantID, BrandID: brandID,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
	}
	if err := u.repo.SetEvidenceID(ctx, aggregateType, tenantID, aggregateID, evidenceID); err != nil {
		return "", err
	}
	return evidenceID, nil
}

// Events carry the masked number only, and never a PIN, PIN hash or the
// account number a gaining carrier gave.
func requestEvent(v *dom.RequestRecord) map[string]any {
	return map[string]any{
		"request_id": v.RequestID, "request_type": v.RequestType, "tenant_id": v.TenantID, "brand_id": v.BrandID,
		"protection_id": v.ProtectionID, "msisdn_masked": dom.MaskMSISDN(v.MSISDN),
		"connector_id": v.ConnectorID, "answered_code": v.AnsweredCode, "reason": v.Reason,
		"review_status": v.ReviewStatus, "occurred_at": v.CreatedAt,
	}
}

func protectionEvent(p *dom.Protection, c changeSet) map[string]any {
	return map[string]any{
		"protection_id": p.ProtectionID, "tenant_id": p.TenantID, "brand_id": p.BrandID,
		"account_id": p.AccountID, "msisdn_masked": dom.MaskMSISDN(p.MSISDN),
		"pin_set": p.PINHash != "", "pin_changed": c.pin,
		"port_out_locked": p.PortOutLocked, "port_lock_changed": c.portOut, "port_lock_reason": p.PortLockReason,
		"sim_change_locked": p.SIMChangeLocked, "sim_lock_changed": c.simChange, "sim_lock_reason": p.SIMLockReason,
		"actor": p.UpdatedBy, "version": p.Version,
	}
}

func (u *usecase) SummariseRequests(ctx context.Context, tenantID, requestType string, from, to time.Time) (*dom.RequestSummary, error) {
	if !dom.ValidRequestType(requestType) {
		return nil, dom.ErrInvalidType
	}
	if !to.After(from) {
		return nil, dom.ErrInvalidPeriod
	}
	return u.repo.SummariseRequests(ctx, tenantID, requestType, from, to)
}

// RecordMeasure records a deployed measure and publishes it.
func (u *usecase) RecordMeasure(ctx context.Context, m *dom.Measure) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.CreateMeasure(ctx, m); err != nil {
			return err
		}
		return u.publish(ctx, "ProtectionMeasure", m.MeasureID, "customer.protection_measure.deployed.v1", measureEvent(m))
	})
}

func (u *usecase) ListMeasures(ctx context.Context, tenantID string, from, to time.Time) ([]dom.Measure, error) {
	if !from.IsZero() && !to.After(from) {
		return nil, dom.ErrInvalidPeriod
	}
	return u.repo.ListMeasures(ctx, tenantID, from, to)
}

func (u *usecase) RetireMeasure(ctx context.Context, in RetireMeasureInput) (*dom.Measure, error) {
	var out *dom.Measure
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		m, err := u.repo.GetMeasure(ctx, in.TenantID, in.MeasureID)
		if err != nil {
			return err
		}
		if m == nil {
			return dom.ErrNotFound
		}
		if m.Version != in.Version {
			return dom.ErrVersionConflict
		}
		if err := m.Retire(in.RetiredAt.UTC(), in.Reason, in.Actor); err != nil {
			return err
		}
		if err := u.repo.RetireMeasure(ctx, m); err != nil {
			return err
		}
		out = m
		return u.publish(ctx, "ProtectionMeasure", m.MeasureID, "customer.protection_measure.retired.v1", measureEvent(m))
	})
	return out, err
}

func measureEvent(m *dom.Measure) map[string]any {
	return map[string]any{
		"measure_id": m.MeasureID, "tenant_id": m.TenantID, "brand_id": m.BrandID, "name": m.Name,
		"applies_to": m.AppliesTo, "deployed_at": m.DeployedAt, "retired_at": m.RetiredAt,
		"retirement_reason": m.RetirementReason, "actor": m.CreatedBy, "version": m.Version,
	}
}

func digitsOnly(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' && b.Len() < max {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// PlaceAlertHoldInput withholds ordinary alerts on one protected line.
type PlaceAlertHoldInput struct {
	TenantID     string
	ProtectionID string
	CaseRef      string
	Actor        string
}

// ReleaseAlertHoldInput ends a hold. Version is the version the caller read.
type ReleaseAlertHoldInput struct {
	TenantID string
	HoldID   string
	Version  int
	Note     string
	Actor    string
}

func (u *usecase) PlaceAlertHold(ctx context.Context, in PlaceAlertHoldInput) (*dom.AlertHold, error) {
	in.CaseRef = strings.TrimSpace(in.CaseRef)
	if !dom.ValidCaseRef(in.CaseRef) {
		return nil, dom.ErrInvalidCaseRef
	}
	var out *dom.AlertHold
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetProtection(ctx, in.TenantID, in.ProtectionID)
		if err != nil {
			return err
		}
		if p == nil {
			return dom.ErrNotFound
		}
		h := &dom.AlertHold{TenantID: in.TenantID, BrandID: p.BrandID, ProtectionID: p.ProtectionID,
			ReasonCode: dom.HoldReasonSafeConnections, CaseRef: in.CaseRef, PlacedAt: u.now().UTC(), PlacedBy: in.Actor}
		if err := u.repo.CreateAlertHold(ctx, h); err != nil {
			return err
		}
		out = h
		_, err = u.recordEvidence(ctx, "LineAlertHold", h.HoldID, holdEvidence(h, "PLACED"))
		return err
	})
	return out, err
}

func (u *usecase) ReleaseAlertHold(ctx context.Context, in ReleaseAlertHoldInput) (*dom.AlertHold, error) {
	var out *dom.AlertHold
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := u.repo.GetAlertHold(ctx, in.TenantID, in.HoldID)
		if err != nil {
			return err
		}
		if h == nil {
			return dom.ErrNotFound
		}
		if h.Version != in.Version {
			return dom.ErrVersionConflict
		}
		if err := h.Release(u.now().UTC(), in.Note, in.Actor); err != nil {
			return err
		}
		if err := u.repo.ReleaseAlertHold(ctx, h); err != nil {
			return err
		}
		out = h
		_, err = u.recordEvidence(ctx, "LineAlertHold", h.HoldID, holdEvidence(h, "RELEASED"))
		return err
	})
	return out, err
}

func (u *usecase) ListAlertHolds(ctx context.Context, tenantID, protectionID string) ([]dom.AlertHold, error) {
	return u.repo.ListAlertHolds(ctx, tenantID, protectionID)
}

func (u *usecase) AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error) {
	n, err := dom.NormalizeMSISDN(msisdn)
	if err != nil {
		return false, err
	}
	return u.repo.AlertWithheld(ctx, tenantID, n)
}

func (u *usecase) AccountHeld(ctx context.Context, tenantID, accountID string) (bool, error) {
	return u.repo.AccountLocked(ctx, tenantID, accountID)
}

// holdEvidence names the hold, the line's protection and who acted. It carries
// no number, no case detail and no release note.
func holdEvidence(h *dom.AlertHold, action string) map[string]any {
	return map[string]any{
		"hold_id": h.HoldID, "tenant_id": h.TenantID, "brand_id": h.BrandID, "protection_id": h.ProtectionID,
		"reason_code": h.ReasonCode, "case_ref": h.CaseRef, "action": action, "status": h.Status,
		"placed_at": h.PlacedAt, "placed_by": h.PlacedBy, "released_at": h.ReleasedAt, "released_by": h.ReleasedBy,
	}
}

func (u *usecase) ProtectionFor(ctx context.Context, tenantID, msisdn string) (string, error) {
	n, err := dom.NormalizeMSISDN(msisdn)
	if err != nil {
		return "", err
	}
	line, err := u.repo.ActiveLine(ctx, tenantID, n)
	if err != nil || line == nil {
		return "", err
	}
	return line.Protection.ProtectionID, nil
}
