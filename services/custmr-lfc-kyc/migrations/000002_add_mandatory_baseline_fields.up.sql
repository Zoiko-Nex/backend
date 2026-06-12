-- Migration: 000002_add_mandatory_baseline_fields.up.sql
-- Service: custmr-lfc-kyc
-- ADR References:
--   ZN-ADR-007: data_residency_region on all tenant-scoped tables
--   ZN-ADR-009: COMMENT ON TABLE ownership tags
--   ZN-ADR-010: outbox retry_count, last_error, schema_version, processed_at
--
-- kyc.cases when status = 'APPROVED' transitions to Class A (KYC approval is regulatory truth).
-- The case record becomes immutable after approval; corrections require a new case or a reversal workflow.

-- ─── kyc.cases ────────────────────────────────────────────────────────────────

COMMENT ON TABLE kyc.cases IS
    'owner:custmr-lfc-kyc | class:B→A | data_residency:required';

COMMENT ON COLUMN kyc.cases.status IS
    'Class A boundary: Once status = APPROVED, this record is immutable financial/legal truth. Corrections require a new case.';

ALTER TABLE kyc.cases
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          TEXT,
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS evidence_id           TEXT,
    -- Class A extensions: once APPROVED, immutable
    ADD COLUMN IF NOT EXISTS immutable_after_status VARCHAR(50) DEFAULT 'APPROVED',
    ADD COLUMN IF NOT EXISTS policy_version_id     VARCHAR(100),
    ADD COLUMN IF NOT EXISTS workflow_id           VARCHAR(255),
    ADD COLUMN IF NOT EXISTS approval_id           VARCHAR(255),
    ADD COLUMN IF NOT EXISTS effective_from        TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS effective_to          TIMESTAMPTZ;

COMMENT ON COLUMN kyc.cases.evidence_id IS
    'Evidence Ledger ID recorded when this case transitions to APPROVED. Required for audit.';

COMMENT ON COLUMN kyc.cases.policy_version_id IS
    'Version of the KYC policy that governed this approval decision.';

-- ─── kyc.documents ────────────────────────────────────────────────────────────

COMMENT ON TABLE kyc.documents IS
    'owner:custmr-lfc-kyc | class:B | data_residency:required';

ALTER TABLE kyc.documents
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    ADD COLUMN IF NOT EXISTS version               INT         NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          TEXT;

-- ─── kyc.lifecycle_events ─────────────────────────────────────────────────────
-- lifecycle_events is already append-only by design (no update path in the schema).
-- Add the ownership comment and residency field.

COMMENT ON TABLE kyc.lifecycle_events IS
    'owner:custmr-lfc-kyc | class:A | data_residency:required';

ALTER TABLE kyc.lifecycle_events
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS evidence_id           TEXT,
    ADD COLUMN IF NOT EXISTS causation_id          TEXT,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100);

-- ─── kyc.outbox — ADR-010 extended schema ─────────────────────────────────────

COMMENT ON TABLE kyc.outbox IS
    'owner:custmr-lfc-kyc | class:B | data_residency:required';

ALTER TABLE kyc.outbox
    ADD COLUMN IF NOT EXISTS retry_count    INT         NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error     TEXT,
    ADD COLUMN IF NOT EXISTS schema_version VARCHAR(20) NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS processed_at   TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS tenant_id      UUID,
    ADD COLUMN IF NOT EXISTS brand_id       UUID;
