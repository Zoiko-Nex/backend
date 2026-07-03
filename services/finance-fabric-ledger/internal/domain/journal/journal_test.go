package journal

import "testing"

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
