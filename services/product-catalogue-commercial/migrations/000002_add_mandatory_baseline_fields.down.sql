-- Migration: 000002_add_mandatory_baseline_fields.down.sql
-- Service: product-catalogue-commercial

ALTER TABLE catalogue.outbox
    DROP COLUMN IF EXISTS retry_count,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS schema_version,
    DROP COLUMN IF EXISTS processed_at,
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS brand_id;

ALTER TABLE catalogue.price_rules
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS immutable_after_status,
    DROP COLUMN IF EXISTS approval_id,
    DROP COLUMN IF EXISTS workflow_id,
    DROP COLUMN IF EXISTS ledger_entry_id,
    DROP COLUMN IF EXISTS net_amount_minor_units,
    DROP COLUMN IF EXISTS tax_amount_minor_units,
    DROP COLUMN IF EXISTS gross_amount_minor_units;

ALTER TABLE catalogue.offers
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by;

ALTER TABLE catalogue.products
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by;
