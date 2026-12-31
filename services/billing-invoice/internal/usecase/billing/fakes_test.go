package billing

import (
	"context"
	"errors"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

// fakeTxManager runs the callback directly, with no real transaction
// semantics — sufficient for exercising usecase orchestration logic in
// isolation from a database.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// fakeInvoiceRepository is an in-memory stand-in for postgres.InvoiceRepository,
// implementing just enough behavior (including optimistic-lock version
// checking) to exercise usecase-level orchestration and error paths.
type fakeInvoiceRepository struct {
	invoices    map[string]*billing.Invoice // key: tenantID+"/"+invoiceID
	lineItems   map[string][]*postgres.InvoiceLineItem
	billCycles  map[string]*billing.BillCycle
	creditNotes map[string][]*billing.CreditNote
	debitNotes  map[string][]*billing.DebitNote
	outbox      []outboxEntry

	// error injection hooks
	getInvoiceErr    error
	updateInvoiceErr error
	createInvoiceErr error
}

type outboxEntry struct {
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       string
	TenantID      string
	BrandID       string
}

func newFakeInvoiceRepository() *fakeInvoiceRepository {
	return &fakeInvoiceRepository{
		invoices:    map[string]*billing.Invoice{},
		lineItems:   map[string][]*postgres.InvoiceLineItem{},
		billCycles:  map[string]*billing.BillCycle{},
		creditNotes: map[string][]*billing.CreditNote{},
		debitNotes:  map[string][]*billing.DebitNote{},
	}
}

func key(tenantID, id string) string { return tenantID + "/" + id }

func (f *fakeInvoiceRepository) CreateInvoice(ctx context.Context, inv *billing.Invoice) error {
	if f.createInvoiceErr != nil {
		return f.createInvoiceErr
	}
	cp := *inv
	f.invoices[key(inv.TenantID, inv.InvoiceID)] = &cp
	inv.LoadedVersion = inv.Version
	return nil
}

func (f *fakeInvoiceRepository) UpdateInvoice(ctx context.Context, inv *billing.Invoice) error {
	if f.updateInvoiceErr != nil {
		return f.updateInvoiceErr
	}
	existing, ok := f.invoices[key(inv.TenantID, inv.InvoiceID)]
	if !ok {
		return errors.New("fake: invoice not found for update")
	}
	if existing.Version != inv.LoadedVersion {
		return billing.ErrVersionConflict
	}
	cp := *inv
	cp.Version = inv.LoadedVersion + 1
	f.invoices[key(inv.TenantID, inv.InvoiceID)] = &cp
	inv.Version = cp.Version
	inv.LoadedVersion = cp.Version
	return nil
}

func (f *fakeInvoiceRepository) SetInvoiceStatus(ctx context.Context, inv *billing.Invoice) error {
	existing, ok := f.invoices[key(inv.TenantID, inv.InvoiceID)]
	if !ok {
		return errors.New("fake: invoice not found for status update")
	}
	if existing.Version != inv.LoadedVersion {
		return billing.ErrVersionConflict
	}
	// Mirror the production repo: only status/evidence/causation/updatedBy/issuedAt,
	// never monetary fields.
	existing.Status = inv.Status
	existing.EvidenceID = inv.EvidenceID
	existing.CausationID = inv.CausationID
	existing.UpdatedBy = inv.UpdatedBy
	existing.Version = inv.LoadedVersion + 1
	inv.Version = existing.Version
	inv.LoadedVersion = existing.Version
	return nil
}

func (f *fakeInvoiceRepository) GetInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error) {
	if f.getInvoiceErr != nil {
		return nil, f.getInvoiceErr
	}
	inv, ok := f.invoices[key(tenantID, invoiceID)]
	if !ok {
		return nil, nil
	}
	cp := *inv
	cp.LoadedVersion = cp.Version
	return &cp, nil
}

func (f *fakeInvoiceRepository) ListInvoices(ctx context.Context, tenantID, accountID, number string, limit, offset int) ([]*billing.Invoice, error) {
	var out []*billing.Invoice
	for _, inv := range f.invoices {
		if inv.TenantID == tenantID && (accountID == "" || inv.AccountID == accountID) {
			cp := *inv
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeInvoiceRepository) CreateInvoiceLineItem(ctx context.Context, item *postgres.InvoiceLineItem) error {
	f.lineItems[item.InvoiceID] = append(f.lineItems[item.InvoiceID], item)
	return nil
}

func (f *fakeInvoiceRepository) GetInvoiceLineItems(ctx context.Context, invoiceID string) ([]*postgres.InvoiceLineItem, error) {
	return f.lineItems[invoiceID], nil
}

func (f *fakeInvoiceRepository) CreateBillCycle(ctx context.Context, c *billing.BillCycle) error {
	cp := *c
	f.billCycles[key(c.TenantID, c.BillCycleID)] = &cp
	return nil
}

func (f *fakeInvoiceRepository) UpdateBillCycle(ctx context.Context, c *billing.BillCycle) error {
	if _, ok := f.billCycles[key(c.TenantID, c.BillCycleID)]; !ok {
		return errors.New("fake: bill cycle not found for update")
	}
	cp := *c
	f.billCycles[key(c.TenantID, c.BillCycleID)] = &cp
	return nil
}

func (f *fakeInvoiceRepository) GetBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error) {
	c, ok := f.billCycles[key(tenantID, billCycleID)]
	if !ok {
		return nil, nil
	}
	cp := *c
	return &cp, nil
}

func (f *fakeInvoiceRepository) ListBillCycles(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*billing.BillCycle, error) {
	var out []*billing.BillCycle
	for _, c := range f.billCycles {
		if c.TenantID == tenantID && (accountID == "" || c.AccountID == accountID) {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeInvoiceRepository) CreateCreditNote(ctx context.Context, n *billing.CreditNote) error {
	f.creditNotes[n.InvoiceID] = append(f.creditNotes[n.InvoiceID], n)
	return nil
}

func (f *fakeInvoiceRepository) ListCreditNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.CreditNote, error) {
	return f.creditNotes[invoiceID], nil
}

func (f *fakeInvoiceRepository) CreateDebitNote(ctx context.Context, n *billing.DebitNote) error {
	f.debitNotes[n.InvoiceID] = append(f.debitNotes[n.InvoiceID], n)
	return nil
}

func (f *fakeInvoiceRepository) ListDebitNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.DebitNote, error) {
	return f.debitNotes[invoiceID], nil
}

func (f *fakeInvoiceRepository) CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error {
	f.outbox = append(f.outbox, outboxEntry{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		Payload:       payloadJSON,
		TenantID:      tenantID,
		BrandID:       brandID,
	})
	return nil
}

func (f *fakeInvoiceRepository) GetPending(ctx context.Context, limit int) ([]postgres.OutboxMessage, error) {
	return nil, nil
}

func (f *fakeInvoiceRepository) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTaxClient lets tests control the tax decision returned to AddLineItem.
type fakeTaxClient struct {
	resp *tax.DecisionResponse
	err  error
}

func (f *fakeTaxClient) DetermineTax(ctx context.Context, req *tax.DecisionRequest) (*tax.DecisionResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}
