// Package portout answers port-out validations and manages each line's
// port-out protection (D08, backend #196).
package portout

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/outbox"
	dom "zoikonex/customer-account/internal/domain/portout"
	"zoikonex/customer-account/internal/repository/postgres"
)

// AccountReader reads the account a protection belongs to.
type AccountReader interface {
	GetByID(ctx context.Context, tenantID, accountID string) (*account.Account, error)
}

// Usecase is the port-out API of customer-account.
type Usecase interface {
	Validate(ctx context.Context, req dom.Request) (dom.Decision, error)
	ListOpenValidations(ctx context.Context, tenantID string, limit int) ([]dom.Validation, error)
	ResolveValidation(ctx context.Context, tenantID, validationID, note, resolvedBy string) (*dom.Validation, error)

	CreateProtection(ctx context.Context, in CreateProtectionInput) (*dom.Protection, error)
	GetProtection(ctx context.Context, tenantID, protectionID string) (*dom.Protection, error)
	ListProtections(ctx context.Context, tenantID, accountID string) ([]dom.Protection, error)
	ChangeProtection(ctx context.Context, in ChangeProtectionInput) (*dom.Protection, error)
}

// CreateProtectionInput registers a line. PIN and Locked are optional: a line
// without a PIN is held (never released) until one is set.
type CreateProtectionInput struct {
	TenantID   string
	AccountID  string
	MSISDN     string
	PIN        string
	Locked     bool
	LockReason string
	Actor      string
}

// ChangeProtectionInput sets a new PIN and/or the lock. Version is the version
// the caller read; a stale version is refused.
type ChangeProtectionInput struct {
	TenantID     string
	ProtectionID string
	Version      int
	PIN          *string
	Locked       *bool
	LockReason   string
	Actor        string
}

type usecase struct {
	repo     dom.Repository
	accounts AccountReader
	outbox   outbox.OutboxRepository
	tx       postgres.TxManager
	now      func() time.Time
	hash     func(pin string) (string, error)
	match    dom.PINMatcher
}

// New builds the usecase with bcrypt for PINs.
func New(repo dom.Repository, accounts AccountReader, ob outbox.OutboxRepository, tx postgres.TxManager) Usecase {
	return &usecase{
		repo: repo, accounts: accounts, outbox: ob, tx: tx,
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

// Validate decides and records a validation in one transaction. If it cannot
// be recorded, it returns an error and the caller answers its own fallback
// (never 7A): a released number always leaves a record.
func (u *usecase) Validate(ctx context.Context, req dom.Request) (dom.Decision, error) {
	var decision dom.Decision
	msisdn, err := dom.NormalizeMSISDN(req.MSISDN)
	if err != nil {
		// Not a number we could hold. Recorded under its digits so an agent
		// sees it; held, never released.
		msisdn = digitsOnly(req.MSISDN, 15)
		if msisdn == "" {
			return dom.Decision{}, dom.ErrInvalidMSISDN
		}
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var line *dom.Line
		failures := 0
		if len(msisdn) == 10 {
			if line, err = u.repo.LineForValidation(ctx, req.TenantID, msisdn); err != nil {
				return err
			}
			if line != nil {
				since := u.now().Add(-dom.FailureWindow)
				if failures, err = u.repo.CountFailures(ctx, req.TenantID, msisdn, since); err != nil {
					return err
				}
			}
		}
		decision = dom.Decide(req, line, failures, u.match)

		v := &dom.Validation{
			TenantID: req.TenantID, MSISDN: msisdn, ConnectorID: req.ConnectorID,
			AnsweredCode: decision.Code, Reason: decision.Reason, ReviewStatus: decision.Review,
			CorrelationID: postgres.GetCorrelationID(ctx),
		}
		if line != nil {
			v.BrandID, v.ProtectionID = line.Protection.BrandID, line.Protection.ProtectionID
		}
		if err := u.repo.RecordValidation(ctx, v); err != nil {
			return err
		}
		eventType := "customer.port_out_validation.answered.v1"
		if decision.Review == dom.ReviewOpen {
			// The agent alert: a held request waits for a person.
			eventType = "customer.port_out_validation.held.v1"
		}
		return u.publish(ctx, "PortOutValidation", v.ValidationID, eventType, validationEvent(v))
	})
	if err != nil {
		return dom.Decision{}, err
	}
	return decision, nil
}

func (u *usecase) ListOpenValidations(ctx context.Context, tenantID string, limit int) ([]dom.Validation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.ListOpenValidations(ctx, tenantID, limit)
}

func (u *usecase) ResolveValidation(ctx context.Context, tenantID, validationID, note, resolvedBy string) (*dom.Validation, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, dom.ErrNoteRequired
	}
	var out *dom.Validation
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		v, err := u.repo.GetValidation(ctx, tenantID, validationID)
		if err != nil {
			return err
		}
		if v == nil {
			return dom.ErrNotFound
		}
		now := u.now().UTC()
		v.ResolvedAt, v.ResolvedBy, v.ResolutionNote = &now, resolvedBy, note
		if err := u.repo.ResolveValidation(ctx, v); err != nil {
			return err
		}
		v.ReviewStatus = dom.ReviewResolved
		out = v
		return u.publish(ctx, "PortOutValidation", v.ValidationID, "customer.port_out_validation.resolved.v1", validationEvent(v))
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
	if in.PIN != "" {
		if err := u.setPIN(p, in.PIN); err != nil {
			return nil, err
		}
	}
	if in.Locked {
		if err := u.setLock(p, true, in.LockReason, in.Actor); err != nil {
			return nil, err
		}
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
		return u.publish(ctx, "PortOutProtection", p.ProtectionID, "customer.port_out_protection.created.v1",
			protectionEvent(p, p.PINHash != "", p.Locked))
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
		pinChanged, lockChanged := false, false
		if in.PIN != nil {
			if err := u.setPIN(p, *in.PIN); err != nil {
				return err
			}
			pinChanged = true
		}
		if in.Locked != nil && *in.Locked != p.Locked {
			if err := u.setLock(p, *in.Locked, in.LockReason, in.Actor); err != nil {
				return err
			}
			lockChanged = true
		}
		if !pinChanged && !lockChanged {
			out = p
			return nil
		}
		p.UpdatedBy = in.Actor
		if err := u.repo.UpdateProtection(ctx, p); err != nil {
			return err
		}
		out = p
		return u.publish(ctx, "PortOutProtection", p.ProtectionID, "customer.port_out_protection.changed.v1",
			protectionEvent(p, pinChanged, lockChanged))
	})
	return out, err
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

func (u *usecase) setLock(p *dom.Protection, locked bool, reason, actor string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return dom.ErrInvalidReason
	}
	now := u.now().UTC()
	p.Locked, p.LockChangedAt, p.LockChangedBy, p.LockReason = locked, &now, actor, reason
	return nil
}

func (u *usecase) publish(ctx context.Context, aggregateType, aggregateID, eventType string, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: aggregateType, AggregateID: aggregateID,
		EventType: eventType, PayloadJSON: string(body), Status: "PENDING",
	})
}

// Events carry the masked number only, and never a PIN, PIN hash or the
// account number the gaining carrier gave.
func validationEvent(v *dom.Validation) map[string]any {
	return map[string]any{
		"validation_id": v.ValidationID, "tenant_id": v.TenantID, "brand_id": v.BrandID,
		"protection_id": v.ProtectionID, "msisdn_masked": dom.MaskMSISDN(v.MSISDN),
		"connector_id": v.ConnectorID, "answered_code": v.AnsweredCode, "reason": v.Reason,
		"review_status": v.ReviewStatus, "occurred_at": v.CreatedAt,
	}
}

func protectionEvent(p *dom.Protection, pinChanged, lockChanged bool) map[string]any {
	return map[string]any{
		"protection_id": p.ProtectionID, "tenant_id": p.TenantID, "brand_id": p.BrandID,
		"account_id": p.AccountID, "msisdn_masked": dom.MaskMSISDN(p.MSISDN),
		"pin_set": p.PINHash != "", "pin_changed": pinChanged,
		"port_out_locked": p.Locked, "lock_changed": lockChanged, "lock_reason": p.LockReason,
		"actor": p.UpdatedBy, "version": p.Version,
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
