-- A tenant closes a month of its books (#60, ZN-CLO-61 T36). Each row is one
-- decision; the newest for a month says whether it is closed. A month without a
-- row is open.
CREATE TABLE IF NOT EXISTS finance.accounting_period_changes (
    change_no             BIGINT       GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    change_id             UUID         NOT NULL DEFAULT gen_random_uuid() UNIQUE,
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    period                CHAR(7)      NOT NULL CHECK (period ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    closed                BOOLEAN      NOT NULL,
    reason                TEXT         NOT NULL CHECK (reason <> ''),
    changed_by            VARCHAR(255) NOT NULL CHECK (changed_by <> ''),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE finance.accounting_period_changes IS 'owner:finance-fabric-ledger | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_accounting_period_changes ON finance.accounting_period_changes (tenant_id, period, change_no DESC);

CREATE OR REPLACE FUNCTION finance.prevent_period_change_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'FINANCE_LEDGER_IMMUTABILITY_VIOLATION: finance.% is append-only (Class A): record a new decision', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_accounting_period_changes_append_only
    BEFORE UPDATE OR DELETE ON finance.accounting_period_changes
    FOR EACH ROW EXECUTE FUNCTION finance.prevent_period_change_mutation();
