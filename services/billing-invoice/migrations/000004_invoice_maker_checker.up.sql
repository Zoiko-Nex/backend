-- Maker-checker record for invoice approval (backend issue #109).
-- submitted_by is the identity that sent the invoice for approval;
-- approved_by is the different identity that approved and issued it.
ALTER TABLE billing.invoices
    ADD COLUMN IF NOT EXISTS submitted_by VARCHAR(255),
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS approved_by  VARCHAR(255),
    ADD COLUMN IF NOT EXISTS approved_at  TIMESTAMPTZ;

-- Earlier code stored placeholder values. Clear them so nothing reads them as
-- real references: 'app-default' was never an approval and
-- 'ledger-default-entry' was never a ledger entry.
UPDATE billing.invoices SET approval_id = NULL WHERE approval_id = 'app-default';
UPDATE billing.invoices SET ledger_entry_id = NULL WHERE ledger_entry_id = 'ledger-default-entry';
