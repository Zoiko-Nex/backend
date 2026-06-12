-- Migration: 000002_add_mandatory_baseline_fields.down.sql
-- Service: custmr-lfc-kyc

ALTER TABLE kyc.outbox
    DROP COLUMN IF EXISTS retry_count,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS schema_version,
    DROP COLUMN IF EXISTS processed_at,
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS brand_id;

ALTER TABLE kyc.lifecycle_events
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS evidence_id,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS source_system;

ALTER TABLE kyc.documents
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id;

ALTER TABLE kyc.cases
    DROP COLUMN IF EXISTS data_residency_region,
    DROP COLUMN IF EXISTS jurisdiction_code,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS source_system,
    DROP COLUMN IF EXISTS causation_id,
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS evidence_id,
    DROP COLUMN IF EXISTS immutable_after_status,
    DROP COLUMN IF EXISTS policy_version_id,
    DROP COLUMN IF EXISTS workflow_id,
    DROP COLUMN IF EXISTS approval_id,
    DROP COLUMN IF EXISTS effective_from,
    DROP COLUMN IF EXISTS effective_to;
