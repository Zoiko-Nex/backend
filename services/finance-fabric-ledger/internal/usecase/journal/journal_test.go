package journal

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
	"zoikonex/finance-fabric-ledger/internal/domain/outbox"
)

// ---------------------------------------------------------------------------
// Fakes — no database. Local implementations of the repository interfaces.
// ---------------------------------------------------------------------------

type fakeJournalRepo struct {
	entries map[string]*journal.JournalEntry // keyed by tenantID + "|" + journalEntryID
	// createErr, if set, is returned by Create instead of storing the entry.
	createErr error
	// getErr, if set, is returned by GetByID.
	getErr error
	// createCalls records every entry passed to Create, in order, including
	// ones that were "posted" while sharing the same journal_entry_id
	// (used to assert duplicate/idempotency behavior).
	createCalls []*journal.JournalEntry
}

func (f *fakeJournalRepo) PeriodClosed(context.Context, string, string) (bool, error) {
	return false, nil
}

func (f *fakeJournalRepo) AddPeriodChange(context.Context, *journal.PeriodChange) (bool, error) {
	return true, nil
}

func (f *fakeJournalRepo) ListPeriodChanges(context.Context, string, string, int, int) ([]journal.PeriodChange, error) {
	return nil, nil
}

func newFakeJournalRepo() *fakeJournalRepo {
	return &fakeJournalRepo{entries: map[string]*journal.JournalEntry{}}
}

func key(tenantID, journalEntryID string) string {
	return tenantID + "|" + journalEntryID
}

func (f *fakeJournalRepo) Create(ctx context.Context, entry *journal.JournalEntry) error {
	f.createCalls = append(f.createCalls, entry)
	if f.createErr != nil {
		return f.createErr
	}
	// Mirror the production repository's COALESCE(NULLIF($1,''), gen_random_uuid())
	// behavior: an empty journal_entry_id (as PostReversal's usecase caller
	// passes) is assigned a fresh generated ID rather than colliding on "".
	if entry.JournalEntryID == "" {
		entry.JournalEntryID = fmt.Sprintf("generated-%d", len(f.entries)+len(f.createCalls))
	}
	k := key(entry.TenantID, entry.JournalEntryID)
	if _, exists := f.entries[k]; exists {
		// Mimic a unique-constraint violation on the primary key, as Postgres
		// would raise for a duplicate journal_entry_id.
		return errors.New("duplicate key value violates unique constraint \"journal_entries_pkey\"")
	}
	f.entries[k] = entry
	return nil
}

func (f *fakeJournalRepo) GetByID(ctx context.Context, tenantID, journalEntryID string) (*journal.JournalEntry, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	e, ok := f.entries[key(tenantID, journalEntryID)]
	if !ok {
		return nil, nil
	}
	return e, nil
}

func (f *fakeJournalRepo) List(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*journal.JournalEntry, error) {
	var out []*journal.JournalEntry
	for _, e := range f.entries {
		if e.TenantID == tenantID && (ledgerPeriod == "" || e.LedgerPeriod == ledgerPeriod) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeJournalRepo) ListPostedBetween(ctx context.Context, tenantID string, from, to time.Time, limit int) ([]*journal.JournalEntry, error) {
	var out []*journal.JournalEntry
	for _, e := range f.entries {
		// Half-open, matching the real query: an entry posted exactly at the upper
		// bound belongs to the next window, not this one.
		if e.TenantID == tenantID && !e.PostedAt.Before(from) && e.PostedAt.Before(to) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeJournalRepo) GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*journal.LedgerLine, error) {
	var out []*journal.LedgerLine
	for _, e := range f.entries {
		if e.TenantID != tenantID || (ledgerPeriod != "" && e.LedgerPeriod != ledgerPeriod) {
			continue
		}
		for _, l := range e.Lines {
			if l.AccountCode == accountCode {
				out = append(out, l)
			}
		}
	}
	return out, nil
}

type fakeOutboxRepo struct {
	created []*outbox.Outbox
	err     error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.err != nil {
		return f.err
	}
	f.created = append(f.created, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error { return nil }

// fakeTxManager runs the function directly, no real transaction — matching
// the "unit test, no DB" constraint. It does not roll anything back, but
// since the fakes above are simple maps this is sufficient to exercise
// the usecase's control flow (including the fact that an error returned
// from within the transaction propagates out).
type fakeTxManager struct {
	beginErr error
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if f.beginErr != nil {
		return f.beginErr
	}
	return fn(ctx)
}

func validPostCmd() PostJournalCmd {
	return PostJournalCmd{
		ID:                  "je-1",
		TenantID:            "t-1",
		BrandID:             "b-1",
		DataResidencyRegion: "us-east-1",
		JurisdictionCode:    "US",
		EntryType:           journal.EntryTypeInvoice,
		SourceAggregateType: "Invoice",
		SourceAggregateID:   "inv-1",
		CurrencyCode:        "USD",
		Description:         "monthly invoice",
		PolicyVersionID:     "pol-1",
		LedgerPeriod:        "2026-07",
		CorrelationID:       "cor-1",
		CausationID:         "cau-1",
		CreatedBy:           "billing-service",
		Lines: []PostLineCmd{
			{AccountCode: "1200", AccountName: "AR", DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
			{AccountCode: "4000", AccountName: "Revenue", DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		},
	}
}

// ---------------------------------------------------------------------------
// PostJournalEntry
// ---------------------------------------------------------------------------

func TestPostJournalEntry_HappyPath(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	entry, err := uc.PostJournalEntry(context.Background(), validPostCmd())
	if err != nil {
		t.Fatalf("PostJournalEntry failed: %v", err)
	}
	if entry.JournalEntryID != "je-1" {
		t.Errorf("expected JournalEntryID je-1, got %q", entry.JournalEntryID)
	}
	if entry.TotalDebitMinorUnits != 1000 || entry.TotalCreditMinorUnits != 1000 {
		t.Errorf("expected balanced totals of 1000, got debit=%d credit=%d", entry.TotalDebitMinorUnits, entry.TotalCreditMinorUnits)
	}
	if len(repo.entries) != 1 {
		t.Errorf("expected exactly 1 stored entry, got %d", len(repo.entries))
	}
	if len(ob.created) != 1 {
		t.Fatalf("expected exactly 1 outbox message, got %d", len(ob.created))
	}
	if ob.created[0].EventType != "JournalPosted" {
		t.Errorf("expected outbox EventType JournalPosted, got %q", ob.created[0].EventType)
	}
	if ob.created[0].AggregateID != "je-1" {
		t.Errorf("expected outbox AggregateID je-1, got %q", ob.created[0].AggregateID)
	}
	if ob.created[0].Status != "PENDING" {
		t.Errorf("expected outbox Status PENDING, got %q", ob.created[0].Status)
	}
}

func TestPostJournalEntry_ImbalancedEntry_RejectedBeforePersist(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	cmd := validPostCmd()
	cmd.Lines[1].AmountMinorUnits = 999 // now imbalanced

	_, err := uc.PostJournalEntry(context.Background(), cmd)
	if err != journal.ErrImbalancedEntry {
		t.Fatalf("expected ErrImbalancedEntry, got %v", err)
	}
	if len(repo.entries) != 0 {
		t.Errorf("expected no entry persisted on validation failure, got %d", len(repo.entries))
	}
	if len(ob.created) != 0 {
		t.Errorf("expected no outbox event on validation failure, got %d", len(ob.created))
	}
}

func TestPostJournalEntry_CrossCurrencyLines_Rejected(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	cmd := validPostCmd()
	cmd.Lines[1].CurrencyCode = "EUR" // cross-currency vs entry currency USD

	_, err := uc.PostJournalEntry(context.Background(), cmd)
	if err != journal.ErrLineCurrencyMismatch {
		t.Fatalf("expected ErrLineCurrencyMismatch, got %v", err)
	}
	if len(repo.entries) != 0 {
		t.Errorf("expected no entry persisted, got %d", len(repo.entries))
	}
}

func TestPostJournalEntry_ZeroLines_Rejected(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	cmd := validPostCmd()
	cmd.Lines = nil

	_, err := uc.PostJournalEntry(context.Background(), cmd)
	if err != journal.ErrEmptyLines {
		t.Fatalf("expected ErrEmptyLines, got %v", err)
	}
}

func TestPostJournalEntry_InvalidEntryType_Rejected(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	cmd := validPostCmd()
	cmd.EntryType = "BOGUS"

	_, err := uc.PostJournalEntry(context.Background(), cmd)
	if err != journal.ErrInvalidEntryType {
		t.Fatalf("expected ErrInvalidEntryType, got %v", err)
	}
}

// Duplicate posting via the same idempotency/journal-entry ID: the usecase
// layer does not itself implement idempotency-key deduplication, but a
// repeat Post with the same ID must not silently overwrite the first
// (append-only). The repository's uniqueness constraint (simulated here)
// is the enforcement point, and it must surface as an error rather than
// a second, different-looking success.
func TestPostJournalEntry_DuplicateJournalEntryID_RejectedNotOverwritten(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	cmd := validPostCmd()
	if _, err := uc.PostJournalEntry(context.Background(), cmd); err != nil {
		t.Fatalf("first PostJournalEntry failed: %v", err)
	}

	// Re-post with the same ID and tenant, simulating an idempotency-key replay
	// racing with (or following) the original request, but with a mutated
	// payload to prove the original is not silently replaced.
	cmd2 := validPostCmd()
	cmd2.Description = "a different description that must never land"
	if _, err := uc.PostJournalEntry(context.Background(), cmd2); err == nil {
		t.Fatalf("expected duplicate journal_entry_id to be rejected, got success")
	}

	stored := repo.entries[key("t-1", "je-1")]
	if stored.Description != "monthly invoice" {
		t.Fatalf("original entry must remain unchanged after rejected duplicate; got description %q", stored.Description)
	}
	if len(ob.created) != 1 {
		t.Fatalf("expected only 1 outbox event across both attempts, got %d", len(ob.created))
	}
}

func TestPostJournalEntry_OutboxFailure_PropagatesAndDoesNotSwallow(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{err: errors.New("outbox insert failed")}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	_, err := uc.PostJournalEntry(context.Background(), validPostCmd())
	if err == nil {
		t.Fatal("expected error when outbox write fails")
	}
}

func TestPostJournalEntry_RepoCreateFailure_Propagates(t *testing.T) {
	repo := newFakeJournalRepo()
	repo.createErr = errors.New("db unavailable")
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	_, err := uc.PostJournalEntry(context.Background(), validPostCmd())
	if err == nil {
		t.Fatal("expected error when repo.Create fails")
	}
	if len(ob.created) != 0 {
		t.Errorf("expected no outbox event when Create fails first, got %d", len(ob.created))
	}
}

func TestPostJournalEntry_TransactionBeginFailure_Propagates(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{beginErr: errors.New("connection pool exhausted")})

	_, err := uc.PostJournalEntry(context.Background(), validPostCmd())
	if err == nil {
		t.Fatal("expected error when transaction cannot begin")
	}
}

// ---------------------------------------------------------------------------
// PostReversal
// ---------------------------------------------------------------------------

func seedPostedEntry(t *testing.T, repo *fakeJournalRepo, entryType string) *journal.JournalEntry {
	t.Helper()
	e := &journal.JournalEntry{}
	lines := []*journal.LedgerLine{
		{AccountCode: "1200", AccountName: "AR", DebitCredit: "D", AmountMinorUnits: 1000, CurrencyCode: "USD"},
		{AccountCode: "4000", AccountName: "Revenue", DebitCredit: "C", AmountMinorUnits: 1000, CurrencyCode: "USD"},
	}
	if _, err := e.Post(
		"je-orig", "t-1", "b-1", "us-east-1", "US",
		entryType, "Invoice", "inv-1",
		"USD", "original", "pol-1", "2026-07",
		"cor-1", "cau-1", "billing-service", lines,
	); err != nil {
		t.Fatalf("seed Post failed: %v", err)
	}
	if err := repo.Create(context.Background(), e); err != nil {
		t.Fatalf("seed Create failed: %v", err)
	}
	return e
}

func TestPostReversal_HappyPath(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	rev, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-2", "cau-2", "collections-service")
	if err != nil {
		t.Fatalf("PostReversal failed: %v", err)
	}
	if rev.EntryType != journal.EntryTypeReversal {
		t.Errorf("expected reversal EntryType, got %q", rev.EntryType)
	}
	if rev.ReversalOfEntryID != "je-orig" {
		t.Errorf("expected ReversalOfEntryID je-orig, got %q", rev.ReversalOfEntryID)
	}
	// Original must still exist, unmodified, alongside the new reversal (append-only).
	original := repo.entries[key("t-1", "je-orig")]
	if original == nil {
		t.Fatal("expected original entry to still exist")
	}
	if original.EntryType != journal.EntryTypeInvoice {
		t.Errorf("original entry type must remain INVOICE, got %q", original.EntryType)
	}
	if len(repo.entries) != 2 {
		t.Errorf("expected original + reversal = 2 entries stored, got %d", len(repo.entries))
	}
	if len(ob.created) != 1 {
		t.Fatalf("expected 1 outbox event for the reversal, got %d", len(ob.created))
	}
}

func TestPostReversal_NotFound_ReturnsError(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	_, err := uc.PostReversal(context.Background(), "t-1", "does-not-exist", "cor-2", "cau-2", "system")
	if err == nil {
		t.Fatal("expected error for missing journal entry")
	}
}

func TestPostReversal_RepoLookupError_Propagates(t *testing.T) {
	repo := newFakeJournalRepo()
	repo.getErr = errors.New("db timeout")
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	_, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-2", "cau-2", "system")
	if err == nil {
		t.Fatal("expected repo lookup error to propagate")
	}
}

// Enforces: cannot reverse a reversal (the usecase-level guard).
func TestPostReversal_CannotReverseAReversal(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	rev, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-2", "cau-2", "system")
	if err != nil {
		t.Fatalf("first PostReversal failed: %v", err)
	}

	_, err = uc.PostReversal(context.Background(), "t-1", rev.JournalEntryID, "cor-3", "cau-3", "system")
	if err == nil {
		t.Fatal("expected error when attempting to reverse a REVERSAL entry")
	}
}

// Documents the current gap: reversing the SAME original entry a second time
// (as opposed to reversing the reversal) is NOT blocked anywhere in the
// usecase today, since ErrAlreadyReversed is unused. This pins current
// behavior; tightening this is a deliberate follow-up, not something this
// test suite should silently paper over.
func TestPostReversal_SameOriginalReversedTwice_CurrentlyNotBlocked(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	if _, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-2", "cau-2", "system"); err != nil {
		t.Fatalf("first reversal failed: %v", err)
	}
	// PostReversal always passes "" as the new entry ID; the repository
	// (postgres COALESCE/gen_random_uuid, mirrored by the fake) assigns a
	// fresh ID each call, so reversing the same original twice does not
	// collide on primary key — it simply succeeds a second time.
	_, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-3", "cau-3", "system")
	if err != nil {
		t.Fatalf("expected second reversal of the same original to currently succeed (no ErrAlreadyReversed enforcement), got: %v", err)
	}
}

func TestPostReversal_OutboxFailure_Propagates(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	ob.err = errors.New("outbox down")
	_, err := uc.PostReversal(context.Background(), "t-1", "je-orig", "cor-2", "cau-2", "system")
	if err == nil {
		t.Fatal("expected error when outbox write fails during reversal")
	}
}

// ---------------------------------------------------------------------------
// GetJournalEntry / ListJournalEntries / GetLedgerLines — thin passthroughs
// ---------------------------------------------------------------------------

func TestGetJournalEntry_Passthrough(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	got, err := uc.GetJournalEntry(context.Background(), "t-1", "je-orig")
	if err != nil {
		t.Fatalf("GetJournalEntry failed: %v", err)
	}
	if got == nil || got.JournalEntryID != "je-orig" {
		t.Fatalf("expected je-orig, got %+v", got)
	}
}

func TestGetJournalEntry_NotFound_ReturnsNilNoError(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})

	got, err := uc.GetJournalEntry(context.Background(), "t-1", "missing")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil entry for missing id, got %+v", got)
	}
}

func TestGetJournalEntry_TenantIsolation(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice) // tenant t-1

	got, err := uc.GetJournalEntry(context.Background(), "t-other", "je-orig")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil entry when tenant does not match, got %+v", got)
	}
}

func TestListJournalEntries_FiltersByLedgerPeriod(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice) // ledger_period 2026-07

	got, err := uc.ListJournalEntries(context.Background(), "t-1", "2099-01", 10, 0)
	if err != nil {
		t.Fatalf("ListJournalEntries failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 entries for non-matching ledger period, got %d", len(got))
	}

	got, err = uc.ListJournalEntries(context.Background(), "t-1", "2026-07", 10, 0)
	if err != nil {
		t.Fatalf("ListJournalEntries failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 entry for matching ledger period, got %d", len(got))
	}
}

func TestGetLedgerLines_FiltersByAccountCode(t *testing.T) {
	repo := newFakeJournalRepo()
	ob := &fakeOutboxRepo{}
	uc := NewJournalUsecase(repo, ob, &fakeTxManager{})
	seedPostedEntry(t, repo, journal.EntryTypeInvoice)

	lines, err := uc.GetLedgerLines(context.Background(), "t-1", "1200", "2026-07", 10, 0)
	if err != nil {
		t.Fatalf("GetLedgerLines failed: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected 1 line for account 1200, got %d", len(lines))
	}
	if lines[0].AccountCode != "1200" {
		t.Errorf("expected account code 1200, got %q", lines[0].AccountCode)
	}

	none, err := uc.GetLedgerLines(context.Background(), "t-1", "9999", "2026-07", 10, 0)
	if err != nil {
		t.Fatalf("GetLedgerLines failed: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("expected 0 lines for unknown account code, got %d", len(none))
	}
}
