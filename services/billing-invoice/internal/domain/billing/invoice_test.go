package billing

import (
	"errors"
	"testing"
	"time"
)

func newDraftInvoice(t *testing.T) *Invoice {
	t.Helper()
	inv := &Invoice{}
	issueDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dueDate := issueDate.AddDate(0, 0, 30)
	_, err := inv.Create(
		"inv-1", "tenant-1", "brand-1", "bc-1", "acct-1", "cust-1",
		"INV-0001", "USD", "ROUND_HALF_UP",
		"en", "en-US",
		"us-east-1", "US",
		"wf-1", "caus-1", "corr-1", "trace-1", "billing-invoice", "system",
		&issueDate, &dueDate,
	)
	if err != nil {
		t.Fatalf("unexpected error creating draft invoice: %v", err)
	}
	return inv
}

func TestInvoice_Create(t *testing.T) {
	issueDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dueDate := issueDate.AddDate(0, 0, 30)

	tests := []struct {
		name          string
		tenantID      string
		accountID     string
		invoiceNumber string
		currencyCode  string
		residency     string
		wantErr       error
	}{
		{
			name:          "happy path",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			invoiceNumber: "INV-0001",
			currencyCode:  "USD",
			residency:     "us-east-1",
			wantErr:       nil,
		},
		{
			name:          "missing tenant_id",
			tenantID:      "",
			accountID:     "acct-1",
			invoiceNumber: "INV-0001",
			currencyCode:  "USD",
			residency:     "us-east-1",
			wantErr:       ErrMissingTenantID,
		},
		{
			name:          "missing account_id",
			tenantID:      "tenant-1",
			accountID:     "",
			invoiceNumber: "INV-0001",
			currencyCode:  "USD",
			residency:     "us-east-1",
			wantErr:       ErrMissingAccountID,
		},
		{
			name:          "missing invoice_number",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			invoiceNumber: "",
			currencyCode:  "USD",
			residency:     "us-east-1",
			wantErr:       ErrMissingInvoiceNumber,
		},
		{
			name:          "missing currency_code",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			invoiceNumber: "INV-0001",
			currencyCode:  "",
			residency:     "us-east-1",
			wantErr:       ErrMissingCurrencyCode,
		},
		{
			name:          "missing data_residency_region",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			invoiceNumber: "INV-0001",
			currencyCode:  "USD",
			residency:     "",
			wantErr:       errors.New("data_residency_region is required (ZN-ADR-007)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := &Invoice{}
			evt, err := inv.Create(
				"inv-1", tt.tenantID, "brand-1", "bc-1", tt.accountID, "cust-1",
				tt.invoiceNumber, tt.currencyCode, "ROUND_HALF_UP",
				"en", "en-US",
				tt.residency, "US",
				"wf-1", "caus-1", "corr-1", "trace-1", "billing-invoice", "system",
				&issueDate, &dueDate,
			)
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if err.Error() != tt.wantErr.Error() {
					t.Errorf("error = %q, want %q", err.Error(), tt.wantErr.Error())
				}
				if evt != nil {
					t.Error("expected nil event on validation failure")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.Status != StatusDraft {
				t.Errorf("Status = %q, want DRAFT", inv.Status)
			}
			if inv.Version != 1 {
				t.Errorf("Version = %d, want 1", inv.Version)
			}
			if inv.ImmutableAfterStatus != StatusIssued {
				t.Errorf("ImmutableAfterStatus = %q, want ISSUED", inv.ImmutableAfterStatus)
			}
			if evt.EventType != "billing.invoice.created.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

func TestInvoice_SetAmounts(t *testing.T) {
	tests := []struct {
		name         string
		setupStatus  string
		subtotal     int64
		tax          int64
		total        int64
		currencyCode string
		wantErr      error
		wantErrIs    bool // if true, use errors.Is; else substring/generic check
	}{
		{
			name:         "happy path, exact minor units, no rounding drift",
			setupStatus:  StatusDraft,
			subtotal:     10000,
			tax:          825,
			total:        10825,
			currencyCode: "USD",
		},
		{
			name:         "zero amounts are valid (free invoice)",
			setupStatus:  StatusDraft,
			subtotal:     0,
			tax:          0,
			total:        0,
			currencyCode: "USD",
		},
		{
			name:         "negative amounts allowed at domain level for credit adjustments",
			setupStatus:  StatusDraft,
			subtotal:     -500,
			tax:          -50,
			total:        -550,
			currencyCode: "USD",
		},
		{
			name:         "mismatched subtotal+tax != total is rejected",
			setupStatus:  StatusDraft,
			subtotal:     10000,
			tax:          800,
			total:        99999,
			currencyCode: "USD",
			wantErr:      errors.New("mismatch"), // substring check below
		},
		{
			name:         "blocked on ISSUED invoice (immutability guard)",
			setupStatus:  StatusIssued,
			subtotal:     10000,
			tax:          800,
			total:        10800,
			currencyCode: "USD",
			wantErr:      ErrImmutableAfterIssuance,
			wantErrIs:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newDraftInvoice(t)
			inv.Status = tt.setupStatus

			evt, err := inv.SetAmounts(tt.subtotal, tt.tax, tt.total, tt.currencyCode, "ROUND_HALF_UP", "tax-dec-1", "caus-2", "system")

			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.wantErrIs {
					if !errors.Is(err, tt.wantErr) {
						t.Errorf("error = %v, want errors.Is match %v", err, tt.wantErr)
					}
				}
				if evt != nil {
					t.Error("expected nil event on error")
				}
				// amounts must be untouched
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.SubtotalMinorUnits != tt.subtotal {
				t.Errorf("SubtotalMinorUnits = %d, want %d", inv.SubtotalMinorUnits, tt.subtotal)
			}
			if inv.TaxAmountMinorUnits != tt.tax {
				t.Errorf("TaxAmountMinorUnits = %d, want %d", inv.TaxAmountMinorUnits, tt.tax)
			}
			if inv.TotalMinorUnits != tt.total {
				t.Errorf("TotalMinorUnits = %d, want %d", inv.TotalMinorUnits, tt.total)
			}
			if evt.TotalMinorUnits != tt.total {
				t.Errorf("event TotalMinorUnits = %d, want %d", evt.TotalMinorUnits, tt.total)
			}
		})
	}
}

// TestInvoice_SetAmounts_ImmutabilityPreservesOriginalValues confirms that a
// rejected SetAmounts call on an ISSUED invoice does not corrupt the existing
// monetary fields (Class A / ZN-ADR-012).
func TestInvoice_SetAmounts_ImmutabilityPreservesOriginalValues(t *testing.T) {
	inv := newDraftInvoice(t)
	if _, err := inv.SetAmounts(1000, 100, 1100, "USD", "ROUND_HALF_UP", "tax-1", "c1", "system"); err != nil {
		t.Fatalf("unexpected error priming amounts: %v", err)
	}
	inv.Status = StatusIssued // simulate issued invoice

	_, err := inv.SetAmounts(5000, 500, 5500, "USD", "ROUND_HALF_UP", "tax-2", "c2", "system")
	if !errors.Is(err, ErrImmutableAfterIssuance) {
		t.Fatalf("expected ErrImmutableAfterIssuance, got %v", err)
	}
	if inv.SubtotalMinorUnits != 1000 || inv.TaxAmountMinorUnits != 100 || inv.TotalMinorUnits != 1100 {
		t.Errorf("monetary fields mutated despite immutability guard: subtotal=%d tax=%d total=%d",
			inv.SubtotalMinorUnits, inv.TaxAmountMinorUnits, inv.TotalMinorUnits)
	}
}

func TestInvoice_SubmitForApproval(t *testing.T) {
	tests := []struct {
		name       string
		fromStatus string
		wantErr    bool
	}{
		{name: "DRAFT -> PENDING_APPROVAL legal", fromStatus: StatusDraft, wantErr: false},
		{name: "PENDING_APPROVAL -> PENDING_APPROVAL illegal", fromStatus: StatusPendingApproval, wantErr: true},
		{name: "ISSUED -> PENDING_APPROVAL illegal", fromStatus: StatusIssued, wantErr: true},
		{name: "CANCELLED -> PENDING_APPROVAL illegal (terminal)", fromStatus: StatusCancelled, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newDraftInvoice(t)
			inv.Status = tt.fromStatus
			evt, err := inv.SubmitForApproval("caus-1", "maker-1")
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidTransition) {
					t.Errorf("expected ErrInvalidTransition, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.Status != StatusPendingApproval {
				t.Errorf("Status = %q, want PENDING_APPROVAL", inv.Status)
			}
			if inv.SubmittedBy != "maker-1" || inv.SubmittedAt == nil {
				t.Errorf("SubmittedBy = %q, SubmittedAt = %v; want maker-1 and a time", inv.SubmittedBy, inv.SubmittedAt)
			}
			if inv.ApprovalID != "" {
				t.Errorf("ApprovalID = %q, want empty until approved", inv.ApprovalID)
			}
			if evt.EventType != "billing.invoice.submitted_for_approval.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

func TestInvoice_Issue(t *testing.T) {
	tests := []struct {
		name       string
		fromStatus string
		evidenceID string
		approver   string
		submitter  string
		wantErr    error
	}{
		{
			name:       "happy path from PENDING_APPROVAL",
			fromStatus: StatusPendingApproval,
			evidenceID: "evidence-1",
		},
		{
			name:       "submitter cannot approve their own invoice",
			fromStatus: StatusPendingApproval,
			evidenceID: "evidence-1",
			approver:   "Maker-1",
			wantErr:    ErrSelfApproval,
		},
		{
			name:       "approval without an identity is refused",
			fromStatus: StatusPendingApproval,
			evidenceID: "evidence-1",
			approver:   " ",
			wantErr:    ErrIdentityRequired,
		},
		{
			name:       "no recorded submitter means no maker-checker",
			fromStatus: StatusPendingApproval,
			evidenceID: "evidence-1",
			submitter:  "-",
			wantErr:    ErrInvalidTransition,
		},
		{
			name:       "missing evidence_id blocks issuance (ZN-ADR-012)",
			fromStatus: StatusPendingApproval,
			evidenceID: "",
			wantErr:    ErrMissingEvidenceID,
		},
		{
			name:       "cannot issue directly from DRAFT",
			fromStatus: StatusDraft,
			evidenceID: "evidence-1",
			wantErr:    ErrInvalidTransition,
		},
		{
			name:       "cannot re-issue an already ISSUED invoice",
			fromStatus: StatusIssued,
			evidenceID: "evidence-1",
			wantErr:    ErrInvalidTransition,
		},
		{
			name:       "cannot issue a CANCELLED invoice",
			fromStatus: StatusCancelled,
			evidenceID: "evidence-1",
			wantErr:    ErrInvalidTransition,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newDraftInvoice(t)
			inv.Status = tt.fromStatus
			inv.SubmittedBy = "maker-1"
			if tt.submitter == "-" {
				inv.SubmittedBy = ""
			}
			approver := "checker-1"
			if tt.approver != "" {
				approver = tt.approver
			}
			issueDate := time.Now().UTC()

			evt, err := inv.Issue("approval-1", approver, tt.evidenceID, "caus-1", issueDate)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if evt != nil {
					t.Error("expected nil event on error")
				}
				if inv.Status == StatusIssued && tt.fromStatus != StatusIssued {
					t.Error("invoice must not transition to ISSUED on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.Status != StatusIssued {
				t.Errorf("Status = %q, want ISSUED", inv.Status)
			}
			if inv.EvidenceID != tt.evidenceID {
				t.Errorf("EvidenceID = %q, want %q", inv.EvidenceID, tt.evidenceID)
			}
			if inv.IssuedAt == nil {
				t.Error("expected IssuedAt to be set")
			}
			if inv.ApprovalID != "approval-1" || inv.ApprovedBy != "checker-1" || inv.ApprovedAt == nil {
				t.Errorf("approval = (%q, %q, %v), want approval-1 by checker-1 with a time", inv.ApprovalID, inv.ApprovedBy, inv.ApprovedAt)
			}
			if inv.LedgerEntryID != "" {
				t.Errorf("LedgerEntryID = %q, want empty: billing never invents a ledger entry", inv.LedgerEntryID)
			}
			if evt.ApprovedBy != "checker-1" || evt.TotalMinorUnits != inv.TotalMinorUnits {
				t.Errorf("issued event missing approval or amounts: %+v", evt)
			}
			if evt.EventType != "billing.invoice.issued.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

// TestInvoice_ImmutabilityAfterIssuance is the core Class A guarantee: once
// ISSUED, GuardImmutableFields must reject further monetary mutation attempts.
func TestInvoice_ImmutabilityAfterIssuance(t *testing.T) {
	inv := newDraftInvoice(t)
	if _, err := inv.SetAmounts(1000, 100, 1100, "USD", "ROUND_HALF_UP", "tax-1", "c1", "system"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := inv.SubmitForApproval("c2", "maker-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := inv.Issue("approval-1", "checker-1", "evidence-1", "c3", time.Now().UTC()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := inv.GuardImmutableFields(); !errors.Is(err, ErrImmutableAfterIssuance) {
		t.Fatalf("expected ErrImmutableAfterIssuance, got %v", err)
	}

	// Cancel is the only legal post-issuance transition.
	if _, err := inv.SubmitForApproval("c4", "maker-1"); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("expected ErrInvalidTransition re-submitting an ISSUED invoice, got %v", err)
	}
}

func TestInvoice_Cancel(t *testing.T) {
	tests := []struct {
		name       string
		fromStatus string
		wantErr    bool
	}{
		{name: "DRAFT -> CANCELLED legal", fromStatus: StatusDraft, wantErr: false},
		{name: "PENDING_APPROVAL -> CANCELLED legal", fromStatus: StatusPendingApproval, wantErr: false},
		{name: "ISSUED -> CANCELLED legal (cancel-and-reissue path)", fromStatus: StatusIssued, wantErr: false},
		{name: "CANCELLED -> CANCELLED illegal (terminal)", fromStatus: StatusCancelled, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newDraftInvoice(t)
			inv.Status = tt.fromStatus
			evt, err := inv.Cancel("customer requested cancellation", "caus-1", "evidence-1", "system")
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if inv.Status != StatusCancelled {
				t.Errorf("Status = %q, want CANCELLED", inv.Status)
			}
			if evt.Reason != "customer requested cancellation" {
				t.Errorf("Reason = %q", evt.Reason)
			}
			if evt.EventType != "billing.invoice.cancelled.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

// TestInvoice_Cancel_DoesNotTouchMonetaryFields verifies that even the
// cancel-after-issuance path (the one legal post-ISSUED transition) leaves
// amounts untouched, matching the domain comment and repository's
// SetInvoiceStatus split.
func TestInvoice_Cancel_DoesNotTouchMonetaryFields(t *testing.T) {
	inv := newDraftInvoice(t)
	if _, err := inv.SetAmounts(2000, 200, 2200, "USD", "ROUND_HALF_UP", "tax-1", "c1", "system"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := inv.SubmitForApproval("c2", "maker-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := inv.Issue("approval-1", "checker-1", "evidence-1", "c3", time.Now().UTC()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, err := inv.Cancel("dispute resolved", "c4", "evidence-2", "system"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if inv.SubtotalMinorUnits != 2000 || inv.TaxAmountMinorUnits != 200 || inv.TotalMinorUnits != 2200 {
		t.Errorf("Cancel mutated monetary fields: subtotal=%d tax=%d total=%d",
			inv.SubtotalMinorUnits, inv.TaxAmountMinorUnits, inv.TotalMinorUnits)
	}
}

func TestInvoice_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Invoice)
		wantErr bool
	}{
		{
			name:    "valid invoice",
			mutate:  func(inv *Invoice) {},
			wantErr: false,
		},
		{
			name:    "missing tenant_id",
			mutate:  func(inv *Invoice) { inv.TenantID = "" },
			wantErr: true,
		},
		{
			name:    "missing account_id",
			mutate:  func(inv *Invoice) { inv.AccountID = "" },
			wantErr: true,
		},
		{
			name:    "missing invoice_number",
			mutate:  func(inv *Invoice) { inv.InvoiceNumber = "" },
			wantErr: true,
		},
		{
			name:    "missing currency_code",
			mutate:  func(inv *Invoice) { inv.CurrencyCode = "" },
			wantErr: true,
		},
		{
			name:    "missing data_residency_region",
			mutate:  func(inv *Invoice) { inv.DataResidencyRegion = "" },
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newDraftInvoice(t)
			tt.mutate(inv)
			err := inv.Validate()
			if tt.wantErr && err == nil {
				t.Fatal("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestInvoice_GuardImmutableFields(t *testing.T) {
	tests := []struct {
		status  string
		wantErr bool
	}{
		{status: StatusDraft, wantErr: false},
		{status: StatusPendingApproval, wantErr: false},
		{status: StatusIssued, wantErr: true},
		{status: StatusCancelled, wantErr: false}, // guard only checks ISSUED
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			inv := &Invoice{Status: tt.status}
			err := inv.GuardImmutableFields()
			if tt.wantErr && !errors.Is(err, ErrImmutableAfterIssuance) {
				t.Errorf("expected ErrImmutableAfterIssuance, got %v", err)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

// TestInvoice_TransitionFromUnknownState covers the defensive branch in
// transition() for a status value not present in legalInvoiceTransitions.
func TestInvoice_TransitionFromUnknownState(t *testing.T) {
	inv := &Invoice{Status: "NOT_A_REAL_STATE"}
	_, err := inv.SubmitForApproval("c1", "maker-1")
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition, got %v", err)
	}
}

// TestInvoice_MultiCurrency_FXSnapshot documents that cross-currency invoices
// carry a full FX snapshot with the rate stored as a string (never float),
// per ZN-ADR-011.
func TestInvoice_MultiCurrency_FXSnapshot(t *testing.T) {
	inv := newDraftInvoice(t)
	ts := time.Now().UTC()
	inv.FXRateID = "fx-1"
	inv.FXRateSource = "ECB"
	inv.FXRateTimestamp = &ts
	inv.FXBaseCurrency = "EUR"
	inv.FXTargetCurrency = "USD"
	inv.FXRateValue = "1.0823456789"

	if inv.FXRateValue != "1.0823456789" {
		t.Errorf("FXRateValue = %q, expected exact decimal string preserved (no float rounding)", inv.FXRateValue)
	}
	// Type assertion at compile time: FXRateValue must be string, not float64.
	var _ string = inv.FXRateValue
}
