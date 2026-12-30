package billing

import (
	"context"
	"errors"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/customeraccount"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

func newTestUsecase(repo *fakeInvoiceRepository, taxClient tax.Client) BillingUsecase {
	return NewBillingUsecase(repo, &fakeTxManager{}, taxClient, gbAccounts())
}

// gbAccounts is the account client used by most tests: acct-1 belongs to
// cust-1 and is a GB account stored in eu-west-2.
func gbAccounts() *fakeAccounts {
	return &fakeAccounts{accounts: map[string]*customeraccount.Account{
		"acct-1": {ID: "acct-1", CustomerID: "cust-1", JurisdictionCode: "gb", DataResidencyRegion: "eu-west-2"},
	}}
}

// A refused check stops the issue and leaves the invoice as it was.
func TestIssueInvoice_CheckRefuses(t *testing.T) {
	repo, refused := newFakeInvoiceRepository(), errors.New("refused")
	u := NewBillingUsecase(repo, &fakeTxManager{}, tax.NewNoOpClient(), gbAccounts(),
		WithIssueCheck(func(context.Context, string, string) error { return refused }))
	inv := mustCreateDraftInvoice(t, u, "tenant-1", "GBP")
	if _, err := submitAndIssue(u, "tenant-1", inv.InvoiceID, "evidence-1"); !errors.Is(err, refused) {
		t.Fatalf("err %v", err)
	}
	if got, _ := repo.GetInvoice(context.Background(), "tenant-1", inv.InvoiceID); got.Status == billing.StatusIssued {
		t.Fatal("issued")
	}
}

func mustCreateDraftInvoice(t *testing.T, u BillingUsecase, tenantID, currency string) *billing.Invoice {
	t.Helper()
	issueDate := time.Now().UTC()
	dueDate := issueDate.AddDate(0, 0, 30)
	inv, err := u.CreateDraftInvoice(context.Background(), tenantID, "brand-1", "bc-1", "acct-1", "cust-1",
		"INV-0001", currency, "ROUND_HALF_UP", &issueDate, &dueDate)
	if err != nil {
		t.Fatalf("unexpected error creating draft invoice: %v", err)
	}
	return inv
}

// ─── CreateDraftInvoice ────────────────────────────────────────────────────

func TestCreateDraftInvoice(t *testing.T) {
	tests := []struct {
		name     string
		currency string
		wantErr  bool
	}{
		{name: "happy path USD", currency: "USD", wantErr: false},
		{name: "happy path EUR", currency: "EUR", wantErr: false},
		{name: "happy path JPY (zero-decimal currency, still integer minor units)", currency: "JPY", wantErr: false},
		{name: "missing currency code rejected by domain validation", currency: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeInvoiceRepository()
			u := newTestUsecase(repo, tax.NewNoOpClient())

			issueDate := time.Now().UTC()
			dueDate := issueDate.AddDate(0, 0, 30)
			inv, err := u.CreateDraftInvoice(context.Background(), "tenant-1", "brand-1", "bc-1", "acct-1", "cust-1",
				"INV-0001", tt.currency, "ROUND_HALF_UP", &issueDate, &dueDate)

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.Status != billing.StatusDraft {
				t.Errorf("Status = %q, want DRAFT", inv.Status)
			}
			if inv.SubtotalMinorUnits != 0 || inv.TotalMinorUnits != 0 {
				t.Errorf("new draft invoice should have zero amounts, got subtotal=%d total=%d", inv.SubtotalMinorUnits, inv.TotalMinorUnits)
			}
			if len(repo.outbox) != 1 {
				t.Fatalf("expected 1 outbox entry, got %d", len(repo.outbox))
			}
			if repo.outbox[0].EventType != "billing.invoice.created.v1" {
				t.Errorf("outbox EventType = %q", repo.outbox[0].EventType)
			}
		})
	}
}

// ─── AddLineItem ───────────────────────────────────────────────────────────

func TestAddLineItem(t *testing.T) {
	t.Run("happy path accumulates totals in integer minor units", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil) // nil tax client => skip dynamic tax path
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		item, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Monthly plan", "DATA", "GB", 10.0, 500, 5000, 400, 5400)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if item.LineAmountMinorUnits != 5000 {
			t.Errorf("LineAmountMinorUnits = %d, want 5000", item.LineAmountMinorUnits)
		}

		updated, _, err := u.GetInvoice(context.Background(), "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("unexpected error fetching invoice: %v", err)
		}
		if updated.SubtotalMinorUnits != 5000 {
			t.Errorf("SubtotalMinorUnits = %d, want 5000", updated.SubtotalMinorUnits)
		}
		if updated.TaxAmountMinorUnits != 400 {
			t.Errorf("TaxAmountMinorUnits = %d, want 400", updated.TaxAmountMinorUnits)
		}
		if updated.TotalMinorUnits != 5400 {
			t.Errorf("TotalMinorUnits = %d, want 5400", updated.TotalMinorUnits)
		}
	})

	t.Run("second line item accumulates on top of the first (no overwrite)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 100, 1100); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-2", "cat-v1",
			"Add-on", "SMS", "MSG", 1, 200, 200, 20, 220); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		updated, items, err := u.GetInvoice(context.Background(), "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 line items, got %d", len(items))
		}
		if updated.SubtotalMinorUnits != 1200 {
			t.Errorf("SubtotalMinorUnits = %d, want 1200", updated.SubtotalMinorUnits)
		}
		if updated.TotalMinorUnits != 1320 {
			t.Errorf("TotalMinorUnits = %d, want 1320", updated.TotalMinorUnits)
		}
	})

	t.Run("dynamic tax client overrides caller-supplied tax and recomputes total", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		taxClient := &fakeTaxClient{resp: &tax.DecisionResponse{
			TaxDecisionID:       "tax-dec-99",
			TaxAmountMinorUnits: 999,
		}}
		u := newTestUsecase(repo, taxClient)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		item, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 1 /* caller-supplied, should be overridden */, 1001)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if item.TaxAmountMinorUnits != 999 {
			t.Errorf("TaxAmountMinorUnits = %d, want 999 (from tax client)", item.TaxAmountMinorUnits)
		}
		if item.TotalAmountMinorUnits != 1999 {
			t.Errorf("TotalAmountMinorUnits = %d, want 1999 (line 1000 + tax 999)", item.TotalAmountMinorUnits)
		}

		updated, _, err := u.GetInvoice(context.Background(), "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated.TaxDecisionID != "tax-dec-99" {
			t.Errorf("TaxDecisionID = %q, want tax-dec-99", updated.TaxDecisionID)
		}
	})

	t.Run("tax client error refuses the line and leaves the invoice unchanged", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		taxClient := &fakeTaxClient{err: errors.New("tax service unavailable")}
		u := newTestUsecase(repo, taxClient)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 50, 1050)
		if !errors.Is(err, billing.ErrTaxDeterminationFailed) {
			t.Fatalf("expected ErrTaxDeterminationFailed, got %v", err)
		}
		updated, items, err := u.GetInvoice(context.Background(), "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 0 || updated.TaxAmountMinorUnits != 0 || updated.TotalMinorUnits != 0 {
			t.Errorf("invoice changed after failed tax decision: items=%d tax=%d total=%d",
				len(items), updated.TaxAmountMinorUnits, updated.TotalMinorUnits)
		}
	})

	t.Run("nil tax response is refused, not treated as zero tax", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, &fakeTaxClient{})
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 50, 1050)
		if !errors.Is(err, billing.ErrTaxDeterminationFailed) {
			t.Fatalf("expected ErrTaxDeterminationFailed, got %v", err)
		}
	})

	t.Run("rejects line items on ISSUED invoice (immutability)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := submitAndIssue(u, "tenant-1", inv.InvoiceID, "evidence-1"); err != nil {
			t.Fatalf("unexpected error issuing invoice: %v", err)
		}

		_, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 100, 1100)
		if !errors.Is(err, billing.ErrImmutableAfterIssuance) {
			t.Fatalf("expected ErrImmutableAfterIssuance, got %v", err)
		}
	})

	t.Run("invoice not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.AddLineItem(context.Background(), "tenant-1", "nonexistent-invoice", "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 100, 1100)
		if err == nil {
			t.Fatal("expected error for missing invoice")
		}
	})
}

// ─── IssueInvoice ──────────────────────────────────────────────────────────

var (
	makerCtx   = contextkeys.WithActor(context.Background(), "user-maker", "USER")
	checkerCtx = contextkeys.WithActor(context.Background(), "user-checker", "USER")
)

// submitAndIssue runs the maker-checker flow: one user submits, another issues.
func submitAndIssue(u BillingUsecase, tenantID, invoiceID, evidenceID string) (*billing.Invoice, error) {
	if _, err := u.SubmitInvoice(makerCtx, tenantID, invoiceID); err != nil {
		return nil, err
	}
	return u.IssueInvoice(checkerCtx, tenantID, invoiceID, evidenceID)
}

func TestIssueInvoice(t *testing.T) {
	t.Run("happy path: one user submits, another issues", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		submitted, err := u.SubmitInvoice(makerCtx, "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		if submitted.Status != billing.StatusPendingApproval || submitted.SubmittedBy != "user-maker" {
			t.Fatalf("after submit: status %q by %q", submitted.Status, submitted.SubmittedBy)
		}

		issued, err := u.IssueInvoice(checkerCtx, "tenant-1", inv.InvoiceID, "evidence-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if issued.Status != billing.StatusIssued {
			t.Errorf("Status = %q, want ISSUED", issued.Status)
		}
		if issued.EvidenceID != "evidence-1" {
			t.Errorf("EvidenceID = %q, want evidence-1", issued.EvidenceID)
		}
		if issued.ApprovedBy != "user-checker" || issued.ApprovalID == "" || issued.ApprovalID == "app-default" {
			t.Errorf("approval = (%q, %q), want a real approval by user-checker", issued.ApprovalID, issued.ApprovedBy)
		}
		if issued.LedgerEntryID != "" {
			t.Errorf("LedgerEntryID = %q, want empty: nothing posts to the ledger yet", issued.LedgerEntryID)
		}
	})

	t.Run("a DRAFT invoice is not issued without being submitted", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := u.IssueInvoice(checkerCtx, "tenant-1", inv.InvoiceID, "evidence-1")
		if !errors.Is(err, billing.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("the submitter cannot issue their own invoice", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := u.SubmitInvoice(makerCtx, "tenant-1", inv.InvoiceID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		_, err := u.IssueInvoice(makerCtx, "tenant-1", inv.InvoiceID, "evidence-1")
		if !errors.Is(err, billing.ErrSelfApproval) {
			t.Fatalf("expected ErrSelfApproval, got %v", err)
		}
	})

	t.Run("submit and issue need an authenticated identity", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := u.SubmitInvoice(context.Background(), "tenant-1", inv.InvoiceID); !errors.Is(err, billing.ErrIdentityRequired) {
			t.Fatalf("submit without identity: expected ErrIdentityRequired, got %v", err)
		}
		if _, err := u.SubmitInvoice(makerCtx, "tenant-1", inv.InvoiceID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		if _, err := u.IssueInvoice(context.Background(), "tenant-1", inv.InvoiceID, "evidence-1"); !errors.Is(err, billing.ErrIdentityRequired) {
			t.Fatalf("issue without identity: expected ErrIdentityRequired, got %v", err)
		}
	})

	t.Run("re-issuing an already-ISSUED invoice fails (immutability)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := submitAndIssue(u, "tenant-1", inv.InvoiceID, "evidence-1"); err != nil {
			t.Fatalf("unexpected error on first issue: %v", err)
		}
		_, err := u.IssueInvoice(checkerCtx, "tenant-1", inv.InvoiceID, "evidence-2")
		if !errors.Is(err, billing.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition on double-issue, got %v", err)
		}
	})

	t.Run("missing evidence_id blocks issuance", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := submitAndIssue(u, "tenant-1", inv.InvoiceID, "")
		if !errors.Is(err, billing.ErrMissingEvidenceID) {
			t.Fatalf("expected ErrMissingEvidenceID, got %v", err)
		}
	})

	t.Run("issuing a CANCELLED invoice fails", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		if _, err := u.CancelInvoice(context.Background(), "tenant-1", inv.InvoiceID, "test cancel", "evidence-1"); err != nil {
			t.Fatalf("unexpected error cancelling: %v", err)
		}
		_, err := u.IssueInvoice(checkerCtx, "tenant-1", inv.InvoiceID, "evidence-2")
		if !errors.Is(err, billing.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("invoice not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.IssueInvoice(checkerCtx, "tenant-1", "missing-invoice", "evidence-1")
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

// ─── CancelInvoice ─────────────────────────────────────────────────────────

func TestCancelInvoice(t *testing.T) {
	t.Run("cancel DRAFT invoice", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		cancelled, err := u.CancelInvoice(context.Background(), "tenant-1", inv.InvoiceID, "customer requested", "evidence-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cancelled.Status != billing.StatusCancelled {
			t.Errorf("Status = %q, want CANCELLED", cancelled.Status)
		}
	})

	t.Run("cancel ISSUED invoice does not mutate amounts (structural immutability via SetInvoiceStatus)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")
		if _, err := u.AddLineItem(context.Background(), "tenant-1", inv.InvoiceID, "prod-1", "cat-v1",
			"Plan", "DATA", "GB", 1, 1000, 1000, 100, 1100); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, err := submitAndIssue(u, "tenant-1", inv.InvoiceID, "evidence-1"); err != nil {
			t.Fatalf("unexpected error issuing: %v", err)
		}

		cancelled, err := u.CancelInvoice(context.Background(), "tenant-1", inv.InvoiceID, "dispute resolved", "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cancelled.Status != billing.StatusCancelled {
			t.Errorf("Status = %q, want CANCELLED", cancelled.Status)
		}
		if cancelled.SubtotalMinorUnits != 1000 || cancelled.TotalMinorUnits != 1100 {
			t.Errorf("amounts mutated by cancel: subtotal=%d total=%d", cancelled.SubtotalMinorUnits, cancelled.TotalMinorUnits)
		}
	})

	t.Run("double cancel fails", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")
		if _, err := u.CancelInvoice(context.Background(), "tenant-1", inv.InvoiceID, "reason", "evidence-1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_, err := u.CancelInvoice(context.Background(), "tenant-1", inv.InvoiceID, "reason again", "evidence-2")
		if !errors.Is(err, billing.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})

	t.Run("invoice not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.CancelInvoice(context.Background(), "tenant-1", "missing", "reason", "evidence-1")
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

// ─── Bill cycles ───────────────────────────────────────────────────────────

func TestOpenBillCycle(t *testing.T) {
	tests := []struct {
		name       string
		cycleStart time.Time
		cycleEnd   time.Time
		wantErr    bool
	}{
		{
			name:       "happy path monthly boundary",
			cycleStart: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			cycleEnd:   time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			wantErr:    false,
		},
		{
			name:       "end before start rejected",
			cycleStart: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			cycleEnd:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			wantErr:    true,
		},
		{
			name:       "identical start/end rejected (zero-length cycle)",
			cycleStart: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			cycleEnd:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeInvoiceRepository()
			u := newTestUsecase(repo, nil)
			cycle, err := u.OpenBillCycle(context.Background(), "tenant-1", "brand-1", "acct-1", "cust-1",
				"MONTHLY", "US", tt.cycleStart, tt.cycleEnd)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cycle.Status != billing.BillCycleOpen {
				t.Errorf("Status = %q, want OPEN", cycle.Status)
			}
		})
	}
}

func TestCloseBillCycle(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		cycle, err := u.OpenBillCycle(context.Background(), "tenant-1", "brand-1", "acct-1", "cust-1",
			"MONTHLY", "US", time.Now().UTC(), time.Now().UTC().AddDate(0, 1, 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		closed, err := u.CloseBillCycle(context.Background(), "tenant-1", cycle.BillCycleID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if closed.Status != billing.BillCycleClosed {
			t.Errorf("Status = %q, want CLOSED", closed.Status)
		}
	})

	t.Run("bill cycle not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.CloseBillCycle(context.Background(), "tenant-1", "missing-cycle")
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("double close fails (invalid transition)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		cycle, err := u.OpenBillCycle(context.Background(), "tenant-1", "brand-1", "acct-1", "cust-1",
			"MONTHLY", "US", time.Now().UTC(), time.Now().UTC().AddDate(0, 1, 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, err := u.CloseBillCycle(context.Background(), "tenant-1", cycle.BillCycleID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_, err = u.CloseBillCycle(context.Background(), "tenant-1", cycle.BillCycleID)
		if !errors.Is(err, billing.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition, got %v", err)
		}
	})
}

func TestGetBillCycle(t *testing.T) {
	t.Run("not found returns error", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.GetBillCycle(context.Background(), "tenant-1", "missing")
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

// ─── Credit / Debit notes ──────────────────────────────────────────────────

func issuedInvoiceViaUsecase(t *testing.T, u BillingUsecase, tenantID string) *billing.Invoice {
	t.Helper()
	inv := mustCreateDraftInvoice(t, u, tenantID, "USD")
	if _, err := u.AddLineItem(context.Background(), tenantID, inv.InvoiceID, "prod-1", "cat-v1",
		"Plan", "DATA", "GB", 1, 10000, 10000, 800, 10800); err != nil {
		t.Fatalf("unexpected error adding line item: %v", err)
	}
	issued, err := submitAndIssue(u, tenantID, inv.InvoiceID, "evidence-1")
	if err != nil {
		t.Fatalf("unexpected error issuing invoice: %v", err)
	}
	return issued
}

func TestCreateCreditNote(t *testing.T) {
	t.Run("happy path against ISSUED invoice", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		cn, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-0001",
			"OVER_BILLED", "customer overcharged", 1000, 80, "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cn.TotalCreditMinorUnits != 1080 {
			t.Errorf("TotalCreditMinorUnits = %d, want 1080", cn.TotalCreditMinorUnits)
		}
		if cn.CurrencyCode != "USD" {
			t.Errorf("CurrencyCode = %q, want USD (inherited)", cn.CurrencyCode)
		}
	})

	t.Run("auto-generates note number when not supplied", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		cn, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "",
			"OVER_BILLED", "", 100, 8, "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cn.CreditNoteNumber == "" {
			t.Error("expected an auto-generated credit note number, got empty string")
		}
	})

	t.Run("rejected against a DRAFT invoice (correction-only-after-issuance workflow)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-0001",
			"OVER_BILLED", "", 100, 8, "evidence-2")
		if !errors.Is(err, billing.ErrInvoiceNotIssued) {
			t.Fatalf("expected ErrInvoiceNotIssued, got %v", err)
		}
	})

	t.Run("missing reason code rejected", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		_, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-0001",
			"", "", 100, 8, "evidence-2")
		if !errors.Is(err, billing.ErrMissingReasonCode) {
			t.Fatalf("expected ErrMissingReasonCode, got %v", err)
		}
	})

	t.Run("invoice not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.CreateCreditNote(context.Background(), "tenant-1", "missing-invoice", "CN-0001",
			"OVER_BILLED", "", 100, 8, "evidence-2")
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("multiple credit notes against the same invoice are independently persisted (no accidental dedup/overwrite)", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		cn1, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-0001",
			"OVER_BILLED", "", 100, 8, "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cn2, err := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-0002",
			"OVER_BILLED", "", 200, 16, "evidence-3")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cn1.CreditNoteID == cn2.CreditNoteID {
			t.Error("expected distinct credit note IDs")
		}
		notes, err := u.ListCreditNotes(context.Background(), "tenant-1", inv.InvoiceID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(notes) != 2 {
			t.Errorf("expected 2 credit notes recorded, got %d", len(notes))
		}
	})

	t.Run("duplicate note NUMBER is not rejected by current usecase logic (no uniqueness guard) -- documents a gap", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		_, err1 := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-DUP",
			"OVER_BILLED", "", 100, 8, "evidence-2")
		_, err2 := u.CreateCreditNote(context.Background(), "tenant-1", inv.InvoiceID, "CN-DUP",
			"OVER_BILLED", "", 100, 8, "evidence-3")
		if err1 != nil || err2 != nil {
			t.Fatalf("unexpected errors: %v / %v", err1, err2)
		}
		notes, _ := u.ListCreditNotes(context.Background(), "tenant-1", inv.InvoiceID)
		if len(notes) != 2 {
			t.Fatalf("expected the in-memory fake to store both notes (no DB unique constraint simulated), got %d", len(notes))
		}
	})
}

func TestCreateDebitNote(t *testing.T) {
	t.Run("happy path against ISSUED invoice", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		dn, err := u.CreateDebitNote(context.Background(), "tenant-1", inv.InvoiceID, "DN-0001",
			"UNDER_BILLED", "additional usage found", 500, 40, "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dn.TotalDebitMinorUnits != 540 {
			t.Errorf("TotalDebitMinorUnits = %d, want 540", dn.TotalDebitMinorUnits)
		}
	})

	t.Run("rejected against non-ISSUED invoice", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

		_, err := u.CreateDebitNote(context.Background(), "tenant-1", inv.InvoiceID, "DN-0001",
			"UNDER_BILLED", "", 500, 40, "evidence-2")
		if !errors.Is(err, billing.ErrInvoiceNotIssued) {
			t.Fatalf("expected ErrInvoiceNotIssued, got %v", err)
		}
	})

	t.Run("auto-generates note number when not supplied", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		inv := issuedInvoiceViaUsecase(t, u, "tenant-1")

		dn, err := u.CreateDebitNote(context.Background(), "tenant-1", inv.InvoiceID, "",
			"UNDER_BILLED", "", 500, 40, "evidence-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dn.DebitNoteNumber == "" {
			t.Error("expected an auto-generated debit note number")
		}
	})

	t.Run("invoice not found", func(t *testing.T) {
		repo := newFakeInvoiceRepository()
		u := newTestUsecase(repo, nil)
		_, err := u.CreateDebitNote(context.Background(), "tenant-1", "missing-invoice", "DN-0001",
			"UNDER_BILLED", "", 500, 40, "evidence-2")
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

// ─── Multi-tenant isolation ────────────────────────────────────────────────

func TestGetInvoice_TenantIsolation(t *testing.T) {
	repo := newFakeInvoiceRepository()
	u := newTestUsecase(repo, nil)
	inv := mustCreateDraftInvoice(t, u, "tenant-1", "USD")

	// Fetching the same invoice ID under a different tenant must not succeed:
	// the fake keys by tenantID+invoiceID exactly like the real repo's WHERE clause.
	_, _, err := u.GetInvoice(context.Background(), "tenant-2", inv.InvoiceID)
	if err == nil {
		t.Fatal("expected error: invoice must not be visible across tenants")
	}
}
