package journal

import "context"

type JournalRepository interface {
	// Create inserts a journal entry and all its lines atomically.
	// Must be called within a transaction (usecase owns the boundary).
	Create(ctx context.Context, entry *JournalEntry) error

	GetByID(ctx context.Context, tenantID, journalEntryID string) (*JournalEntry, error)

	// List returns journal entries scoped to tenant, optionally filtered by ledger_period.
	List(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*JournalEntry, error)

	// GetLedgerLines returns ledger lines for a given GL account code scoped to tenant.
	GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*LedgerLine, error)
}
