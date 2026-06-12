-- Migration: 000002_add_mandatory_baseline_fields.up.sql
-- Service: order-management-provisioning
-- ADR References:
--   ZN-ADR-007: data_residency_region on all tenant-scoped tables
--   ZN-ADR-009: COMMENT ON TABLE ownership tags
--   ZN-ADR-010: outbox retry_count, last_error, schema_version, processed_at

-- ─── ordering.orders ──────────────────────────────────────────────────────────

COMMENT ON TABLE ordering.orders IS
    'owner:order-management-provisioning | class:B | data_residency:required';

ALTER TABLE ordering.orders
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          TEXT         NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS workflow_id           TEXT         NOT NULL DEFAULT '';

COMMENT ON COLUMN ordering.orders.workflow_id IS
    'Temporal workflow ID for the order saga orchestration.';

-- ─── ordering.order_items ─────────────────────────────────────────────────────

COMMENT ON TABLE ordering.order_items IS
    'owner:order-management-provisioning | class:B | data_residency:required';

ALTER TABLE ordering.order_items
    ADD COLUMN IF NOT EXISTS data_residency_region   VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS source_system           VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id            TEXT        NOT NULL DEFAULT '',
    -- ADR-011: net/gross breakdown fields
    ADD COLUMN IF NOT EXISTS net_amount_minor_units  BIGINT,
    ADD COLUMN IF NOT EXISTS tax_amount_minor_units  BIGINT,
    ADD COLUMN IF NOT EXISTS gross_amount_minor_units BIGINT;

COMMENT ON COLUMN ordering.order_items.amount_minor_units IS
    'ADR-011: Agreed price at order time in integer minor units. NEVER float.';

-- ─── ordering.provisioning_records ────────────────────────────────────────────

COMMENT ON TABLE ordering.provisioning_records IS
    'owner:order-management-provisioning | class:B | data_residency:required';

ALTER TABLE ordering.provisioning_records
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version               INT         NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255);

-- ─── ordering.sim_records ─────────────────────────────────────────────────────

COMMENT ON TABLE ordering.sim_records IS
    'owner:order-management-provisioning | class:B | data_residency:required';

ALTER TABLE ordering.sim_records
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version               INT         NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS evidence_id           TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE;

-- ─── ordering.outbox — ADR-010 extended schema ────────────────────────────────

COMMENT ON TABLE ordering.outbox IS
    'owner:order-management-provisioning | class:B | data_residency:required';

ALTER TABLE ordering.outbox
    ADD COLUMN IF NOT EXISTS retry_count    INT         NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error     TEXT,
    ADD COLUMN IF NOT EXISTS schema_version VARCHAR(20) NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS processed_at   TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS tenant_id      UUID,
    ADD COLUMN IF NOT EXISTS brand_id       UUID;
