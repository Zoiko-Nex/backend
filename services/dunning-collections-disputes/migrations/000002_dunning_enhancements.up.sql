-- Migration 000002: Full spec compliance
-- Expands dunning case status machine, adds dispute write-off,
-- evidence pack table, and new tracking columns.

-- ─── Dunning Cases: remap old states → new states (existing test/dev data) ───
-- NOTIFIED (old) → GRACE_PERIOD; ESCALATED (old) → WARNING
UPDATE dunning.cases SET status = 'GRACE_PERIOD' WHERE status = 'NOTIFIED';
UPDATE dunning.cases SET status = 'WARNING'      WHERE status = 'ESCALATED';

-- ─── Dunning Cases: expand status constraint ──────────────────────────────────
ALTER TABLE dunning.cases DROP CONSTRAINT IF EXISTS cases_status_check;
ALTER TABLE dunning.cases ADD CONSTRAINT cases_status_check
    CHECK (status IN (
        'PENDING','GRACE_PERIOD','WARNING','FINAL_NOTICE',
        'RESTRICTED','SUSPENDED','COLLECTIONS','RESOLVED','WRITTEN_OFF'
    ));

-- ─── Dunning Cases: new tracking columns ─────────────────────────────────────
ALTER TABLE dunning.cases ADD COLUMN IF NOT EXISTS retry_count          INTEGER     NOT NULL DEFAULT 0;
ALTER TABLE dunning.cases ADD COLUMN IF NOT EXISTS last_retry_at        TIMESTAMPTZ;
ALTER TABLE dunning.cases ADD COLUMN IF NOT EXISTS grace_period_ends_at TIMESTAMPTZ;
ALTER TABLE dunning.cases ADD COLUMN IF NOT EXISTS restricted_at        TIMESTAMPTZ;
ALTER TABLE dunning.cases ADD COLUMN IF NOT EXISTS suspended_at         TIMESTAMPTZ;

-- ─── Disputes: add WRITTEN_OFF status ────────────────────────────────────────
ALTER TABLE dunning.disputes DROP CONSTRAINT IF EXISTS disputes_status_check;
ALTER TABLE dunning.disputes ADD CONSTRAINT disputes_status_check
    CHECK (status IN (
        'OPEN','INVESTIGATING',
        'RESOLVED_IN_FAVOUR','RESOLVED_AGAINST','PARTIALLY_ADJUSTED',
        'WRITTEN_OFF','CLOSED'
    ));

-- credit_note_ref: reference to credit note created in finance-fabric-ledger
ALTER TABLE dunning.disputes ADD COLUMN IF NOT EXISTS credit_note_ref VARCHAR(255);

-- ─── Evidence Items: dispute evidence pack ────────────────────────────────────
-- Each dispute can have multiple evidence items forming the evidence pack.
-- Invoice integrity: this table references disputes; it never touches the invoice.
CREATE TABLE IF NOT EXISTS dunning.evidence_items (
    evidence_item_id UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id       UUID         NOT NULL REFERENCES dunning.disputes(dispute_id) ON DELETE CASCADE,
    tenant_id        UUID         NOT NULL,
    evidence_type    VARCHAR(50)  NOT NULL
                         CHECK (evidence_type IN (
                             'DOCUMENT','SCREENSHOT','EMAIL',
                             'TRANSACTION_RECORD','COMMUNICATION_LOG','OTHER'
                         )),
    description      TEXT,
    file_ref         TEXT,
    added_by         VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.evidence_items IS
    'owner:dunning-collections-disputes | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_evidence_items_dispute ON dunning.evidence_items (dispute_id);
CREATE INDEX IF NOT EXISTS idx_evidence_items_tenant  ON dunning.evidence_items (tenant_id, created_at DESC);
