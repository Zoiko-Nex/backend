-- Migration: 000002_add_mandatory_baseline_fields.down.sql
-- Service: customer-account
-- Reverts all additive changes from 000002 up migration.

-- Revert outbox extensions
ALTER TABLE customer.outbox
    DROP COLUMN IF EXISTS retry_count,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS schema_version,
    DROP COLUMN IF EXISTS processed_at,
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS brand_id;

-- Revert customer_preferences (comment only — no columns added)

-- Revert customer_relationships
ALTER TABLE customer.customer_relationships
    DROP COLUMN IF EXISTS correlation_id,
    DROP COLUMN IF EXISTS evidence_id;

-- Revert addresses
ALTER TABLE customer.addresses
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS correlation_id,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS deleted_at;

-- Revert contact_methods
ALTER TABLE customer.contact_methods
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS correlation_id,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS deleted_at;

-- Revert accounts
ALTER TABLE customer.accounts
    DROP COLUMN IF EXISTS credit_limit_minor_units,
    DROP COLUMN IF EXISTS credit_limit_currency_code,
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by,
    DROP COLUMN IF EXISTS effective_from,
    DROP COLUMN IF EXISTS effective_to;

-- Revert customers
ALTER TABLE customer.customers
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by;

-- Revert parties
ALTER TABLE customer.parties
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS deleted_by,
    DROP COLUMN IF EXISTS pii_token;
