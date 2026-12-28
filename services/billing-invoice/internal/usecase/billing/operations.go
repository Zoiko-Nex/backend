package billing

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

var errInvoiceNotFound = errors.New("invoice not found")

// ─── Invoices ─────────────────────────────────────────────────────────────────

func (u *billingUsecase) CancelInvoice(ctx context.Context, tenantID, invoiceID, reason, evidenceID string) (*billing.Invoice, error) {
	var invoice *billing.Invoice
	causationID, _, _, actor := requestTrail(ctx)
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errInvoiceNotFound
		}
		event, err := inv.Cancel(reason, causationID, evidenceID, actor)
		if err != nil {
			return err
		}
		// SetInvoiceStatus persists only the status/evidence transition and never
		// touches monetary columns — issued-invoice amounts stay immutable (P1-6).
		if err := u.repo.SetInvoiceStatus(ctx, inv); err != nil {
			return err
		}
		if err := u.emit(ctx, "Invoice", inv.InvoiceID, event.EventType, event, tenantID, inv.BrandID); err != nil {
			return err
		}
		invoice = inv
		return nil
	})
	return invoice, err
}

func (u *billingUsecase) ListInvoices(ctx context.Context, tenantID, accountID, number string, limit, offset int) ([]*billing.Invoice, error) {
	return u.repo.ListInvoices(ctx, tenantID, accountID, number, limit, offset)
}

// ─── Bill cycles ──────────────────────────────────────────────────────────────

func (u *billingUsecase) OpenBillCycle(ctx context.Context, tenantID, brandID, accountID, customerID, cycleType, jurisdictionCode string, cycleStartAt, cycleEndAt time.Time) (*billing.BillCycle, error) {
	var cycle *billing.BillCycle
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c := &billing.BillCycle{}
		event, err := c.Open(uuid.NewString(), tenantID, brandID, accountID, customerID, cycleType, "us-east-1", jurisdictionCode, "", cycleStartAt, cycleEndAt)
		if err != nil {
			return err
		}
		if err := u.repo.CreateBillCycle(ctx, c); err != nil {
			return err
		}
		if err := u.emit(ctx, "BillCycle", c.BillCycleID, event.EventType, event, tenantID, brandID); err != nil {
			return err
		}
		cycle = c
		return nil
	})
	return cycle, err
}

func (u *billingUsecase) CloseBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error) {
	var cycle *billing.BillCycle
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetBillCycle(ctx, tenantID, billCycleID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("bill cycle not found")
		}
		event, err := c.Close()
		if err != nil {
			return err
		}
		if err := u.repo.UpdateBillCycle(ctx, c); err != nil {
			return err
		}
		if err := u.emit(ctx, "BillCycle", c.BillCycleID, event.EventType, event, tenantID, c.BrandID); err != nil {
			return err
		}
		cycle = c
		return nil
	})
	return cycle, err
}

func (u *billingUsecase) GetBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error) {
	c, err := u.repo.GetBillCycle(ctx, tenantID, billCycleID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("bill cycle not found")
	}
	return c, nil
}

func (u *billingUsecase) ListBillCycles(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*billing.BillCycle, error) {
	return u.repo.ListBillCycles(ctx, tenantID, accountID, limit, offset)
}

// ─── Credit / debit notes ─────────────────────────────────────────────────────

func (u *billingUsecase) CreateCreditNote(ctx context.Context, tenantID, invoiceID, noteNumber, reasonCode, reasonDescription string, amountMinorUnits, taxCreditMinorUnits int64, evidenceID string) (*billing.CreditNote, error) {
	var note *billing.CreditNote
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errInvoiceNotFound
		}
		if noteNumber == "" {
			noteNumber = "CN-" + time.Now().UTC().Format("20060102150405")
		}
		cn, event, err := billing.NewCreditNote(uuid.NewString(), inv, noteNumber, reasonCode, reasonDescription, amountMinorUnits, taxCreditMinorUnits, "", evidenceID, "")
		if err != nil {
			return err
		}
		if err := u.repo.CreateCreditNote(ctx, cn); err != nil {
			return err
		}
		if err := u.emit(ctx, "CreditNote", cn.CreditNoteID, event.EventType, event, tenantID, cn.BrandID); err != nil {
			return err
		}
		if err := u.balance(ctx, tenantID, invoiceID); err != nil {
			return err
		}
		note = cn
		return nil
	})
	return note, err
}

func (u *billingUsecase) ListCreditNotes(ctx context.Context, tenantID, invoiceID string) ([]*billing.CreditNote, error) {
	return u.repo.ListCreditNotesByInvoice(ctx, tenantID, invoiceID)
}

func (u *billingUsecase) CreateDebitNote(ctx context.Context, tenantID, invoiceID, noteNumber, reasonCode, reasonDescription string, amountMinorUnits, taxDebitMinorUnits int64, evidenceID string) (*billing.DebitNote, error) {
	var note *billing.DebitNote
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errInvoiceNotFound
		}
		if noteNumber == "" {
			noteNumber = "DN-" + time.Now().UTC().Format("20060102150405")
		}
		dn, event, err := billing.NewDebitNote(uuid.NewString(), inv, noteNumber, reasonCode, reasonDescription, amountMinorUnits, taxDebitMinorUnits, "", evidenceID, "")
		if err != nil {
			return err
		}
		if err := u.repo.CreateDebitNote(ctx, dn); err != nil {
			return err
		}
		if err := u.emit(ctx, "DebitNote", dn.DebitNoteID, event.EventType, event, tenantID, dn.BrandID); err != nil {
			return err
		}
		if err := u.balance(ctx, tenantID, invoiceID); err != nil {
			return err
		}
		note = dn
		return nil
	})
	return note, err
}

func (u *billingUsecase) ListDebitNotes(ctx context.Context, tenantID, invoiceID string) ([]*billing.DebitNote, error) {
	return u.repo.ListDebitNotesByInvoice(ctx, tenantID, invoiceID)
}

// emit marshals a domain event and appends it to the transactional outbox.
func (u *billingUsecase) emit(ctx context.Context, aggregateType, aggregateID, eventType string, event any, tenantID, brandID string) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.repo.CreateOutbox(ctx, aggregateType, aggregateID, eventType, string(payload), tenantID, brandID)
}
