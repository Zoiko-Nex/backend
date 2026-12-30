ALTER TABLE billing.invoice_line_items
    DROP COLUMN IF EXISTS period_end,
    DROP COLUMN IF EXISTS period_start,
    DROP COLUMN IF EXISTS subscription_id,
    DROP COLUMN IF EXISTS line_kind;
ALTER TABLE billing.invoices
    DROP COLUMN IF EXISTS closed_at,
    DROP COLUMN IF EXISTS payment_status;
DROP TABLE IF EXISTS billing.invoice_receipts;
DROP TABLE IF EXISTS billing.invoice_counters;
DROP TABLE IF EXISTS billing.billed_periods;
DROP TABLE IF EXISTS billing.bill_run_items;
DROP TABLE IF EXISTS billing.bill_runs;
DROP TABLE IF EXISTS billing.promotion_cycles;
DROP TABLE IF EXISTS billing.promotion_enrolments;
DROP TABLE IF EXISTS billing.promotions;
DROP FUNCTION IF EXISTS billing.promotion_terms_immutable();
DROP TABLE IF EXISTS billing.subscriptions;
DROP TABLE IF EXISTS billing.recurring_settings;
