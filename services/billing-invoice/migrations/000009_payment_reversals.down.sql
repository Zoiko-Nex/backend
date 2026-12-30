ALTER TABLE billing.promotion_cycles DROP COLUMN IF EXISTS restored_by_reversal_id;
DROP TABLE IF EXISTS billing.payment_reversals;
ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check CHECK (kind IN ('SETTLEMENT','WRITE_OFF','REFUND'));
