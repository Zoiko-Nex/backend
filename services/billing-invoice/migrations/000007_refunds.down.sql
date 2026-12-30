-- Refuses to run once a refund is recorded: the old rules cannot hold it.
ALTER TABLE billing.invoices DROP CONSTRAINT IF EXISTS invoices_payment_status_check;
ALTER TABLE billing.invoices ADD CONSTRAINT invoices_payment_status_check
    CHECK (payment_status IN ('UNPAID','PARTLY_PAID','PAID','WRITTEN_OFF','CREDITED'));
ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check CHECK (kind IN ('SETTLEMENT','WRITE_OFF'));
ALTER TABLE billing.invoice_receipts DROP COLUMN IF EXISTS payment_id;
ALTER TABLE billing.promotion_cycles DROP COLUMN IF EXISTS restored_by_refund_id, DROP COLUMN IF EXISTS restored_at;
DROP TABLE IF EXISTS billing.bill_refunds;
DROP TABLE IF EXISTS billing.refund_policies;
DROP FUNCTION IF EXISTS billing.refund_policy_immutable();
