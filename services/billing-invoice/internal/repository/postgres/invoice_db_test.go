package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

// Database test for the maker-checker record (issue #109, migration 000004).
// Needs INTEGRATION_TEST_DSN pointing at a database with the billing-invoice
// migrations applied; skips without it.

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestInvoiceApprovalRecordRoundTrips(t *testing.T) {
	pool := testPool(t)
	repo := NewInvoiceRepository(pool)
	ctx := context.Background()

	tenant, invoiceID := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing.invoices WHERE tenant_id = $1::uuid`, tenant)
	})

	inv := &billing.Invoice{}
	due := time.Now().UTC().AddDate(0, 0, 30)
	if _, err := inv.Create(invoiceID, tenant, uuid.NewString(), "", uuid.NewString(), uuid.NewString(),
		"INV-DBTEST-1", "USD", "HALF_UP", "en", "en-US", "us-east-1", "US",
		"", "", "", "", "billing-invoice", "user-maker", nil, &due); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.CreateInvoice(ctx, inv); err != nil {
		t.Fatalf("CreateInvoice: %v", err)
	}

	got, err := repo.GetInvoice(ctx, tenant, invoiceID)
	if err != nil || got == nil {
		t.Fatalf("GetInvoice: %v, %v", got, err)
	}
	if got.SubmittedBy != "" || got.SubmittedAt != nil || got.ApprovedBy != "" || got.ApprovedAt != nil {
		t.Fatalf("new draft carries an approval record: %+v", got)
	}

	if _, err := got.SubmitForApproval("c1", "user-maker"); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := repo.UpdateInvoice(ctx, got); err != nil {
		t.Fatalf("UpdateInvoice after submit: %v", err)
	}

	pending, err := repo.GetInvoice(ctx, tenant, invoiceID)
	if err != nil {
		t.Fatalf("GetInvoice: %v", err)
	}
	if pending.Status != billing.StatusPendingApproval || pending.SubmittedBy != "user-maker" || pending.SubmittedAt == nil {
		t.Fatalf("after submit: status %q submitted_by %q at %v", pending.Status, pending.SubmittedBy, pending.SubmittedAt)
	}

	approvalID := uuid.NewString()
	if _, err := pending.Issue(approvalID, "user-checker", "evidence-1", "c2", time.Now().UTC()); err != nil {
		t.Fatalf("issue: %v", err)
	}
	if err := repo.UpdateInvoice(ctx, pending); err != nil {
		t.Fatalf("UpdateInvoice after issue: %v", err)
	}

	issued, err := repo.GetInvoice(ctx, tenant, invoiceID)
	if err != nil {
		t.Fatalf("GetInvoice: %v", err)
	}
	if issued.Status != billing.StatusIssued || issued.ApprovalID != approvalID ||
		issued.ApprovedBy != "user-checker" || issued.ApprovedAt == nil || issued.SubmittedBy != "user-maker" {
		t.Fatalf("after issue: %+v", issued)
	}
	if issued.LedgerEntryID != "" {
		t.Fatalf("ledger_entry_id = %q, want empty: nothing posts to the ledger yet", issued.LedgerEntryID)
	}

	list, err := repo.ListInvoices(ctx, tenant, "", "", 10, 0)
	if err != nil || len(list) != 1 || list[0].ApprovedBy != "user-checker" {
		t.Fatalf("ListInvoices = %v, %v", list, err)
	}
}

// Migration 000004 sets the old placeholder approval_id / ledger_entry_id to
// NULL on invoices issued by earlier code. Those invoices must still read and
// list; a plain string scan of a NULL column made both fail.
func TestInvoiceWithClearedPlaceholderIDsStillReads(t *testing.T) {
	pool := testPool(t)
	repo := NewInvoiceRepository(pool)
	ctx := context.Background()

	tenant, invoiceID := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing.invoices WHERE tenant_id = $1::uuid`, tenant)
	})

	inv := &billing.Invoice{}
	due := time.Now().UTC().AddDate(0, 0, 30)
	if _, err := inv.Create(invoiceID, tenant, uuid.NewString(), "", uuid.NewString(), uuid.NewString(),
		"INV-DBTEST-NULL", "USD", "HALF_UP", "en", "en-US", "us-east-1", "US",
		"", "", "", "", "billing-invoice", "user-maker", nil, &due); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.CreateInvoice(ctx, inv); err != nil {
		t.Fatalf("CreateInvoice: %v", err)
	}
	// What 000004 leaves behind on an invoice issued before it.
	if _, err := pool.Exec(ctx, `UPDATE billing.invoices
		SET approval_id = NULL, ledger_entry_id = NULL, policy_version_id = NULL, workflow_id = NULL, evidence_id = NULL
		WHERE invoice_id = $1::uuid`, invoiceID); err != nil {
		t.Fatalf("simulate cleared placeholders: %v", err)
	}

	got, err := repo.GetInvoice(ctx, tenant, invoiceID)
	if err != nil || got == nil {
		t.Fatalf("GetInvoice on an invoice with NULL ids: %v, %v", got, err)
	}
	if got.ApprovalID != "" || got.LedgerEntryID != "" {
		t.Fatalf("NULL ids should read as empty, got approval %q ledger %q", got.ApprovalID, got.LedgerEntryID)
	}

	// Writing it back keeps an empty approval/ledger reference as NULL.
	if err := repo.UpdateInvoice(ctx, got); err != nil {
		t.Fatalf("UpdateInvoice: %v", err)
	}
	var approvalNull, ledgerNull bool
	if err := pool.QueryRow(ctx, `SELECT approval_id IS NULL, ledger_entry_id IS NULL FROM billing.invoices WHERE invoice_id = $1::uuid`, invoiceID).
		Scan(&approvalNull, &ledgerNull); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !approvalNull || !ledgerNull {
		t.Fatalf("empty references written as non-NULL: approval NULL=%v ledger NULL=%v", approvalNull, ledgerNull)
	}
}
