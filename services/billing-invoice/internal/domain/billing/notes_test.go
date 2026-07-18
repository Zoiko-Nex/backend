package billing

import (
	"errors"
	"testing"
	"time"
)

func issuedInvoiceForNotes(t *testing.T) *Invoice {
	t.Helper()
	inv := newDraftInvoice(t)
	if _, err := inv.SetAmounts(10000, 800, 10800, "USD", "ROUND_HALF_UP", "tax-1", "c1", "system"); err != nil {
		t.Fatalf("unexpected error setting amounts: %v", err)
	}
	if _, err := inv.SubmitForApproval("app-1", "c2", "system"); err != nil {
		t.Fatalf("unexpected error submitting for approval: %v", err)
	}
	if _, err := inv.Issue("ledger-1", "evidence-1", "c3", "system", time.Now().UTC()); err != nil {
		t.Fatalf("unexpected error issuing: %v", err)
	}
	return inv
}

func TestNewCreditNote(t *testing.T) {
	tests := []struct {
		name              string
		invoiceStatus     string
		noteNumber        string
		reasonCode        string
		reasonDescription string
		amount            int64
		taxCredit         int64
		wantErr           error
		wantTotal         int64
	}{
		{
			name:          "happy path against ISSUED invoice",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "OVER_BILLED",
			amount:        1000,
			taxCredit:     80,
			wantTotal:     1080,
		},
		{
			name:          "rejected against DRAFT invoice (correction-only-after-issuance workflow)",
			invoiceStatus: StatusDraft,
			noteNumber:    "CN-0001",
			reasonCode:    "OVER_BILLED",
			amount:        1000,
			taxCredit:     80,
			wantErr:       ErrInvoiceNotIssued,
		},
		{
			name:          "rejected against PENDING_APPROVAL invoice",
			invoiceStatus: StatusPendingApproval,
			noteNumber:    "CN-0001",
			reasonCode:    "OVER_BILLED",
			amount:        1000,
			taxCredit:     80,
			wantErr:       ErrInvoiceNotIssued,
		},
		{
			name:          "rejected against CANCELLED invoice",
			invoiceStatus: StatusCancelled,
			noteNumber:    "CN-0001",
			reasonCode:    "OVER_BILLED",
			amount:        1000,
			taxCredit:     80,
			wantErr:       ErrInvoiceNotIssued,
		},
		{
			name:          "missing note number",
			invoiceStatus: StatusIssued,
			noteNumber:    "",
			reasonCode:    "OVER_BILLED",
			amount:        1000,
			taxCredit:     80,
			wantErr:       ErrMissingNoteNumber,
		},
		{
			name:          "missing reason code",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "",
			amount:        1000,
			taxCredit:     80,
			wantErr:       ErrMissingReasonCode,
		},
		{
			name:          "zero amount credit note is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "ADMIN_CORRECTION",
			amount:        0,
			taxCredit:     0,
			wantErr:       ErrInvalidNoteAmount,
		},
		{
			name:          "negative amount is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "ADMIN_CORRECTION",
			amount:        -100,
			taxCredit:     -8,
			wantErr:       ErrInvalidNoteAmount,
		},
		{
			name:          "negative tax with positive amount is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "ADMIN_CORRECTION",
			amount:        100,
			taxCredit:     -8,
			wantErr:       ErrInvalidNoteAmount,
		},
		{
			name:          "note total exceeding the invoice total is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "CN-0001",
			reasonCode:    "OVER_BILLED",
			amount:        20000,
			taxCredit:     0,
			wantErr:       ErrNoteAmountMismatch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := issuedInvoiceForNotes(t)
			inv.Status = tt.invoiceStatus

			cn, evt, err := NewCreditNote("cn-1", inv, tt.noteNumber, tt.reasonCode, tt.reasonDescription,
				tt.amount, tt.taxCredit, "tax-dec-1", "evidence-2", "corr-1")

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if cn != nil || evt != nil {
					t.Error("expected nil note/event on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cn.Status != NoteIssued {
				t.Errorf("Status = %q, want ISSUED", cn.Status)
			}
			if cn.TotalCreditMinorUnits != tt.wantTotal {
				t.Errorf("TotalCreditMinorUnits = %d, want %d", cn.TotalCreditMinorUnits, tt.wantTotal)
			}
			// Currency/tenant/brand/residency must be inherited from the parent invoice.
			if cn.CurrencyCode != inv.CurrencyCode {
				t.Errorf("CurrencyCode = %q, want inherited %q", cn.CurrencyCode, inv.CurrencyCode)
			}
			if cn.TenantID != inv.TenantID {
				t.Errorf("TenantID = %q, want inherited %q", cn.TenantID, inv.TenantID)
			}
			if cn.BrandID != inv.BrandID {
				t.Errorf("BrandID = %q, want inherited %q", cn.BrandID, inv.BrandID)
			}
			if cn.DataResidencyRegion != inv.DataResidencyRegion {
				t.Errorf("DataResidencyRegion = %q, want inherited %q", cn.DataResidencyRegion, inv.DataResidencyRegion)
			}
			if cn.InvoiceID != inv.InvoiceID {
				t.Errorf("InvoiceID = %q, want %q", cn.InvoiceID, inv.InvoiceID)
			}
			if evt.EventType != "billing.credit_note.issued.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
			if evt.TotalMinorUnits != tt.wantTotal {
				t.Errorf("event TotalMinorUnits = %d, want %d", evt.TotalMinorUnits, tt.wantTotal)
			}
		})
	}
}

func TestNewDebitNote(t *testing.T) {
	tests := []struct {
		name          string
		invoiceStatus string
		noteNumber    string
		reasonCode    string
		amount        int64
		taxDebit      int64
		wantErr       error
		wantTotal     int64
	}{
		{
			name:          "happy path against ISSUED invoice",
			invoiceStatus: StatusIssued,
			noteNumber:    "DN-0001",
			reasonCode:    "UNDER_BILLED",
			amount:        500,
			taxDebit:      40,
			wantTotal:     540,
		},
		{
			name:          "rejected against DRAFT invoice",
			invoiceStatus: StatusDraft,
			noteNumber:    "DN-0001",
			reasonCode:    "UNDER_BILLED",
			amount:        500,
			taxDebit:      40,
			wantErr:       ErrInvoiceNotIssued,
		},
		{
			name:          "missing note number",
			invoiceStatus: StatusIssued,
			noteNumber:    "",
			reasonCode:    "UNDER_BILLED",
			amount:        500,
			taxDebit:      40,
			wantErr:       ErrMissingNoteNumber,
		},
		{
			name:          "missing reason code",
			invoiceStatus: StatusIssued,
			noteNumber:    "DN-0001",
			reasonCode:    "",
			amount:        500,
			taxDebit:      40,
			wantErr:       ErrMissingReasonCode,
		},
		{
			name:          "zero amount debit note is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "DN-0001",
			reasonCode:    "ADMIN_CORRECTION",
			amount:        0,
			taxDebit:      0,
			wantErr:       ErrInvalidNoteAmount,
		},
		{
			name:          "note total exceeding the invoice total is rejected",
			invoiceStatus: StatusIssued,
			noteNumber:    "DN-0001",
			reasonCode:    "UNDER_BILLED",
			amount:        20000,
			taxDebit:      0,
			wantErr:       ErrNoteAmountMismatch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := issuedInvoiceForNotes(t)
			inv.Status = tt.invoiceStatus

			dn, evt, err := NewDebitNote("dn-1", inv, tt.noteNumber, tt.reasonCode, "desc",
				tt.amount, tt.taxDebit, "tax-dec-1", "evidence-2", "corr-1")

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if dn != nil || evt != nil {
					t.Error("expected nil note/event on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if dn.Status != NoteIssued {
				t.Errorf("Status = %q, want ISSUED", dn.Status)
			}
			if dn.TotalDebitMinorUnits != tt.wantTotal {
				t.Errorf("TotalDebitMinorUnits = %d, want %d", dn.TotalDebitMinorUnits, tt.wantTotal)
			}
			if dn.CurrencyCode != inv.CurrencyCode {
				t.Errorf("CurrencyCode = %q, want inherited %q", dn.CurrencyCode, inv.CurrencyCode)
			}
			if evt.EventType != "billing.debit_note.issued.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

// TestNotes_CurrencyAlwaysInheritedFromInvoice guards against a currency
// mismatch bug: notes must never be constructible with a currency different
// from their parent invoice, since the constructors don't accept a currency
// parameter at all -- they always inherit it.
func TestNotes_CurrencyAlwaysInheritedFromInvoice(t *testing.T) {
	inv := issuedInvoiceForNotes(t)
	inv.CurrencyCode = "EUR" // simulate a EUR-denominated issued invoice

	cn, _, err := NewCreditNote("cn-1", inv, "CN-0001", "OVER_BILLED", "", 100, 8, "tax-1", "ev-1", "corr-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cn.CurrencyCode != "EUR" {
		t.Errorf("CreditNote.CurrencyCode = %q, want EUR (inherited, no override possible)", cn.CurrencyCode)
	}

	dn, _, err := NewDebitNote("dn-1", inv, "DN-0001", "UNDER_BILLED", "", 100, 8, "tax-1", "ev-1", "corr-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dn.CurrencyCode != "EUR" {
		t.Errorf("DebitNote.CurrencyCode = %q, want EUR (inherited, no override possible)", dn.CurrencyCode)
	}
}

// TestNotes_NilInvoicePanicsOrIsGuarded documents current behavior when a nil
// invoice pointer is passed: the constructor dereferences inv.Status
// immediately, so callers MUST guard against nil before calling. This test
// pins that defensive expectation via recover so a future nil-check
// regression (or removal) is visible in test output.
func TestNotes_NilInvoicePanicsWithoutGuard(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when passing nil invoice (no nil-guard in NewCreditNote); " +
				"if this now returns an error instead, update this test to match the improved behavior")
		}
	}()
	_, _, _ = NewCreditNote("cn-1", nil, "CN-0001", "OVER_BILLED", "", 100, 8, "tax-1", "ev-1", "corr-1")
}

// TestNotes_TotalIsSumNoRounding verifies notes total is a plain integer sum
// of minor units, with no floating point / rounding drift (ZN-ADR-011).
func TestNotes_TotalIsSumNoRounding(t *testing.T) {
	// issuedInvoiceForNotes sets an invoice total of 10800 minor units
	// (10000 + 800 tax) — all cases here must stay within that cap.
	inv := issuedInvoiceForNotes(t)
	amounts := []struct {
		amount, tax, wantTotal int64
	}{
		{1, 1, 2},
		{9999, 1, 10000},
		{10800, 0, 10800}, // exactly the invoice total is allowed, not just strictly less
	}
	for _, a := range amounts {
		cn, _, err := NewCreditNote("cn-x", inv, "CN-X", "REASON", "", a.amount, a.tax, "", "", "")
		if err != nil {
			t.Fatalf("amount=%d tax=%d: unexpected error: %v", a.amount, a.tax, err)
		}
		if cn.TotalCreditMinorUnits != a.wantTotal {
			t.Errorf("amount=%d tax=%d: TotalCreditMinorUnits = %d, want %d", a.amount, a.tax, cn.TotalCreditMinorUnits, a.wantTotal)
		}
	}
}
