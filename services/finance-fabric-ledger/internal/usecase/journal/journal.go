package journal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
	"zoikonex/finance-fabric-ledger/internal/domain/outbox"
	pgstore "zoikonex/finance-fabric-ledger/internal/repository/postgres"
)

type PostJournalCmd struct {
	ID                  string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	EntryType           string
	SourceAggregateType string
	SourceAggregateID   string
	CurrencyCode        string
	Description         string
	PolicyVersionID     string
	LedgerPeriod        string
	CorrelationID       string
	CausationID         string
	CreatedBy           string
	Lines               []PostLineCmd
}

type PostLineCmd struct {
	AccountCode      string
	AccountName      string
	DebitCredit      string
	AmountMinorUnits int64
	CurrencyCode     string
	TaxCategory      string
	Description      string
}

type JournalUsecase interface {
	PostJournalEntry(ctx context.Context, cmd PostJournalCmd) (*journal.JournalEntry, error)
	GetJournalEntry(ctx context.Context, tenantID, journalEntryID string) (*journal.JournalEntry, error)
	ListJournalEntries(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*journal.JournalEntry, error)
	// ListForReconciliation serves the third leg of INT-REC-001 to the
	// integration domain: entries posted in a window, oldest first.
	ListForReconciliation(ctx context.Context, tenantID string, from, to time.Time, limit int) ([]*journal.JournalEntry, error)
	PostReversal(ctx context.Context, tenantID, journalEntryID, correlationID, causationID, createdBy string) (*journal.JournalEntry, error)
	GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*journal.LedgerLine, error)
	ChangePeriod(ctx context.Context, c journal.PeriodChange) (*journal.PeriodChange, error)
	PeriodClosed(ctx context.Context, tenantID, period string) (bool, error)
	PeriodChanges(ctx context.Context, tenantID, period string, limit, offset int) ([]journal.PeriodChange, error)
}

type journalUsecase struct {
	repo       journal.JournalRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewJournalUsecase(repo journal.JournalRepository, outboxRepo outbox.OutboxRepository, txManager pgstore.TxManager) JournalUsecase {
	return &journalUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *journalUsecase) PostJournalEntry(ctx context.Context, cmd PostJournalCmd) (*journal.JournalEntry, error) {
	lines := make([]*journal.LedgerLine, len(cmd.Lines))
	for i, l := range cmd.Lines {
		lines[i] = &journal.LedgerLine{
			AccountCode:      l.AccountCode,
			AccountName:      l.AccountName,
			DebitCredit:      l.DebitCredit,
			AmountMinorUnits: l.AmountMinorUnits,
			CurrencyCode:     l.CurrencyCode,
			TaxCategory:      l.TaxCategory,
			Description:      l.Description,
		}
	}

	// An entry always belongs to a month, or it would escape a closed one.
	if cmd.LedgerPeriod == "" {
		cmd.LedgerPeriod = journal.PeriodOf(time.Now())
	}

	var created *journal.JournalEntry
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		e := &journal.JournalEntry{}
		event, err := e.Post(
			cmd.ID, cmd.TenantID, cmd.BrandID,
			cmd.DataResidencyRegion, cmd.JurisdictionCode,
			cmd.EntryType, cmd.SourceAggregateType, cmd.SourceAggregateID,
			cmd.CurrencyCode, cmd.Description, cmd.PolicyVersionID, cmd.LedgerPeriod,
			cmd.CorrelationID, cmd.CausationID, cmd.CreatedBy,
			lines,
		)
		if err != nil {
			return err
		}
		if err := u.openPeriod(ctx, e.TenantID, e.LedgerPeriod); err != nil {
			return err
		}
		if err := u.repo.Create(ctx, e); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "JournalEntry",
			AggregateID:   e.JournalEntryID,
			EventType:     "JournalPosted",
			PayloadJSON:   string(payload),
			Status:        "PENDING",
			TenantID:      e.TenantID,
			BrandID:       e.BrandID,
		}); err != nil {
			return err
		}
		created = e
		return nil
	})
	return created, err
}

func (u *journalUsecase) GetJournalEntry(ctx context.Context, tenantID, journalEntryID string) (*journal.JournalEntry, error) {
	return u.repo.GetByID(ctx, tenantID, journalEntryID)
}

func (u *journalUsecase) ListJournalEntries(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*journal.JournalEntry, error) {
	return u.repo.List(ctx, tenantID, ledgerPeriod, limit, offset)
}

func (u *journalUsecase) ListForReconciliation(ctx context.Context, tenantID string, from, to time.Time, limit int) ([]*journal.JournalEntry, error) {
	if !to.After(from) {
		return nil, errors.New("reconciliation window must have to after from")
	}
	return u.repo.ListPostedBetween(ctx, tenantID, from, to, limit)
}

func (u *journalUsecase) PostReversal(ctx context.Context, tenantID, journalEntryID, correlationID, causationID, createdBy string) (*journal.JournalEntry, error) {
	original, err := u.repo.GetByID(ctx, tenantID, journalEntryID)
	if err != nil {
		return nil, err
	}
	if original == nil {
		return nil, errors.New("journal entry not found")
	}
	if original.EntryType == journal.EntryTypeReversal {
		return nil, errors.New("cannot reverse a reversal entry")
	}

	var created *journal.JournalEntry
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rev, event, err := journal.PostReversal(original, "", correlationID, causationID, createdBy)
		if err != nil {
			return err
		}
		// A closed month stays as it was: its correction belongs to this one.
		err = u.openPeriod(ctx, rev.TenantID, rev.LedgerPeriod)
		if errors.Is(err, journal.ErrPeriodClosed) || errors.Is(err, journal.ErrPeriodInvalid) {
			rev.LedgerPeriod = journal.PeriodOf(rev.PostedAt)
			event.LedgerPeriod = rev.LedgerPeriod
			err = u.openPeriod(ctx, rev.TenantID, rev.LedgerPeriod)
		}
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, rev); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "JournalEntry",
			AggregateID:   rev.JournalEntryID,
			EventType:     "JournalPosted",
			PayloadJSON:   string(payload),
			Status:        "PENDING",
			TenantID:      rev.TenantID,
			BrandID:       rev.BrandID,
		}); err != nil {
			return err
		}
		created = rev
		return nil
	})
	return created, err
}

func (u *journalUsecase) GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*journal.LedgerLine, error) {
	return u.repo.GetLedgerLines(ctx, tenantID, accountCode, ledgerPeriod, limit, offset)
}
