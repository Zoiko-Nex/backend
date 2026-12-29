package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/customeraccount"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

type BillingUsecase interface {
	CreateDraftInvoice(ctx context.Context, tenantID, brandID, billCycleID, accountID, customerID, invoiceNumber, currencyCode, roundingPolicyID string, issueDate, dueDate *time.Time) (*billing.Invoice, error)
	AddLineItem(ctx context.Context, tenantID, invoiceID, productID, catalogVersionID, description, usageType, quantityUnit string, quantity float64, unitAmount, lineAmount, taxAmount, totalAmount int64) (*postgres.InvoiceLineItem, error)
	// SubmitInvoice sends a DRAFT invoice for approval (maker step).
	SubmitInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error)
	// IssueInvoice approves a PENDING_APPROVAL invoice and issues it (checker
	// step). The caller must be a different identity from the submitter.
	IssueInvoice(ctx context.Context, tenantID, invoiceID, evidenceID string) (*billing.Invoice, error)
	CancelInvoice(ctx context.Context, tenantID, invoiceID, reason, evidenceID string) (*billing.Invoice, error)
	GetInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, []*postgres.InvoiceLineItem, error)
	ListInvoices(ctx context.Context, tenantID, accountID, number string, limit, offset int) ([]*billing.Invoice, error)

	OpenBillCycle(ctx context.Context, tenantID, brandID, accountID, customerID, cycleType, jurisdictionCode string, cycleStartAt, cycleEndAt time.Time) (*billing.BillCycle, error)
	CloseBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error)
	GetBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error)
	ListBillCycles(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*billing.BillCycle, error)

	CreateCreditNote(ctx context.Context, tenantID, invoiceID, noteNumber, reasonCode, reasonDescription string, amountMinorUnits, taxCreditMinorUnits int64, evidenceID string) (*billing.CreditNote, error)
	ListCreditNotes(ctx context.Context, tenantID, invoiceID string) ([]*billing.CreditNote, error)
	CreateDebitNote(ctx context.Context, tenantID, invoiceID, noteNumber, reasonCode, reasonDescription string, amountMinorUnits, taxDebitMinorUnits int64, evidenceID string) (*billing.DebitNote, error)
	ListDebitNotes(ctx context.Context, tenantID, invoiceID string) ([]*billing.DebitNote, error)
}

type billingUsecase struct {
	repo      postgres.InvoiceRepository
	txManager postgres.TxManager
	taxClient tax.Client
	accounts  customeraccount.Client
	balance   func(ctx context.Context, tenantID, invoiceID string) error
	mayIssue  func(ctx context.Context, tenantID, brandID string) error
}

// requestTrail returns the causation, correlation and trace IDs and the acting
// identity for a state change, taken from the request. Invoices used to carry
// the literal strings "causation-default", "correlation-default",
// "trace-default" and actor "system" whoever made the change, so no invoice
// event could be traced back to the request or person behind it.
// Outside a request (no IDs in context) a fresh correlation ID is minted and
// reused for causation and trace, and the actor is "system".
func requestTrail(ctx context.Context) (causationID, correlationID, traceID, actor string) {
	correlationID, ok := contextkeys.CorrelationID(ctx)
	if !ok || correlationID == "" {
		correlationID = uuid.NewString()
	}
	causationID, ok = contextkeys.CausationID(ctx)
	if !ok || causationID == "" {
		causationID = correlationID
	}
	traceID, ok = contextkeys.TraceID(ctx)
	if !ok || traceID == "" {
		traceID = correlationID
	}
	actor = "system"
	if id, _, ok := contextkeys.Actor(ctx); ok && id != "" {
		actor = id
	}
	return causationID, correlationID, traceID, actor
}

func NewBillingUsecase(repo postgres.InvoiceRepository, txManager postgres.TxManager, taxClient tax.Client, accounts customeraccount.Client, opts ...Option) BillingUsecase {
	u := &billingUsecase{
		repo:      repo,
		txManager: txManager,
		taxClient: taxClient,
		accounts:  accounts,
		balance:   func(context.Context, string, string) error { return nil },
		mayIssue:  func(context.Context, string, string) error { return nil },
	}
	for _, o := range opts {
		o(u)
	}
	return u
}

type Option func(*billingUsecase)

// WithBalance is called in a credit or debit note's transaction, to recompute
// what the invoice still owes.
func WithBalance(fn func(ctx context.Context, tenantID, invoiceID string) error) Option {
	return func(u *billingUsecase) { u.balance = fn }
}

// WithIssueCheck is asked before an invoice is issued; an error stops it.
func WithIssueCheck(fn func(ctx context.Context, tenantID, brandID string) error) Option {
	return func(u *billingUsecase) { u.mayIssue = fn }
}

// AccountLocation returns the jurisdiction and residency region of the
// account being invoiced. Billing never assumes one: an unknown account, an
// account of another customer, or an account with no jurisdiction is refused.
func AccountLocation(ctx context.Context, accounts customeraccount.Client, accountID, customerID string) (string, string, error) {
	if accountID == "" {
		return "", "", billing.ErrMissingAccountID
	}
	if accounts == nil {
		return "", "", fmt.Errorf("%w: no customer-account client configured", billing.ErrAccountLookupUnavailable)
	}
	a, err := accounts.GetAccount(ctx, accountID)
	switch {
	case errors.Is(err, customeraccount.ErrAccountNotFound):
		return "", "", billing.ErrAccountNotFound
	case errors.Is(err, customeraccount.ErrLookupForbidden):
		return "", "", fmt.Errorf("%w: %v", billing.ErrAccountLookupForbidden, err)
	case err != nil:
		return "", "", fmt.Errorf("%w: %v", billing.ErrAccountLookupUnavailable, err)
	}
	if customerID != "" && a.CustomerID != "" && !strings.EqualFold(a.CustomerID, customerID) {
		return "", "", billing.ErrAccountCustomerMismatch
	}
	jurisdiction := strings.ToUpper(strings.TrimSpace(a.JurisdictionCode))
	if jurisdiction == "" {
		return "", "", billing.ErrAccountJurisdictionMissing
	}
	region := strings.TrimSpace(a.DataResidencyRegion)
	if region == "" {
		return "", "", billing.ErrAccountJurisdictionMissing
	}
	return jurisdiction, region, nil
}

func (u *billingUsecase) CreateDraftInvoice(ctx context.Context, tenantID, brandID, billCycleID, accountID, customerID, invoiceNumber, currencyCode, roundingPolicyID string, issueDate, dueDate *time.Time) (*billing.Invoice, error) {
	var invoice *billing.Invoice

	jurisdiction, region, err := AccountLocation(ctx, u.accounts, accountID, customerID)
	if err != nil {
		return nil, err
	}

	causationID, correlationID, traceID, actor := requestTrail(ctx)
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv := &billing.Invoice{}
		// The invoice is taxed and stored where the account is: its
		// jurisdiction and residency region come from customer-account, which
		// owns them. There is no workflow behind a draft invoice, so
		// workflow_id stays empty.
		event, err := inv.Create(
			uuid.NewString(), tenantID, brandID, billCycleID, accountID, customerID,
			invoiceNumber, currencyCode, roundingPolicyID, "en", "en-US",
			region, jurisdiction, "", causationID, correlationID, traceID, "billing-invoice", actor,
			issueDate, dueDate,
		)
		if err != nil {
			return err
		}

		if err := u.repo.CreateInvoice(ctx, inv); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.repo.CreateOutbox(ctx, "Invoice", inv.InvoiceID, event.EventType, string(payload), tenantID, brandID); err != nil {
			return err
		}

		invoice = inv
		return nil
	})

	return invoice, err
}

func (u *billingUsecase) AddLineItem(ctx context.Context, tenantID, invoiceID, productID, catalogVersionID, description, usageType, quantityUnit string, quantity float64, unitAmount, lineAmount, taxAmount, totalAmount int64) (*postgres.InvoiceLineItem, error) {
	causationID, _, _, actor := requestTrail(ctx)
	var createdItem *postgres.InvoiceLineItem

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errors.New("invoice not found")
		}

		// Enforce draft constraint
		if err := inv.GuardImmutableFields(); err != nil {
			return err
		}

		// Determine tax dynamically via the tax-jurisdiction service if available
		var taxDecisionID string
		if u.taxClient != nil {
			taxReq := &tax.DecisionRequest{
				AggregateType:           "Invoice",
				AggregateID:             invoiceID,
				JurisdictionCode:        inv.JurisdictionCode,
				TaxCategory:             "TELECOM_USAGE",
				UsageType:               usageType,
				TaxableAmountMinorUnits: lineAmount,
				CurrencyCode:            inv.CurrencyCode,
				CustomerID:              inv.CustomerID,
			}
			taxResp, err := u.taxClient.DetermineTax(ctx, taxReq)
			if err != nil {
				// Fail closed: keeping the caller's own tax figure would put an
				// unevidenced, client-chosen tax amount on the invoice.
				return fmt.Errorf("%w: %v", billing.ErrTaxDeterminationFailed, err)
			}
			if taxResp == nil {
				return fmt.Errorf("%w: empty response from tax service", billing.ErrTaxDeterminationFailed)
			}
			taxAmount = taxResp.TaxAmountMinorUnits
			taxDecisionID = taxResp.TaxDecisionID
			totalAmount = lineAmount + taxAmount
		}

		// Calculate new totals
		newSubtotal := inv.SubtotalMinorUnits + lineAmount
		newTax := inv.TaxAmountMinorUnits + taxAmount
		newTotal := inv.TotalMinorUnits + totalAmount

		if taxDecisionID != "" {
			inv.TaxDecisionID = taxDecisionID
		}

		event, err := inv.SetAmounts(newSubtotal, newTax, newTotal, inv.CurrencyCode, inv.RoundingPolicyID, inv.TaxDecisionID, causationID, actor)
		if err != nil {
			return err
		}

		// Create line item
		existingItems, err := u.repo.GetInvoiceLineItems(ctx, invoiceID)
		if err != nil {
			return err
		}

		item := &postgres.InvoiceLineItem{
			LineItemID:            uuid.NewString(),
			InvoiceID:             invoiceID,
			TenantID:              tenantID,
			DataResidencyRegion:   inv.DataResidencyRegion,
			ProductID:             productID,
			CatalogVersionID:      catalogVersionID,
			LineDescription:       description,
			UsageType:             usageType,
			Quantity:              quantity,
			QuantityUnit:          quantityUnit,
			UnitAmountMinorUnits:  unitAmount,
			LineAmountMinorUnits:  lineAmount,
			TaxAmountMinorUnits:   taxAmount,
			TotalAmountMinorUnits: totalAmount,
			CurrencyCode:          inv.CurrencyCode,
			SortOrder:             len(existingItems) + 1,
		}

		if err := u.repo.CreateInvoiceLineItem(ctx, item); err != nil {
			return err
		}

		if err := u.repo.UpdateInvoice(ctx, inv); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.repo.CreateOutbox(ctx, "Invoice", inv.InvoiceID, event.EventType, string(payload), tenantID, inv.BrandID); err != nil {
			return err
		}

		createdItem = item
		return nil
	})

	return createdItem, err
}

// authenticatedActor returns the verified caller identity, or "" when the
// request carries none. Unlike requestTrail it never falls back to "system":
// approvals must name a real person or service identity.
func authenticatedActor(ctx context.Context) string {
	if id, _, ok := contextkeys.Actor(ctx); ok {
		return strings.TrimSpace(id)
	}
	return ""
}

func (u *billingUsecase) SubmitInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error) {
	causationID, _, _, _ := requestTrail(ctx)
	actor := authenticatedActor(ctx)
	var invoice *billing.Invoice

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errors.New("invoice not found")
		}

		event, err := inv.SubmitForApproval(causationID, actor)
		if err != nil {
			return err
		}

		if err := u.repo.UpdateInvoice(ctx, inv); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if err := u.repo.CreateOutbox(ctx, "Invoice", inv.InvoiceID, event.EventType, string(payload), tenantID, inv.BrandID); err != nil {
			return err
		}

		invoice = inv
		return nil
	})

	return invoice, err
}

// IssueInvoice is the approval step. It does not post to the general ledger
// yet: that needs the GL account codes from Finance (backend #109). Until
// then the invoice's ledger_entry_id stays empty rather than holding an
// invented ID; the billing.invoice.issued.v1 event carries the amounts a
// future posting needs.
func (u *billingUsecase) IssueInvoice(ctx context.Context, tenantID, invoiceID, evidenceID string) (*billing.Invoice, error) {
	causationID, _, _, _ := requestTrail(ctx)
	actor := authenticatedActor(ctx)
	var invoice *billing.Invoice

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return errors.New("invoice not found")
		}

		if err := u.mayIssue(ctx, tenantID, inv.BrandID); err != nil {
			return err
		}

		event, err := inv.Issue(uuid.NewString(), actor, evidenceID, causationID, time.Now().UTC())
		if err != nil {
			return err
		}

		if err := u.repo.UpdateInvoice(ctx, inv); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.repo.CreateOutbox(ctx, "Invoice", inv.InvoiceID, event.EventType, string(payload), tenantID, inv.BrandID); err != nil {
			return err
		}

		invoice = inv
		return nil
	})

	return invoice, err
}

func (u *billingUsecase) GetInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, []*postgres.InvoiceLineItem, error) {
	inv, err := u.repo.GetInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, nil, err
	}
	if inv == nil {
		return nil, nil, errors.New("invoice not found")
	}

	items, err := u.repo.GetInvoiceLineItems(ctx, invoiceID)
	if err != nil {
		return nil, nil, err
	}

	return inv, items, nil
}
