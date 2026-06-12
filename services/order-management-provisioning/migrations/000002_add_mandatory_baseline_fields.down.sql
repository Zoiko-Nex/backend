-- Migration: 000002_add_mandatory_baseline_fields.down.sql
-- Service: order-management-provisioning

ALTER TABLE ordering.outbox
    DROP COLUMN IF EXISTS retry_count,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS schema_version,
    DROP COLUMN IF EXISTS processed_at,
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS brand_id;

ALTER TABLE ordering.sim_records
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS evidence_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at;

ALTER TABLE ordering.provisioning_records
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by;

ALTER TABLE ordering.order_items
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS net_amount_minor_units,
    DROP COLUMN IF EXISTS tax_amount_minor_units,
    DROP COLUMN IF EXISTS gross_amount_minor_units;

ALTER TABLE ordering.orders
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by,
    DROP COLUMN IF EXISTS workflow_id;
