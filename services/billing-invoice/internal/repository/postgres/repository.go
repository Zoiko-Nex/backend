package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

type InvoiceLineItem struct {
	LineItemID            string
	InvoiceID             string
	TenantID              string
	DataResidencyRegion   string
	RatedChargeID         string
	ProductID             string
	CatalogVersionID      string
	LineDescription       string
	UsageType             string
	Quantity              float64
	QuantityUnit          string
	UnitAmountMinorUnits  int64
	LineAmountMinorUnits  int64
	TaxAmountMinorUnits   int64
	TotalAmountMinorUnits int64
	CurrencyCode          string
	TaxCategory           string
	TaxDecisionID         string
	TaxBreakdown          []billing.TaxPart // nil when not known
	SortOrder             int
	CreatedAt             time.Time

	// Recurring billing: PLAN and DISCOUNT lines name the subscription and the
	// service period. Empty LineKind is an ordinary CHARGE.
	LineKind       string
	SubscriptionID string
	PeriodStart    *time.Time
	PeriodEnd      *time.Time
}

type InvoiceRepository interface {
	CreateInvoice(ctx context.Context, inv *billing.Invoice) error
	UpdateInvoice(ctx context.Context, inv *billing.Invoice) error
	// SetInvoiceStatus persists a status transition and its cancel/evidence
	// metadata ONLY. It never writes monetary columns, so an issued invoice's
	// amounts are structurally immutable on the cancel path (P1-6).
	SetInvoiceStatus(ctx context.Context, inv *billing.Invoice) error
	GetInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error)
	ListInvoices(ctx context.Context, tenantID, accountID, number string, limit, offset int) ([]*billing.Invoice, error)

	CreateInvoiceLineItem(ctx context.Context, item *InvoiceLineItem) error
	GetInvoiceLineItems(ctx context.Context, invoiceID string) ([]*InvoiceLineItem, error)

	CreateBillCycle(ctx context.Context, c *billing.BillCycle) error
	UpdateBillCycle(ctx context.Context, c *billing.BillCycle) error
	GetBillCycle(ctx context.Context, tenantID, billCycleID string) (*billing.BillCycle, error)
	ListBillCycles(ctx context.Context, tenantID, accountID string, limit, offset int) ([]*billing.BillCycle, error)

	CreateCreditNote(ctx context.Context, n *billing.CreditNote) error
	ListCreditNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.CreditNote, error)
	CreateDebitNote(ctx context.Context, n *billing.DebitNote) error
	ListDebitNotesByInvoice(ctx context.Context, tenantID, invoiceID string) ([]*billing.DebitNote, error)

	CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error
	GetPending(ctx context.Context, limit int) ([]OutboxMessage, error)
	MarkProcessed(ctx context.Context, id string) error
}

// OutboxMessage is a pending billing.outbox row to be relayed to Kafka.
type OutboxMessage struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   []byte
}

type invoiceRepository struct {
	pool *pgxpool.Pool
}

func NewInvoiceRepository(pool *pgxpool.Pool) InvoiceRepository {
	return &invoiceRepository{pool: pool}
}

func (r *invoiceRepository) CreateInvoice(ctx context.Context, inv *billing.Invoice) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.invoices (
			invoice_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			bill_cycle_id, account_id, customer_id, invoice_number, status,
			subtotal_minor_units, tax_amount_minor_units, total_minor_units, currency_code, rounding_policy_id,
			fx_rate_id, fx_rate_source, fx_rate_timestamp, fx_base_currency, fx_target_currency, fx_rate_value,
			invoice_language_code, invoice_locale_code, template_version_id, legal_text_version_id,
			tax_decision_id, issue_date, due_date, issued_at,
			immutable_after_status, policy_version_id, workflow_id, approval_id, ledger_entry_id, evidence_id,
			correlation_id, causation_id, trace_id, version, created_by, updated_by, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, NOW(), NOW()
		)
	`,
		inv.InvoiceID, inv.TenantID, inv.BrandID, inv.DataResidencyRegion, inv.JurisdictionCode,
		nullUUID(inv.BillCycleID), inv.AccountID, inv.CustomerID, inv.InvoiceNumber, inv.Status,
		inv.SubtotalMinorUnits, inv.TaxAmountMinorUnits, inv.TotalMinorUnits, inv.CurrencyCode, inv.RoundingPolicyID,
		nullString(inv.FXRateID), nullString(inv.FXRateSource), inv.FXRateTimestamp, nullString(inv.FXBaseCurrency), nullString(inv.FXTargetCurrency), nullString(inv.FXRateValue),
		inv.InvoiceLanguageCode, inv.InvoiceLocaleCode, nullString(inv.TemplateVersionID), nullString(inv.LegalTextVersionID),
		nullString(inv.TaxDecisionID), inv.IssueDate, inv.DueDate, inv.IssuedAt,
		inv.ImmutableAfterStatus, inv.PolicyVersionID, inv.WorkflowID, nullString(inv.ApprovalID), nullString(inv.LedgerEntryID), inv.EvidenceID,
		inv.CorrelationID, inv.CausationID, inv.TraceID, inv.Version, inv.CreatedBy, inv.UpdatedBy,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateInvoice: %w", err)
	}
	inv.LoadedVersion = inv.Version
	return nil
}

func (r *invoiceRepository) UpdateInvoice(ctx context.Context, inv *billing.Invoice) error {
	queryer := GetQueryer(ctx, r.pool)
	res, err := queryer.Exec(ctx, `
		UPDATE billing.invoices
		SET
			status = $3,
			subtotal_minor_units = $4,
			tax_amount_minor_units = $5,
			total_minor_units = $6,
			tax_decision_id = $7,
			approval_id = $8,
			ledger_entry_id = $9,
			evidence_id = $10,
			causation_id = $11,
			issued_at = $12,
			submitted_by = $14,
			submitted_at = $15,
			approved_by = $16,
			approved_at = $17,
			version = version + 1,
			updated_at = NOW()
		WHERE tenant_id = $1 AND invoice_id = $2 AND version = $13
	`,
		inv.TenantID, inv.InvoiceID, inv.Status,
		inv.SubtotalMinorUnits, inv.TaxAmountMinorUnits, inv.TotalMinorUnits,
		nullString(inv.TaxDecisionID), nullString(inv.ApprovalID), nullString(inv.LedgerEntryID), inv.EvidenceID,
		inv.CausationID, inv.IssuedAt, inv.LoadedVersion,
		nullString(inv.SubmittedBy), inv.SubmittedAt, nullString(inv.ApprovedBy), inv.ApprovedAt,
	)
	if err != nil {
		return fmt.Errorf("postgres.UpdateInvoice: %w", err)
	}
	if res.RowsAffected() == 0 {
		return billing.ErrVersionConflict
	}
	// Reflect the persisted version (DB did version = version + 1 on the
	// matched row) so the response and any reuse of this aggregate are correct.
	inv.Version = inv.LoadedVersion + 1
	inv.LoadedVersion = inv.Version
	return nil
}

// SetInvoiceStatus updates only the status and its accompanying metadata
// (evidence, causation, updated_by, issued_at). Monetary columns
// (subtotal/tax/total) are deliberately excluded from the SET list so that no
// status transition — cancellation in particular — can alter a persisted
// amount. This makes issued-invoice immutability structural rather than a
// convention enforced by the caller.
func (r *invoiceRepository) SetInvoiceStatus(ctx context.Context, inv *billing.Invoice) error {
	queryer := GetQueryer(ctx, r.pool)
	res, err := queryer.Exec(ctx, `
		UPDATE billing.invoices
		SET
			status = $3,
			evidence_id = $4,
			causation_id = $5,
			updated_by = $6,
			version = version + 1,
			updated_at = NOW()
		WHERE tenant_id = $1 AND invoice_id = $2 AND version = $7
	`,
		inv.TenantID, inv.InvoiceID, inv.Status,
		inv.EvidenceID, inv.CausationID, inv.UpdatedBy, inv.LoadedVersion,
	)
	if err != nil {
		return fmt.Errorf("postgres.SetInvoiceStatus: %w", err)
	}
	if res.RowsAffected() == 0 {
		return billing.ErrVersionConflict
	}
	inv.Version = inv.LoadedVersion + 1
	inv.LoadedVersion = inv.Version
	return nil
}

const invoiceSelectColumns = `
	invoice_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
	bill_cycle_id, account_id, customer_id, invoice_number, status,
	subtotal_minor_units, tax_amount_minor_units, total_minor_units, currency_code, rounding_policy_id,
	fx_rate_id, fx_rate_source, fx_rate_timestamp, fx_base_currency, fx_target_currency, fx_rate_value,
	invoice_language_code, invoice_locale_code, template_version_id, legal_text_version_id,
	tax_decision_id, issue_date, due_date, issued_at,
	immutable_after_status, policy_version_id, workflow_id, approval_id, ledger_entry_id, evidence_id,
	correlation_id, causation_id, trace_id, version, created_by, updated_by, created_at, updated_at,
	submitted_by, submitted_at, approved_by, approved_at, payment_status, closed_at`

// rowScanner is satisfied by both pgx.Row and pgx.Rows, letting GetInvoice and
// ListInvoices share one column-mapping routine.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanInvoice(row rowScanner) (*billing.Invoice, error) {
	var inv billing.Invoice
	var bCycleID, fxRateID, fxRateSource, fxBase, fxTarget, fxValue sql.NullString
	var tVersion, lVersion, taxDecID sql.NullString
	var fxRateTimestamp *time.Time
	var submittedBy, approvedBy sql.NullString
	// Nullable VARCHARs. 000004 sets placeholder approval/ledger ids to NULL, and
	// pgx refuses to scan NULL into a plain string.
	var policyVersionID, workflowID, approvalID, ledgerEntryID, evidenceID sql.NullString

	err := row.Scan(
		&inv.InvoiceID, &inv.TenantID, &inv.BrandID, &inv.DataResidencyRegion, &inv.JurisdictionCode,
		&bCycleID, &inv.AccountID, &inv.CustomerID, &inv.InvoiceNumber, &inv.Status,
		&inv.SubtotalMinorUnits, &inv.TaxAmountMinorUnits, &inv.TotalMinorUnits, &inv.CurrencyCode, &inv.RoundingPolicyID,
		&fxRateID, &fxRateSource, &fxRateTimestamp, &fxBase, &fxTarget, &fxValue,
		&inv.InvoiceLanguageCode, &inv.InvoiceLocaleCode, &tVersion, &lVersion,
		&taxDecID, &inv.IssueDate, &inv.DueDate, &inv.IssuedAt,
		&inv.ImmutableAfterStatus, &policyVersionID, &workflowID, &approvalID, &ledgerEntryID, &evidenceID,
		&inv.CorrelationID, &inv.CausationID, &inv.TraceID, &inv.Version, &inv.CreatedBy, &inv.UpdatedBy, &inv.CreatedAt, &inv.UpdatedAt,
		&submittedBy, &inv.SubmittedAt, &approvedBy, &inv.ApprovedAt, &inv.PaymentStatus, &inv.ClosedAt,
	)
	if err != nil {
		return nil, err
	}

	inv.BillCycleID = bCycleID.String
	inv.FXRateID = fxRateID.String
	inv.FXRateSource = fxRateSource.String
	inv.FXRateTimestamp = fxRateTimestamp
	inv.FXBaseCurrency = fxBase.String
	inv.FXTargetCurrency = fxTarget.String
	inv.FXRateValue = fxValue.String
	inv.TemplateVersionID = tVersion.String
	inv.LegalTextVersionID = lVersion.String
	inv.TaxDecisionID = taxDecID.String
	inv.SubmittedBy = submittedBy.String
	inv.PolicyVersionID = policyVersionID.String
	inv.WorkflowID = workflowID.String
	inv.ApprovalID = approvalID.String
	inv.LedgerEntryID = ledgerEntryID.String
	inv.EvidenceID = evidenceID.String
	inv.ApprovedBy = approvedBy.String
	// Capture the optimistic-lock baseline before any in-memory mutation.
	inv.LoadedVersion = inv.Version
	return &inv, nil
}

func (r *invoiceRepository) GetInvoice(ctx context.Context, tenantID, invoiceID string) (*billing.Invoice, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `SELECT `+invoiceSelectColumns+`
		FROM billing.invoices
		WHERE tenant_id = $1 AND invoice_id = $2
	`, tenantID, invoiceID)

	inv, err := scanInvoice(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.GetInvoice: %w", err)
	}
	return inv, nil
}

func (r *invoiceRepository) ListInvoices(ctx context.Context, tenantID, accountID, number string, limit, offset int) ([]*billing.Invoice, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `SELECT `+invoiceSelectColumns+`
		FROM billing.invoices
		WHERE tenant_id = $1 AND ($2 = '' OR account_id = NULLIF($2, '')::uuid) AND ($3 = '' OR invoice_number = $3)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5
	`, tenantID, accountID, number, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("postgres.ListInvoices: %w", err)
	}
	defer rows.Close()

	var invoices []*billing.Invoice
	for rows.Next() {
		inv, err := scanInvoice(rows)
		if err != nil {
			return nil, fmt.Errorf("postgres.ListInvoices scan: %w", err)
		}
		invoices = append(invoices, inv)
	}
	return invoices, rows.Err()
}

func (r *invoiceRepository) CreateInvoiceLineItem(ctx context.Context, item *InvoiceLineItem) error {
	queryer := GetQueryer(ctx, r.pool)
	var breakdown []byte
	if len(item.TaxBreakdown) > 0 {
		var err error
		if breakdown, err = json.Marshal(item.TaxBreakdown); err != nil {
			return fmt.Errorf("postgres.CreateInvoiceLineItem: %w", err)
		}
	}
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.invoice_line_items (
			line_item_id, invoice_id, tenant_id, data_residency_region,
			rated_charge_id, product_id, catalog_version_id, line_description,
			usage_type, quantity, quantity_unit,
			unit_amount_minor_units, line_amount_minor_units, tax_amount_minor_units, total_amount_minor_units,
			currency_code, tax_category, tax_decision_id, sort_order,
			line_kind, subscription_id, period_start, period_end, tax_breakdown, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19,
			COALESCE(NULLIF($20, ''), 'CHARGE'), $21, $22, $23, $24, NOW()
		)
	`,
		item.LineItemID, item.InvoiceID, item.TenantID, item.DataResidencyRegion,
		nullUUID(item.RatedChargeID), nullUUID(item.ProductID), item.CatalogVersionID, item.LineDescription,
		nullString(item.UsageType), item.Quantity, item.QuantityUnit,
		item.UnitAmountMinorUnits, item.LineAmountMinorUnits, item.TaxAmountMinorUnits, item.TotalAmountMinorUnits,
		item.CurrencyCode, nullString(item.TaxCategory), nullString(item.TaxDecisionID), item.SortOrder,
		item.LineKind, nullUUID(item.SubscriptionID), item.PeriodStart, item.PeriodEnd, breakdown,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateInvoiceLineItem: %w", err)
	}
	return nil
}

func (r *invoiceRepository) GetInvoiceLineItems(ctx context.Context, invoiceID string) ([]*InvoiceLineItem, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `
		SELECT
			line_item_id, invoice_id, tenant_id, data_residency_region,
			rated_charge_id, product_id, catalog_version_id, line_description,
			usage_type, quantity, quantity_unit,
			unit_amount_minor_units, line_amount_minor_units, tax_amount_minor_units, total_amount_minor_units,
			currency_code, tax_category, tax_decision_id, sort_order, created_at,
			line_kind, subscription_id, period_start, period_end, tax_breakdown
		FROM billing.invoice_line_items
		WHERE invoice_id = $1
		ORDER BY sort_order ASC
	`, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("postgres.GetInvoiceLineItems: %w", err)
	}
	defer rows.Close()

	var items []*InvoiceLineItem
	for rows.Next() {
		var item InvoiceLineItem
		var breakdown []byte
		var rcID, pID, uType, tCat, tDecID, subID sql.NullString
		err := rows.Scan(
			&item.LineItemID, &item.InvoiceID, &item.TenantID, &item.DataResidencyRegion,
			&rcID, &pID, &item.CatalogVersionID, &item.LineDescription,
			&uType, &item.Quantity, &item.QuantityUnit,
			&item.UnitAmountMinorUnits, &item.LineAmountMinorUnits, &item.TaxAmountMinorUnits, &item.TotalAmountMinorUnits,
			&item.CurrencyCode, &tCat, &tDecID, &item.SortOrder, &item.CreatedAt,
			&item.LineKind, &subID, &item.PeriodStart, &item.PeriodEnd, &breakdown,
		)
		if err != nil {
			return nil, fmt.Errorf("postgres.scanLineItem: %w", err)
		}
		if len(breakdown) > 0 {
			if err := json.Unmarshal(breakdown, &item.TaxBreakdown); err != nil {
				return nil, fmt.Errorf("postgres.scanLineItem: %w", err)
			}
		}
		item.RatedChargeID = rcID.String
		item.SubscriptionID = subID.String
		item.ProductID = pID.String
		item.UsageType = uType.String
		item.TaxCategory = tCat.String
		item.TaxDecisionID = tDecID.String
		items = append(items, &item)
	}
	return items, nil
}

func (r *invoiceRepository) CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO billing.outbox (
			aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id, created_at
		) VALUES (
			$1, $2, $3, $4, 'PENDING', $5, NULLIF($6, '')::uuid, NOW()
		)
	`,
		aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateOutbox: %w", err)
	}
	return nil
}

func (r *invoiceRepository) GetPending(ctx context.Context, limit int) ([]OutboxMessage, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, aggregate_type, aggregate_id, event_type, payload_json
		FROM billing.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres.GetPending: %w", err)
	}
	defer rows.Close()

	var msgs []OutboxMessage
	for rows.Next() {
		var m OutboxMessage
		if err := rows.Scan(&m.ID, &m.AggregateType, &m.AggregateID, &m.EventType, &m.PayloadJSON); err != nil {
			return nil, fmt.Errorf("postgres.GetPending scan: %w", err)
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (r *invoiceRepository) MarkProcessed(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE billing.outbox SET status = 'PROCESSED', processed_at = NOW() WHERE id = $1::uuid AND status = 'PENDING'`,
		id,
	)
	if err != nil {
		return fmt.Errorf("postgres.MarkProcessed: %w", err)
	}
	return nil
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}
