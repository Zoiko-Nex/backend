package postgres

import (
	"context"
	"encoding/json"
	"errors"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const feeRuleColumns = `fee_rule_id, tenant_id, brand_id, fee_type, rule_version, kind, effective_from::text, terms, status, created_by,
	published_by, published_at, COALESCE(retired_on::text, ''), status_by, status_reason, created_at`

func scanFeeRule(row rowScanner) (dom.FeeRule, error) {
	var f dom.FeeRule
	var terms []byte
	if err := row.Scan(&f.ID, &f.TenantID, &f.BrandID, &f.Type, &f.Version, &f.Kind, &f.EffectiveFrom, &terms, &f.Status, &f.CreatedBy,
		&f.PublishedBy, &f.PublishedAt, &f.RetiredOn, &f.StatusBy, &f.StatusReason, &f.CreatedAt); err != nil {
		return f, err
	}
	return f, json.Unmarshal(terms, &f.FeeTerms)
}

func (r *recurringRepository) AddFeeRule(ctx context.Context, f *dom.FeeRule) error {
	terms, err := json.Marshal(f.FeeTerms)
	if err != nil {
		return err
	}
	err = r.q(ctx).QueryRow(ctx, `INSERT INTO billing.fee_rules (tenant_id, brand_id, fee_type, rule_version, kind, effective_from, terms, created_by)
		VALUES ($1, $2, $3::text, (SELECT COALESCE(MAX(rule_version), 0) + 1 FROM billing.fee_rules
			WHERE tenant_id = $1 AND brand_id = $2 AND fee_type = $3::text), $4, $5::text::date, $6, $7)
		RETURNING fee_rule_id, rule_version, status, created_at`,
		f.TenantID, f.BrandID, f.Type, f.Kind, f.EffectiveFrom, terms, f.CreatedBy).Scan(&f.ID, &f.Version, &f.Status, &f.CreatedAt)
	if isUnique(err) {
		return dom.ErrVersionConflict
	}
	return err
}

func (r *recurringRepository) FeeRules(ctx context.Context, tenantID, brandID string) ([]dom.FeeRule, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+feeRuleColumns+` FROM billing.fee_rules
		WHERE tenant_id = $1 AND brand_id = $2 ORDER BY fee_type, rule_version DESC`, tenantID, brandID)
	return collect(rows, err, scanFeeRule)
}

func (r *recurringRepository) LockFeeRule(ctx context.Context, tenantID, id string) (*dom.FeeRule, error) {
	f, err := scanFeeRule(r.q(ctx).QueryRow(ctx, `SELECT `+feeRuleColumns+` FROM billing.fee_rules
		WHERE tenant_id = $1 AND fee_rule_id = $2 FOR UPDATE`, tenantID, id))
	return &f, found(err)
}

func (r *recurringRepository) SetFeeRuleStatus(ctx context.Context, f *dom.FeeRule, from string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.fee_rules SET status = $3, published_by = $4, published_at = $5,
			retired_on = NULLIF($6, '')::date, status_by = $7, status_reason = $8, updated_at = NOW()
		WHERE tenant_id = $1 AND fee_rule_id = $2 AND status = $9`,
		f.TenantID, f.ID, f.Status, f.PublishedBy, f.PublishedAt, f.RetiredOn, f.StatusBy, f.StatusReason, from)
	return one(tag, err, dom.ErrConflict)
}

const feeColumns = `c.fee_charge_id, c.tenant_id, c.brand_id, c.data_residency_region, c.account_id, c.customer_id, c.subscription_id,
	c.fee_rule_id, c.fee_type, c.event_reference, c.occurred_at, COALESCE(c.late_invoice_id::text, ''), c.jurisdiction_code, c.label,
	c.tax_category, c.refundable, c.base_minor_units, c.amount_minor_units, c.tax_minor_units, c.currency_code, c.status,
	COALESCE(c.invoice_id::text, ''), c.evidence_id, c.waived_by, c.waived_reason, c.created_at`

func scanFee(row rowScanner) (dom.FeeCharge, error) {
	var c dom.FeeCharge
	return c, row.Scan(&c.ID, &c.TenantID, &c.BrandID, &c.Region, &c.AccountID, &c.CustomerID, &c.SubscriptionID, &c.RuleID, &c.Type,
		&c.EventReference, &c.OccurredAt, &c.LateInvoiceID, &c.Jurisdiction, &c.Label, &c.TaxCategory, &c.Refundable, &c.Base, &c.Amount,
		&c.Tax, &c.CurrencyCode, &c.Status, &c.InvoiceID, &c.EvidenceID, &c.WaivedBy, &c.WaivedReason, &c.CreatedAt)
}

func (r *recurringRepository) AddFeeCharge(ctx context.Context, c *dom.FeeCharge) (bool, error) {
	added, err := scanFee(r.q(ctx).QueryRow(ctx, `INSERT INTO billing.fee_charges AS c (tenant_id, brand_id, data_residency_region, account_id,
			customer_id, subscription_id, fee_rule_id, fee_type, event_reference, occurred_at, late_invoice_id, jurisdiction_code, label,
			tax_category, refundable, base_minor_units, amount_minor_units, currency_code, evidence_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, '')::uuid, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (tenant_id, fee_type, event_reference) DO NOTHING RETURNING `+feeColumns,
		c.TenantID, c.BrandID, c.Region, c.AccountID, c.CustomerID, c.SubscriptionID, c.RuleID, c.Type, c.EventReference, c.OccurredAt,
		c.LateInvoiceID, c.Jurisdiction, c.Label, c.TaxCategory, c.Refundable, c.Base, c.Amount, c.CurrencyCode, c.EvidenceID))
	if errors.Is(found(err), dom.ErrNotFound) {
		first, err := r.FeeChargeFor(ctx, c.TenantID, c.Type, c.EventReference)
		if err == nil {
			*c = *first
		}
		return false, err
	}
	if err == nil {
		*c = added
	}
	return err == nil, err
}

func (r *recurringRepository) FeeChargeFor(ctx context.Context, tenantID, feeType, reference string) (*dom.FeeCharge, error) {
	c, err := scanFee(r.q(ctx).QueryRow(ctx, `SELECT `+feeColumns+` FROM billing.fee_charges c
		WHERE c.tenant_id = $1 AND c.fee_type = $2 AND c.event_reference = $3`, tenantID, feeType, reference))
	return &c, found(err)
}

func (r *recurringRepository) PendingFees(ctx context.Context, tenantID, brandID, accountID, currency string) ([]dom.FeeCharge, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+feeColumns+` FROM billing.fee_charges c
		JOIN billing.fee_rules f ON f.fee_rule_id = c.fee_rule_id AND f.tenant_id = c.tenant_id AND f.status = 'PUBLISHED'
		WHERE c.tenant_id = $1 AND c.brand_id = $2 AND c.account_id = $3 AND c.currency_code = $4 AND c.status = 'PENDING'
		ORDER BY c.occurred_at, c.fee_charge_id`, tenantID, brandID, accountID, currency)
	return collect(rows, err, scanFee)
}

func (r *recurringRepository) BillFee(ctx context.Context, c *dom.FeeCharge, invoiceID string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE billing.fee_charges SET status = 'BILLED', invoice_id = $3, tax_minor_units = $4, updated_at = NOW()
		WHERE tenant_id = $1 AND fee_charge_id = $2 AND status = 'PENDING'`, c.TenantID, c.ID, invoiceID, c.Tax)
	return one(tag, err, dom.ErrVersionConflict)
}

func (r *recurringRepository) WaiveFee(ctx context.Context, tenantID, id, reason, actor string) (*dom.FeeCharge, error) {
	c, err := scanFee(r.q(ctx).QueryRow(ctx, `UPDATE billing.fee_charges c SET status = 'WAIVED', waived_reason = $3, waived_by = $4, updated_at = NOW()
		WHERE c.tenant_id = $1 AND c.fee_charge_id = $2 AND c.status = 'PENDING' RETURNING `+feeColumns, tenantID, id, reason, actor))
	return &c, found(err)
}

func (r *recurringRepository) FeeCharges(ctx context.Context, tenantID, accountID, invoiceID, status string, limit, offset int) ([]dom.FeeCharge, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT `+feeColumns+` FROM billing.fee_charges c
		WHERE c.tenant_id = $1 AND ($2 = '' OR c.account_id::text = $2) AND ($3 = '' OR c.invoice_id::text = $3) AND ($4 = '' OR c.status = $4)
		ORDER BY c.created_at DESC, c.fee_charge_id LIMIT $5 OFFSET $6`, tenantID, accountID, invoiceID, status, limit, offset)
	return collect(rows, err, scanFee)
}
