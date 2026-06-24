package mapper

import (
	"zoikonex/finance-fabric-ledger/internal/delivery/http/dto"
	"zoikonex/finance-fabric-ledger/internal/domain/journal"
)

func MapToLedgerLineResponse(l *journal.LedgerLine) dto.LedgerLineResponse {
	if l == nil {
		return dto.LedgerLineResponse{}
	}
	return dto.LedgerLineResponse{
		ID:               l.LedgerLineID,
		JournalEntryID:   l.JournalEntryID,
		AccountCode:      l.AccountCode,
		AccountName:      l.AccountName,
		DebitCredit:      l.DebitCredit,
		AmountMinorUnits: l.AmountMinorUnits,
		CurrencyCode:     l.CurrencyCode,
		TaxCategory:      l.TaxCategory,
		Description:      l.Description,
		PostedAt:         l.PostedAt,
	}
}

func MapToJournalEntryResponse(e *journal.JournalEntry) *dto.JournalEntryResponse {
	if e == nil {
		return nil
	}
	lines := make([]dto.LedgerLineResponse, len(e.Lines))
	for i, l := range e.Lines {
		lines[i] = MapToLedgerLineResponse(l)
	}
	return &dto.JournalEntryResponse{
		ID:                    e.JournalEntryID,
		EntryType:             e.EntryType,
		SourceAggregateType:   e.SourceAggregateType,
		SourceAggregateID:     e.SourceAggregateID,
		TotalDebitMinorUnits:  e.TotalDebitMinorUnits,
		TotalCreditMinorUnits: e.TotalCreditMinorUnits,
		CurrencyCode:          e.CurrencyCode,
		Description:           e.Description,
		ReversalOfEntryID:     e.ReversalOfEntryID,
		LedgerPeriod:          e.LedgerPeriod,
		PostedAt:              e.PostedAt,
		Lines:                 lines,
	}
}

func MapToJournalList(entries []*journal.JournalEntry) []*dto.JournalEntryResponse {
	res := make([]*dto.JournalEntryResponse, len(entries))
	for i := range entries {
		res[i] = MapToJournalEntryResponse(entries[i])
	}
	return res
}

func MapToLedgerSummary(accountCode, period string, lines []*journal.LedgerLine) *dto.LedgerSummaryResponse {
	var totalDebit, totalCredit int64
	items := make([]dto.LedgerLineResponse, len(lines))
	for i, l := range lines {
		if l.DebitCredit == "D" {
			totalDebit += l.AmountMinorUnits
		} else {
			totalCredit += l.AmountMinorUnits
		}
		items[i] = MapToLedgerLineResponse(l)
	}

	return &dto.LedgerSummaryResponse{
		AccountCode:            accountCode,
		LedgerPeriod:           period,
		TotalDebitMinorUnits:   totalDebit,
		TotalCreditMinorUnits:  totalCredit,
		NetMinorUnits:          totalDebit - totalCredit,
		Lines:                  items,
		Count:                  len(items),
	}
}
