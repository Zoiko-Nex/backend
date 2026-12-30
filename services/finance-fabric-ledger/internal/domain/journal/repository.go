package journal

import (
	"context"
	"time"
)

type JournalRepository interface {
	PeriodRepository

	// Create inserts a journal entry and all its lines atomically.
	// Must be called within a transaction (usecase owns the boundary).
	Create(ctx context.Context, entry *JournalEntry) error

	GetByID(ctx context.Context, tenantID, journalEntryID string) (*JournalEntry, error)

	// List returns journal entries scoped to tenant, optionally filtered by ledger_period.
	List(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*JournalEntry, error)

	// GetLedgerLines returns ledger lines for a given GL account code scoped to tenant.
	GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*LedgerLine, error)

	// ListPostedBetween returns entries posted in a half-open time window,
	// oldest first, for reconciliation.
	//
	// List cannot serve this. It filters on ledger_period — a month string — and
	// orders newest-first with limit/offset, so a reconciler asking about a
	// six-hour window would have to fetch a month and walk pages backwards. A
	// reconciliation that has to paginate is a reconciliation that will silently
	// miss the page it never asked for.
	//
	// This is the third leg of INT-REC-001. The integration domain can see what it
	// asked a provider to do and what the provider said; the authoritative ledger
	// is here, and it is exposed as a read rather than reachable by cross-schema
	// query (P0-3).
	ListPostedBetween(ctx context.Context, tenantID string, from, to time.Time, limit int) ([]*JournalEntry, error)
}
