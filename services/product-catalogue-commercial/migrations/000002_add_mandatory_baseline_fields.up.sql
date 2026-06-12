-- Migration: 000002_add_mandatory_baseline_fields.up.sql
-- Service: product-catalogue-commercial
-- ADR References:
--   ZN-ADR-007: data_residency_region on all tenant-scoped tables
--   ZN-ADR-009: COMMENT ON TABLE ownership tags
--   ZN-ADR-010: outbox retry_count, last_error, schema_version, processed_at
--   ZN-ADR-011: price_rules already uses amount_minor_units correctly — confirm and add breakdown fields
--
-- catalogue.price_rules is Class A (financial truth — append-only, corrections by reversal only).
-- It receives the full Class A extension fields.

-- ─── catalogue.products ───────────────────────────────────────────────────────

COMMENT ON TABLE catalogue.products IS
    'owner:product-catalogue-commercial | class:B | data_residency:required';

ALTER TABLE catalogue.products
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255);

-- ─── catalogue.offers ─────────────────────────────────────────────────────────

COMMENT ON TABLE catalogue.offers IS
    'owner:product-catalogue-commercial | class:B | data_residency:required';

ALTER TABLE catalogue.offers
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255);

-- ─── catalogue.price_rules — Class A extensions ───────────────────────────────
-- price_rules are financial truth. Once a price rule is referenced in a rated charge,
-- it must never be deleted or silently modified. Changes are made by creating a new
-- price rule with a new effective_from and retiring the old one (effective_to set).

COMMENT ON TABLE catalogue.price_rules IS
    'owner:product-catalogue-commercial | class:A | data_residency:required';

ALTER TABLE catalogue.price_rules
    ADD COLUMN IF NOT EXISTS data_residency_region   VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS version                 INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system           VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by              VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by              VARCHAR(255),
    -- Class A extensions (Appendix A — immutable_after_status)
    ADD COLUMN IF NOT EXISTS immutable_after_status  VARCHAR(50)  DEFAULT 'ACTIVE',
    ADD COLUMN IF NOT EXISTS approval_id             VARCHAR(255),
    ADD COLUMN IF NOT EXISTS workflow_id             VARCHAR(255),
    ADD COLUMN IF NOT EXISTS ledger_entry_id         VARCHAR(255),
    -- ADR-011: breakdown fields for tax/net/gross audit trail
    ADD COLUMN IF NOT EXISTS net_amount_minor_units  BIGINT,
    ADD COLUMN IF NOT EXISTS tax_amount_minor_units  BIGINT,
    ADD COLUMN IF NOT EXISTS gross_amount_minor_units BIGINT;

COMMENT ON COLUMN catalogue.price_rules.immutable_after_status IS
    'Class A: Once status reaches this value, no monetary field may be updated. Corrections require a new price_rule row.';

COMMENT ON COLUMN catalogue.price_rules.amount_minor_units IS
    'ADR-011: Exact money in integer minor units. currency_code determines exponent. NEVER float.';

-- ─── catalogue.outbox — ADR-010 extended schema ───────────────────────────────

COMMENT ON TABLE catalogue.outbox IS
    'owner:product-catalogue-commercial | class:B | data_residency:required';

ALTER TABLE catalogue.outbox
    ADD COLUMN IF NOT EXISTS retry_count    INT         NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error     TEXT,
    ADD COLUMN IF NOT EXISTS schema_version VARCHAR(20) NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS processed_at   TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS tenant_id      UUID,
    ADD COLUMN IF NOT EXISTS brand_id       UUID;
