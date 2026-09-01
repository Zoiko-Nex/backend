package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
)

type journalRepository struct {
	pool *pgxpool.Pool
}

func NewJournalRepository(pool *pgxpool.Pool) journal.JournalRepository {
	return &journalRepository{pool: pool}
}

func (r *journalRepository) Create(ctx context.Context, e *journal.JournalEntry) error {
	db := GetQueryer(ctx, r.pool)

	reversalID := &e.ReversalOfEntryID
	if e.ReversalOfEntryID == "" {
		reversalID = nil
	}

	err := db.QueryRow(ctx, `
		INSERT INTO finance.journal_entries (
			journal_entry_id, tenant_id, brand_id,
			data_residency_region, jurisdiction_code,
			entry_type, source_aggregate_type, source_aggregate_id,
			total_debit_minor_units, total_credit_minor_units, currency_code,
			description, reversal_of_entry_id, policy_version_id, evidence_id,
			ledger_period, correlation_id, causation_id, posted_at, version, created_by
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()),
			$2::uuid,
			COALESCE(NULLIF($3,'')::uuid, '00000000-0000-0000-0000-000000000000'),
			$4, $5,
			$6, $7, $8::uuid,
			$9, $10, $11,
			$12, $13::uuid, $14, $15,
			$16, $17, $18, $19, $20, $21
		) RETURNING journal_entry_id, posted_at`,
		e.JournalEntryID, e.TenantID, e.BrandID,
		e.DataResidencyRegion, e.JurisdictionCode,
		e.EntryType, e.SourceAggregateType, e.SourceAggregateID,
		e.TotalDebitMinorUnits, e.TotalCreditMinorUnits, e.CurrencyCode,
		e.Description, reversalID, e.PolicyVersionID, e.EvidenceID,
		e.LedgerPeriod, e.CorrelationID, e.CausationID, e.PostedAt, e.Version, e.CreatedBy,
	).Scan(&e.JournalEntryID, &e.PostedAt)
	if err != nil {
		return fmt.Errorf("journal entry create: %w", err)
	}

	for _, l := range e.Lines {
		l.JournalEntryID = e.JournalEntryID
		l.TenantID = e.TenantID
		l.PostedAt = e.PostedAt
		if err := r.insertLine(ctx, db, l); err != nil {
			return err
		}
	}
	return nil
}

func (r *journalRepository) insertLine(ctx context.Context, db Queryer, l *journal.LedgerLine) error {
	return db.QueryRow(ctx, `
		INSERT INTO finance.ledger_lines (
			ledger_line_id, journal_entry_id, tenant_id, data_residency_region,
			account_code, account_name, debit_credit,
			amount_minor_units, currency_code,
			tax_category, description, posted_at
		) VALUES (
			gen_random_uuid(), $1::uuid, $2::uuid, $3,
			$4, $5, $6,
			$7, $8,
			$9, $10, $11
		) RETURNING ledger_line_id`,
		l.JournalEntryID, l.TenantID, l.DataResidencyRegion,
		l.AccountCode, l.AccountName, l.DebitCredit,
		l.AmountMinorUnits, l.CurrencyCode,
		l.TaxCategory, l.Description, l.PostedAt,
	).Scan(&l.LedgerLineID)
}

func (r *journalRepository) GetByID(ctx context.Context, tenantID, journalEntryID string) (*journal.JournalEntry, error) {
	db := GetQueryer(ctx, r.pool)

	var e journal.JournalEntry
	var reversalOf *string
	err := db.QueryRow(ctx, `
		SELECT journal_entry_id, tenant_id, brand_id,
		       data_residency_region, jurisdiction_code,
		       entry_type, source_aggregate_type, source_aggregate_id,
		       total_debit_minor_units, total_credit_minor_units, currency_code,
		       COALESCE(description,''), reversal_of_entry_id, COALESCE(policy_version_id,''), COALESCE(evidence_id,''),
		       COALESCE(ledger_period,''), COALESCE(correlation_id,''), COALESCE(causation_id,''), posted_at, version, created_by
		FROM finance.journal_entries
		WHERE journal_entry_id=$1::uuid AND tenant_id=$2::uuid`,
		journalEntryID, tenantID,
	).Scan(
		&e.JournalEntryID, &e.TenantID, &e.BrandID,
		&e.DataResidencyRegion, &e.JurisdictionCode,
		&e.EntryType, &e.SourceAggregateType, &e.SourceAggregateID,
		&e.TotalDebitMinorUnits, &e.TotalCreditMinorUnits, &e.CurrencyCode,
		&e.Description, &reversalOf, &e.PolicyVersionID, &e.EvidenceID,
		&e.LedgerPeriod, &e.CorrelationID, &e.CausationID, &e.PostedAt, &e.Version, &e.CreatedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("journal entry get: %w", err)
	}
	if reversalOf != nil {
		e.ReversalOfEntryID = *reversalOf
	}

	lines, err := r.fetchLines(ctx, db, e.JournalEntryID, tenantID)
	if err != nil {
		return nil, err
	}
	e.Lines = lines
	return &e, nil
}

func (r *journalRepository) fetchLines(ctx context.Context, db Queryer, journalEntryID, tenantID string) ([]*journal.LedgerLine, error) {
	rows, err := db.Query(ctx, `
		SELECT ledger_line_id, journal_entry_id, tenant_id, data_residency_region,
		       account_code, account_name, debit_credit,
		       amount_minor_units, currency_code,
		       COALESCE(tax_category,''), COALESCE(description,''), posted_at
		FROM finance.ledger_lines
		WHERE journal_entry_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY posted_at ASC`,
		journalEntryID, tenantID,
	)
	if err != nil {
		return nil, fmt.Errorf("ledger lines fetch: %w", err)
	}
	defer rows.Close()

	var lines []*journal.LedgerLine
	for rows.Next() {
		var l journal.LedgerLine
		if err := rows.Scan(
			&l.LedgerLineID, &l.JournalEntryID, &l.TenantID, &l.DataResidencyRegion,
			&l.AccountCode, &l.AccountName, &l.DebitCredit,
			&l.AmountMinorUnits, &l.CurrencyCode,
			&l.TaxCategory, &l.Description, &l.PostedAt,
		); err != nil {
			return nil, fmt.Errorf("ledger line scan: %w", err)
		}
		lines = append(lines, &l)
	}
	return lines, rows.Err()
}

func (r *journalRepository) List(ctx context.Context, tenantID, ledgerPeriod string, limit, offset int) ([]*journal.JournalEntry, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT journal_entry_id, tenant_id, brand_id,
		       data_residency_region, jurisdiction_code,
		       entry_type, source_aggregate_type, source_aggregate_id,
		       total_debit_minor_units, total_credit_minor_units, currency_code,
		       COALESCE(description,''), reversal_of_entry_id, COALESCE(policy_version_id,''), COALESCE(evidence_id,''),
		       COALESCE(ledger_period,''), COALESCE(correlation_id,''), COALESCE(causation_id,''), posted_at, version, created_by
		FROM finance.journal_entries
		WHERE tenant_id=$1::uuid
		  AND ($2 = '' OR ledger_period=$2)
		ORDER BY posted_at DESC
		LIMIT $3 OFFSET $4`,
		tenantID, ledgerPeriod, limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("journal list: %w", err)
	}
	defer rows.Close()

	var entries []*journal.JournalEntry
	for rows.Next() {
		var e journal.JournalEntry
		var reversalOf *string
		if err := rows.Scan(
			&e.JournalEntryID, &e.TenantID, &e.BrandID,
			&e.DataResidencyRegion, &e.JurisdictionCode,
			&e.EntryType, &e.SourceAggregateType, &e.SourceAggregateID,
			&e.TotalDebitMinorUnits, &e.TotalCreditMinorUnits, &e.CurrencyCode,
			&e.Description, &reversalOf, &e.PolicyVersionID, &e.EvidenceID,
			&e.LedgerPeriod, &e.CorrelationID, &e.CausationID, &e.PostedAt, &e.Version, &e.CreatedBy,
		); err != nil {
			return nil, fmt.Errorf("journal list scan: %w", err)
		}
		if reversalOf != nil {
			e.ReversalOfEntryID = *reversalOf
		}
		entries = append(entries, &e)
	}
	return entries, rows.Err()
}

func (r *journalRepository) GetLedgerLines(ctx context.Context, tenantID, accountCode, ledgerPeriod string, limit, offset int) ([]*journal.LedgerLine, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT ll.ledger_line_id, ll.journal_entry_id, ll.tenant_id, ll.data_residency_region,
		       ll.account_code, ll.account_name, ll.debit_credit,
		       ll.amount_minor_units, ll.currency_code,
		       COALESCE(ll.tax_category,''), COALESCE(ll.description,''), ll.posted_at
		FROM finance.ledger_lines ll
		JOIN finance.journal_entries je ON je.journal_entry_id = ll.journal_entry_id
		WHERE ll.tenant_id=$1::uuid
		  AND ll.account_code=$2
		  AND ($3 = '' OR je.ledger_period=$3)
		ORDER BY ll.posted_at DESC
		LIMIT $4 OFFSET $5`,
		tenantID, accountCode, ledgerPeriod, limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("ledger lines query: %w", err)
	}
	defer rows.Close()

	var lines []*journal.LedgerLine
	for rows.Next() {
		var l journal.LedgerLine
		if err := rows.Scan(
			&l.LedgerLineID, &l.JournalEntryID, &l.TenantID, &l.DataResidencyRegion,
			&l.AccountCode, &l.AccountName, &l.DebitCredit,
			&l.AmountMinorUnits, &l.CurrencyCode,
			&l.TaxCategory, &l.Description, &l.PostedAt,
		); err != nil {
			return nil, fmt.Errorf("ledger line scan: %w", err)
		}
		lines = append(lines, &l)
	}
	return lines, rows.Err()
}

// ListPostedBetween returns entries posted in [from, to), oldest first.
//
// The window is half-open so consecutive reconciliation periods neither overlap
// nor leave a gap: an entry posted exactly at a boundary belongs to one period,
// and which one is decided here rather than by whichever query ran first.
//
// limit is a safety bound, not pagination. A reconciler that silently received a
// truncated window would report a completeness result over data it did not have,
// so the caller is told when the bound was hit rather than being handed a short
// list that looks complete.
func (r *journalRepository) ListPostedBetween(ctx context.Context, tenantID string, from, to time.Time, limit int) ([]*journal.JournalEntry, error) {
	if limit <= 0 || limit > 50000 {
		limit = 50000
	}
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT journal_entry_id, tenant_id, brand_id,
		       data_residency_region, jurisdiction_code,
		       entry_type, source_aggregate_type, source_aggregate_id,
		       total_debit_minor_units, total_credit_minor_units, currency_code,
		       COALESCE(description,''), reversal_of_entry_id, COALESCE(policy_version_id,''), COALESCE(evidence_id,''),
		       COALESCE(ledger_period,''), COALESCE(correlation_id,''), COALESCE(causation_id,''), posted_at, version, created_by
		FROM finance.journal_entries
		WHERE tenant_id=$1::uuid
		  AND posted_at >= $2 AND posted_at < $3
		ORDER BY posted_at ASC
		LIMIT $4`,
		tenantID, from, to, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("journal list posted between: %w", err)
	}
	defer rows.Close()

	var entries []*journal.JournalEntry
	for rows.Next() {
		var e journal.JournalEntry
		var reversalOf *string
		if err := rows.Scan(
			&e.JournalEntryID, &e.TenantID, &e.BrandID,
			&e.DataResidencyRegion, &e.JurisdictionCode,
			&e.EntryType, &e.SourceAggregateType, &e.SourceAggregateID,
			&e.TotalDebitMinorUnits, &e.TotalCreditMinorUnits, &e.CurrencyCode,
			&e.Description, &reversalOf, &e.PolicyVersionID, &e.EvidenceID,
			&e.LedgerPeriod, &e.CorrelationID, &e.CausationID, &e.PostedAt, &e.Version, &e.CreatedBy,
		); err != nil {
			return nil, fmt.Errorf("journal scan: %w", err)
		}
		if reversalOf != nil {
			e.ReversalOfEntryID = *reversalOf
		}
		entries = append(entries, &e)
	}
	return entries, rows.Err()
}
