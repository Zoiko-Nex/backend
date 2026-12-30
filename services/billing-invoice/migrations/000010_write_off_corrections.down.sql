ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check CHECK (kind IN ('SETTLEMENT','WRITE_OFF','REFUND','REVERSAL'));
DROP INDEX IF EXISTS billing.uq_write_offs_one_correction;
ALTER TABLE billing.write_offs DROP COLUMN IF EXISTS corrects_write_off_id, DROP COLUMN IF EXISTS accounting_date;
