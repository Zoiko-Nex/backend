package journal

import (
	"testing"
	"time"
)

// baseEntry builds a minimally-valid single-currency USD entry with the given lines.
func baseEntry(currency string, lines []*LedgerLine) *JournalEntry {
	return &JournalEntry{
		TenantID:            "t-1",
		SourceAggregateType: "Invoice",
		SourceAggregateID:   "inv-1",
		EntryType:           EntryTypePayment,
		CurrencyCode:        currency,
		Lines:               lines,
	}
}

func TestValidate_BalancedSingleCurrency(t *testing.T) {
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
	})
	if err := e.Validate(); err != nil {
		t.Fatalf("expected balanced USD entry to validate, got %v", err)
	}
}

func TestValidate_LineInheritsEntryCurrency(t *testing.T) {
	// Empty line currency is allowed — it inherits the entry currency.
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 500},
		{DebitCredit: "C", AmountMinorUnits: 500},
	})
	if err := e.Validate(); err != nil {
		t.Fatalf("expected inherited-currency entry to validate, got %v", err)
	}
}

// The core cross-currency guard: debit in USD, credit in EUR nets to equal
// integer totals but is NOT a balanced entry. It must be rejected rather than
// silently accepted by summing across currencies.
func TestValidate_RejectsCrossCurrencyEvenWhenTotalsMatch(t *testing.T) {
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "EUR"},
	})
	if err := e.Validate(); err != ErrLineCurrencyMismatch {
		t.Fatalf("expected ErrLineCurrencyMismatch, got %v", err)
	}
}

func TestValidate_RejectsImbalancedSingleCurrency(t *testing.T) {
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 900, CurrencyCode: "USD"},
	})
	if err := e.Validate(); err != ErrImbalancedEntry {
		t.Fatalf("expected ErrImbalancedEntry, got %v", err)
	}
}

func TestPost_StampsInheritedLineCurrency(t *testing.T) {
	e := &JournalEntry{}
	lines := []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 250}, // no currency → should inherit
		{DebitCredit: "C", AmountMinorUnits: 250, CurrencyCode: "USD"},
	}
	if _, err := e.Post(
		"je-1", "t-1", "b-1", "eu-west-1", "GB",
		EntryTypePayment, "Invoice", "inv-1",
		"USD", "desc", "pol-1", "2026-07",
		"cor-1", "cau-1", "system", lines,
	); err != nil {
		t.Fatalf("Post failed: %v", err)
	}
	if e.Lines[0].CurrencyCode != "USD" {
		t.Fatalf("expected inherited line currency USD, got %q", e.Lines[0].CurrencyCode)
	}
}

// ---------------------------------------------------------------------------
// Validate — table-driven coverage of all guard clauses
// ---------------------------------------------------------------------------

func TestValidate_TableDriven(t *testing.T) {
	twoBalancedLines := []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
	}

	tests := []struct {
		name    string
		entry   *JournalEntry
		wantErr error
	}{
		{
			name: "missing tenant id",
			entry: &JournalEntry{
				SourceAggregateType: "Invoice", SourceAggregateID: "inv-1",
				EntryType: EntryTypePayment, CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: ErrMissingTenantID,
		},
		{
			name: "missing source aggregate type",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateID: "inv-1",
				EntryType: EntryTypePayment, CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: ErrMissingSourceAggregate,
		},
		{
			name: "missing source aggregate id",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateType: "Invoice",
				EntryType: EntryTypePayment, CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: ErrMissingSourceAggregate,
		},
		{
			name: "missing currency",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateType: "Invoice", SourceAggregateID: "inv-1",
				EntryType: EntryTypePayment, Lines: twoBalancedLines,
			},
			wantErr: ErrMissingCurrency,
		},
		{
			name: "invalid entry type",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateType: "Invoice", SourceAggregateID: "inv-1",
				EntryType: "NOT_A_REAL_TYPE", CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: ErrInvalidEntryType,
		},
		{
			name: "empty entry type",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateType: "Invoice", SourceAggregateID: "inv-1",
				EntryType: "", CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: ErrInvalidEntryType,
		},
		{
			name:    "nil lines",
			entry:   baseEntry("USD", nil),
			wantErr: ErrEmptyLines,
		},
		{
			name:    "zero lines",
			entry:   baseEntry("USD", []*LedgerLine{}),
			wantErr: ErrEmptyLines,
		},
		{
			name: "single line only",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			}),
			wantErr: ErrEmptyLines,
		},
		{
			name: "negative amount",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: -100, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: -100, CurrencyCode: "USD"},
			}),
			wantErr: ErrNegativeAmount,
		},
		{
			name: "invalid debit_credit value",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "X", AmountMinorUnits: 1000, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			}),
			wantErr: ErrInvalidDebitCredit,
		},
		{
			name: "lowercase debit_credit rejected (enum is case-sensitive)",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "d", AmountMinorUnits: 1000, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			}),
			wantErr: ErrInvalidDebitCredit,
		},
		{
			name: "empty debit_credit",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "", AmountMinorUnits: 1000, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			}),
			wantErr: ErrInvalidDebitCredit,
		},
		{
			name: "cross-currency line mismatch even though totals match",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "EUR"},
			}),
			wantErr: ErrLineCurrencyMismatch,
		},
		{
			name: "imbalanced debits and credits",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 999, CurrencyCode: "USD"},
			}),
			wantErr: ErrImbalancedEntry,
		},
		{
			name: "all-debit lines with no offsetting credit",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 500, CurrencyCode: "USD"},
				{DebitCredit: "D", AmountMinorUnits: 500, CurrencyCode: "USD"},
			}),
			wantErr: ErrImbalancedEntry,
		},
		{
			name: "zero-amount balanced entry is currently accepted",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 0, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 0, CurrencyCode: "USD"},
			}),
			wantErr: nil,
		},
		{
			name: "multi-line balanced entry (3 debits, 1 credit)",
			entry: baseEntry("USD", []*LedgerLine{
				{DebitCredit: "D", AmountMinorUnits: 300, CurrencyCode: "USD"},
				{DebitCredit: "D", AmountMinorUnits: 200, CurrencyCode: "USD"},
				{DebitCredit: "D", AmountMinorUnits: 500, CurrencyCode: "USD"},
				{DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			}),
			wantErr: nil,
		},
		{
			name: "valid reversal entry type",
			entry: &JournalEntry{
				TenantID: "t-1", SourceAggregateType: "Invoice", SourceAggregateID: "inv-1",
				EntryType: EntryTypeReversal, CurrencyCode: "USD", Lines: twoBalancedLines,
			},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.entry.Validate()
			if err != tt.wantErr {
				t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidate_SetsTotalsOnSuccess(t *testing.T) {
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 700, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 300, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 400, CurrencyCode: "USD"},
	})
	if err := e.Validate(); err != nil {
		t.Fatalf("expected valid entry, got %v", err)
	}
	if e.TotalDebitMinorUnits != 700 {
		t.Fatalf("expected TotalDebitMinorUnits=700, got %d", e.TotalDebitMinorUnits)
	}
	if e.TotalCreditMinorUnits != 700 {
		t.Fatalf("expected TotalCreditMinorUnits=700, got %d", e.TotalCreditMinorUnits)
	}
}

func TestValidate_DoesNotMutateTotalsOnFailure(t *testing.T) {
	e := baseEntry("USD", []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 1, CurrencyCode: "USD"},
	})
	if err := e.Validate(); err != ErrImbalancedEntry {
		t.Fatalf("expected ErrImbalancedEntry, got %v", err)
	}
	// Totals must remain at zero value; a rejected entry must not look posted.
	if e.TotalDebitMinorUnits != 0 || e.TotalCreditMinorUnits != 0 {
		t.Fatalf("expected totals untouched on validation failure, got debit=%d credit=%d",
			e.TotalDebitMinorUnits, e.TotalCreditMinorUnits)
	}
}

// ---------------------------------------------------------------------------
// Post — happy path, validation propagation, side-effect scoping
// ---------------------------------------------------------------------------

func TestPost_HappyPath_ReturnsEventMatchingEntry(t *testing.T) {
	e := &JournalEntry{}
	lines := []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1500, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 1500, CurrencyCode: "USD"},
	}
	before := time.Now().UTC()
	event, err := e.Post(
		"je-42", "t-9", "b-9", "us-east-1", "US",
		EntryTypeInvoice, "Invoice", "inv-42",
		"USD", "monthly invoice", "pol-3", "2026-07",
		"cor-9", "cau-9", "billing-service", lines,
	)
	after := time.Now().UTC()
	if err != nil {
		t.Fatalf("Post failed: %v", err)
	}
	if event.JournalEntryID != "je-42" {
		t.Errorf("expected JournalEntryID je-42, got %q", event.JournalEntryID)
	}
	if event.TotalMinorUnits != 1500 {
		t.Errorf("expected TotalMinorUnits 1500, got %d", event.TotalMinorUnits)
	}
	if event.CurrencyCode != "USD" {
		t.Errorf("expected currency USD, got %q", event.CurrencyCode)
	}
	if e.Version != 1 {
		t.Errorf("expected Version=1 on first post, got %d", e.Version)
	}
	if e.PostedAt.Before(before) || e.PostedAt.After(after) {
		t.Errorf("expected PostedAt to be set to now(), got %v (window %v..%v)", e.PostedAt, before, after)
	}
	if !event.PostedAt.Equal(e.PostedAt) {
		t.Errorf("expected event.PostedAt to equal entry.PostedAt")
	}
}

func TestPost_ValidationFailure_ReturnsNilEventAndError(t *testing.T) {
	e := &JournalEntry{}
	lines := []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 999, CurrencyCode: "USD"},
	}
	event, err := e.Post(
		"je-1", "t-1", "b-1", "us-east-1", "US",
		EntryTypeInvoice, "Invoice", "inv-1",
		"USD", "desc", "pol-1", "2026-07",
		"cor-1", "cau-1", "system", lines,
	)
	if err != ErrImbalancedEntry {
		t.Fatalf("expected ErrImbalancedEntry, got %v", err)
	}
	if event != nil {
		t.Fatalf("expected nil event on validation failure, got %+v", event)
	}
}

func TestPost_EachLineStampedWithTenantRegionAndPostedAt(t *testing.T) {
	e := &JournalEntry{}
	lines := []*LedgerLine{
		{DebitCredit: "D", AmountMinorUnits: 100, CurrencyCode: "USD"},
		{DebitCredit: "C", AmountMinorUnits: 100, CurrencyCode: "USD"},
	}
	if _, err := e.Post(
		"je-1", "t-77", "b-1", "ap-south-1", "IN",
		EntryTypePayment, "Invoice", "inv-1",
		"USD", "desc", "pol-1", "2026-07",
		"cor-1", "cau-1", "system", lines,
	); err != nil {
		t.Fatalf("Post failed: %v", err)
	}
	for i, l := range e.Lines {
		if l.TenantID != "t-77" {
			t.Errorf("line %d: expected TenantID t-77, got %q", i, l.TenantID)
		}
		if l.DataResidencyRegion != "ap-south-1" {
			t.Errorf("line %d: expected DataResidencyRegion ap-south-1, got %q", i, l.DataResidencyRegion)
		}
		if !l.PostedAt.Equal(e.PostedAt) {
			t.Errorf("line %d: expected PostedAt to match entry PostedAt", i)
		}
	}
}

// ---------------------------------------------------------------------------
// PostReversal — append-only correction workflow
// ---------------------------------------------------------------------------

func originalPostedEntry(t *testing.T) *JournalEntry {
	t.Helper()
	orig := &JournalEntry{}
	lines := []*LedgerLine{
		{AccountCode: "4000", AccountName: "Revenue", DebitCredit: "C", AmountMinorUnits: 2000, CurrencyCode: "USD", Description: "invoice line"},
		{AccountCode: "1200", AccountName: "AR", DebitCredit: "D", AmountMinorUnits: 2000, CurrencyCode: "USD", Description: "invoice line"},
	}
	if _, err := orig.Post(
		"je-orig-1", "t-1", "b-1", "us-east-1", "US",
		EntryTypeInvoice, "Invoice", "inv-1",
		"USD", "original invoice", "pol-1", "2026-07",
		"cor-1", "cau-1", "billing-service", lines,
	); err != nil {
		t.Fatalf("failed to build original posted entry: %v", err)
	}
	return orig
}

func TestPostReversal_SwapsDebitCreditSides(t *testing.T) {
	orig := originalPostedEntry(t)
	rev, event, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "collections-service")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	if len(rev.Lines) != len(orig.Lines) {
		t.Fatalf("expected %d reversal lines, got %d", len(orig.Lines), len(rev.Lines))
	}
	for i, rl := range rev.Lines {
		ol := orig.Lines[i]
		wantSide := "D"
		if ol.DebitCredit == "D" {
			wantSide = "C"
		}
		if rl.DebitCredit != wantSide {
			t.Errorf("line %d: expected side %q, got %q", i, wantSide, rl.DebitCredit)
		}
		if rl.AmountMinorUnits != ol.AmountMinorUnits {
			t.Errorf("line %d: expected same amount %d, got %d", i, ol.AmountMinorUnits, rl.AmountMinorUnits)
		}
		if rl.AccountCode != ol.AccountCode {
			t.Errorf("line %d: expected same account code %q, got %q", i, ol.AccountCode, rl.AccountCode)
		}
	}
	if event.EntryType != EntryTypeReversal {
		t.Errorf("expected event EntryType REVERSAL, got %q", event.EntryType)
	}
	if rev.ReversalOfEntryID != orig.JournalEntryID {
		t.Errorf("expected ReversalOfEntryID %q, got %q", orig.JournalEntryID, rev.ReversalOfEntryID)
	}
}

func TestPostReversal_OriginalEntryNeverMutated(t *testing.T) {
	orig := originalPostedEntry(t)
	// Deep-copy the fields we care about before reversal so we can prove immutability.
	origSnapshotDebit := orig.TotalDebitMinorUnits
	origSnapshotCredit := orig.TotalCreditMinorUnits
	origLine0Side := orig.Lines[0].DebitCredit
	origLine0Amount := orig.Lines[0].AmountMinorUnits
	origVersion := orig.Version
	origReversalOf := orig.ReversalOfEntryID

	_, _, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "collections-service")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}

	if orig.TotalDebitMinorUnits != origSnapshotDebit || orig.TotalCreditMinorUnits != origSnapshotCredit {
		t.Errorf("original entry totals mutated by PostReversal: debit %d->%d, credit %d->%d",
			origSnapshotDebit, orig.TotalDebitMinorUnits, origSnapshotCredit, orig.TotalCreditMinorUnits)
	}
	if orig.Lines[0].DebitCredit != origLine0Side {
		t.Errorf("original line0 side mutated: %q -> %q", origLine0Side, orig.Lines[0].DebitCredit)
	}
	if orig.Lines[0].AmountMinorUnits != origLine0Amount {
		t.Errorf("original line0 amount mutated: %d -> %d", origLine0Amount, orig.Lines[0].AmountMinorUnits)
	}
	if orig.Version != origVersion {
		t.Errorf("original entry version mutated: %d -> %d", origVersion, orig.Version)
	}
	if orig.ReversalOfEntryID != origReversalOf {
		t.Errorf("original entry ReversalOfEntryID mutated: %q -> %q", origReversalOf, orig.ReversalOfEntryID)
	}
	if orig.EntryType != EntryTypeInvoice {
		t.Errorf("original entry type mutated: got %q, want INVOICE", orig.EntryType)
	}
}

func TestPostReversal_PropagatesTenantBrandRegionJurisdictionCurrency(t *testing.T) {
	orig := originalPostedEntry(t)
	rev, _, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "collections-service")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	if rev.TenantID != orig.TenantID {
		t.Errorf("expected TenantID %q, got %q", orig.TenantID, rev.TenantID)
	}
	if rev.BrandID != orig.BrandID {
		t.Errorf("expected BrandID %q, got %q", orig.BrandID, rev.BrandID)
	}
	if rev.DataResidencyRegion != orig.DataResidencyRegion {
		t.Errorf("expected DataResidencyRegion %q, got %q", orig.DataResidencyRegion, rev.DataResidencyRegion)
	}
	if rev.JurisdictionCode != orig.JurisdictionCode {
		t.Errorf("expected JurisdictionCode %q, got %q", orig.JurisdictionCode, rev.JurisdictionCode)
	}
	if rev.CurrencyCode != orig.CurrencyCode {
		t.Errorf("expected CurrencyCode %q, got %q", orig.CurrencyCode, rev.CurrencyCode)
	}
	if rev.SourceAggregateType != orig.SourceAggregateType || rev.SourceAggregateID != orig.SourceAggregateID {
		t.Errorf("expected reversal to carry forward source aggregate reference")
	}
	if rev.PolicyVersionID != orig.PolicyVersionID {
		t.Errorf("expected PolicyVersionID carried forward, got %q want %q", rev.PolicyVersionID, orig.PolicyVersionID)
	}
	if rev.LedgerPeriod != orig.LedgerPeriod {
		t.Errorf("expected LedgerPeriod carried forward, got %q want %q", rev.LedgerPeriod, orig.LedgerPeriod)
	}
}

func TestPostReversal_StillBalances(t *testing.T) {
	orig := originalPostedEntry(t)
	rev, _, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "collections-service")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	if rev.TotalDebitMinorUnits != rev.TotalCreditMinorUnits {
		t.Fatalf("reversal entry itself is imbalanced: debit=%d credit=%d", rev.TotalDebitMinorUnits, rev.TotalCreditMinorUnits)
	}
	if rev.TotalDebitMinorUnits != orig.TotalDebitMinorUnits {
		t.Fatalf("expected reversal totals to match original: got %d want %d", rev.TotalDebitMinorUnits, orig.TotalDebitMinorUnits)
	}
}

// KNOWN GAP (documented, not silently fixed): ErrAlreadyReversed is declared in
// this package but nothing in PostReversal or Validate currently enforces
// "an entry may only be reversed once." Reversing the same original twice
// succeeds today. This test pins the CURRENT behavior so a future fix is a
// deliberate, visible change rather than a silent regression.
func TestPostReversal_DoubleReversal_CurrentlyNotBlocked(t *testing.T) {
	orig := originalPostedEntry(t)
	_, _, err1 := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "collections-service")
	if err1 != nil {
		t.Fatalf("first PostReversal failed: %v", err1)
	}
	_, _, err2 := PostReversal(orig, "je-rev-2", "cor-3", "cau-3", "collections-service")
	if err2 != nil {
		t.Fatalf("expected second PostReversal to currently succeed (no guard implemented), got error: %v", err2)
	}
}

func TestPostReversal_OfAReversalEntry_DomainLayerDoesNotBlock(t *testing.T) {
	// The domain-level PostReversal has no entry-type guard; the "cannot reverse
	// a reversal" rule lives in the usecase layer (see usecase tests). This test
	// documents that the domain function itself is permissive by design (it is a
	// pure builder), so the guard must not be silently dropped from the usecase.
	orig := originalPostedEntry(t)
	rev1, _, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "system")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	_, _, err = PostReversal(rev1, "je-rev-2", "cor-3", "cau-3", "system")
	if err != nil {
		t.Fatalf("expected domain-level PostReversal of a reversal to succeed (guard is usecase-level), got %v", err)
	}
}

func TestPostReversal_DescriptionsPrefixedAsReversal(t *testing.T) {
	orig := originalPostedEntry(t)
	rev, _, err := PostReversal(orig, "je-rev-1", "cor-2", "cau-2", "system")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	for i, l := range rev.Lines {
		want := "Reversal of: " + orig.Lines[i].Description
		if l.Description != want {
			t.Errorf("line %d: expected description %q, got %q", i, want, l.Description)
		}
	}
}
