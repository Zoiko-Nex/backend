-- A wrong write-off is undone by a linked one, never edited (#60, ZN-CLO-61 T36-05).
ALTER TABLE billing.write_offs
    ADD COLUMN IF NOT EXISTS accounting_date DATE,
    ADD COLUMN IF NOT EXISTS corrects_write_off_id UUID REFERENCES billing.write_offs(write_off_id) ON DELETE RESTRICT;
UPDATE billing.write_offs SET accounting_date = created_at::date WHERE accounting_date IS NULL;
ALTER TABLE billing.write_offs ALTER COLUMN accounting_date SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_write_offs_one_correction ON billing.write_offs (tenant_id, corrects_write_off_id) WHERE status <> 'REJECTED';

ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check
    CHECK (kind IN ('SETTLEMENT','WRITE_OFF','WRITE_OFF_REVERSAL','REFUND','REVERSAL'));
