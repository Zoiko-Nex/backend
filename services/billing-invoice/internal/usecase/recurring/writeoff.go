package recurring

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// WriteOffSettings answers the tenant's choice; no approval mode until it makes one.
func (u *Usecase) WriteOffSettings(ctx context.Context, tenantID string) (*dom.WriteOffSettings, error) {
	s, err := u.Repo.WriteOffSettings(ctx, tenantID)
	if errors.Is(err, dom.ErrNotFound) {
		return &dom.WriteOffSettings{TenantID: tenantID}, nil
	}
	return s, err
}

// SaveWriteOffSettings is the tenant's own decision: a super admin who could make
// it would be giving themselves the tenant's permission.
func (u *Usecase) SaveWriteOffSettings(ctx context.Context, s dom.WriteOffSettings, superAdmin bool) (*dom.WriteOffSettings, error) {
	switch {
	case s.UpdatedBy == "":
		return nil, dom.ErrIdentityRequired
	case superAdmin:
		return nil, dom.ErrTenantOwnDecision
	case strings.TrimSpace(s.Reason) == "":
		return nil, dom.Invalid("reason is required")
	}
	if err := s.Validate(u.Now()); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.SaveWriteOffSettings(ctx, &s); err != nil {
			return err
		}
		return u.emit(ctx, "WriteOffSettings", s.TenantID, "billing.write_off_settings.saved.v1", s.TenantID, "", map[string]any{
			"tenant_id": s.TenantID, "settings": s, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return &s, err
}

// WriteOff takes what a bill still owes, or part of it, off the books. amount 0
// is all of it. The tenant's choice decides whether it is posted at once, left for
// a second person, or refused; a super admin needs the tenant's permission.
func (u *Usecase) WriteOff(ctx context.Context, tenantID, invoiceID, reference string, amount int64, reason, actor string, superAdmin bool) (*dom.WriteOff, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(reason) == "":
		return nil, dom.Invalid("reason is required")
	case amount < 0:
		return nil, dom.Invalid("amount_minor_units cannot be negative")
	}
	var w *dom.WriteOff
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		mode, err := u.writeOffMode(ctx, tenantID, superAdmin)
		if err != nil {
			return err
		}
		owed, err := u.Repo.LockBalance(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		inv, err := u.issued(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if amount == 0 {
			amount = owed.Outstanding()
		}
		if err := writable(owed, amount); err != nil {
			return err
		}
		w = &dom.WriteOff{TenantID: tenantID, BrandID: inv.BrandID, Region: inv.DataResidencyRegion, InvoiceID: invoiceID,
			InvoiceNumber: inv.InvoiceNumber, Reference: reference, Amount: amount, CurrencyCode: inv.CurrencyCode, Reason: reason, ApprovalMode: mode, RequestedBy: actor}
		if err := u.Repo.AddWriteOff(ctx, w); err != nil {
			return err
		}
		if mode != dom.DualControl {
			return u.post(ctx, w, actor, "")
		}
		return u.emitWriteOff(ctx, w, "requested")
	})
	return w, err
}

func (u *Usecase) writeOffMode(ctx context.Context, tenantID string, superAdmin bool) (string, error) {
	s, err := u.WriteOffSettings(ctx, tenantID)
	if err != nil {
		return "", err
	}
	return s.ModeFor(superAdmin, u.Now())
}

// DecideWriteOff posts or rejects a waiting write-off. It keeps the rule it was
// asked under: the person who asked cannot approve it, even if the tenant has
// since chosen one person. A super admin needs the tenant's permission for either.
func (u *Usecase) DecideWriteOff(ctx context.Context, tenantID, id string, approve bool, note, actor string, superAdmin bool) (*dom.WriteOff, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case !approve && strings.TrimSpace(note) == "":
		return nil, dom.Invalid("note is required: say why it is rejected")
	}
	var w *dom.WriteOff
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if w, err = u.Repo.LockWriteOff(ctx, tenantID, id); err != nil {
			return err
		}
		if w.Status != dom.WriteOffPending {
			return fmt.Errorf("%w: this write-off is already %s", dom.ErrConflict, strings.ToLower(w.Status))
		}
		if superAdmin {
			if _, err := u.writeOffMode(ctx, tenantID, true); err != nil {
				return err
			}
		}
		if approve {
			if !superAdmin && strings.EqualFold(w.RequestedBy, actor) {
				return dom.ErrSelfApproval
			}
			return u.post(ctx, w, actor, note)
		}
		now := u.Now().UTC()
		w.Status, w.DecidedBy, w.DecidedAt, w.DecisionNote = dom.WriteOffRejected, actor, &now, note
		if err := u.Repo.DecideWriteOff(ctx, w); err != nil {
			return err
		}
		return u.emitWriteOff(ctx, w, "rejected")
	})
	return w, err
}

func (u *Usecase) WriteOffs(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]dom.WriteOff, error) {
	return u.Repo.ListWriteOffs(ctx, tenantID, invoiceID, status, limit, offset)
}

// post takes the amount off the bill, inside the caller's transaction. The
// balance is checked again: the customer may have paid since it was asked.
func (u *Usecase) post(ctx context.Context, w *dom.WriteOff, approver, note string) error {
	owed, err := u.Repo.LockBalance(ctx, w.TenantID, w.InvoiceID)
	if err != nil {
		return err
	}
	if err := writable(owed, w.Amount); err != nil {
		return err
	}
	inv, err := u.issued(ctx, w.TenantID, w.InvoiceID)
	if err != nil {
		return err
	}
	if w.EvidenceID, err = u.record(ctx, inv, "write_off", map[string]any{"write_off_id": w.ID, "amount_minor_units": w.Amount,
		"reason": w.Reason, "approval_mode": w.ApprovalMode, "requested_by": w.RequestedBy, "approved_by": approver}); err != nil {
		return err
	}
	now := u.Now().UTC()
	w.Status, w.DecidedBy, w.DecidedAt, w.DecisionNote = dom.WriteOffPosted, approver, &now, note
	if err := u.Repo.DecideWriteOff(ctx, w); err != nil {
		return err
	}
	return u.receive(ctx, &dom.Receipt{TenantID: w.TenantID, InvoiceID: w.InvoiceID, Kind: dom.ReceiptWriteOff, Reference: w.ID,
		AmountMinorUnits: w.Amount, CurrencyCode: w.CurrencyCode, Reason: w.Reason, EvidenceID: w.EvidenceID, CreatedBy: approver, OccurredAt: now})
}

func writable(owed dom.Balance, amount int64) error {
	if owed.Outstanding() <= 0 || amount > owed.Outstanding() {
		return fmt.Errorf("%w: the invoice owes %d minor units", dom.ErrConflict, max(owed.Outstanding(), 0))
	}
	return nil
}

func (u *Usecase) issued(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error) {
	inv, err := u.Invoices.GetInvoice(ctx, tenantID, invoiceID)
	switch {
	case err != nil:
		return nil, err
	case inv == nil:
		return nil, dom.ErrNotFound
	case inv.Status != billing.StatusIssued:
		return nil, fmt.Errorf("%w: the invoice is %s, not ISSUED", dom.ErrConflict, inv.Status)
	}
	return inv, nil
}

func (u *Usecase) emitWriteOff(ctx context.Context, w *dom.WriteOff, what string) error {
	return u.emit(ctx, "WriteOff", w.ID, "billing.write_off."+what+".v1", w.TenantID, w.BrandID, map[string]any{
		"tenant_id": w.TenantID, "write_off": w, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
