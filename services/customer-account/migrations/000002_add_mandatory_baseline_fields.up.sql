-- Migration: 000002_add_mandatory_baseline_fields.up.sql
-- Service: customer-account
-- ADR References:
--   ZN-ADR-007: data_residency_region mandatory on all tenant-scoped tables
--   ZN-ADR-009: COMMENT ON TABLE ownership tags (owner:customer-account | class:B | data_residency:required)
--   ZN-ADR-010: outbox retry_count, last_error, schema_version, processed_at
--   ZN-ADR-011: credit_limit migrated to credit_limit_minor_units (integer minor units, never float)
--   ZN-ADR-013: pii_token replaces raw PII columns on customer.parties
--
-- All column additions are backward-compatible (nullable or with DEFAULT).
-- Down migration reverts all changes.

-- ─── customer.parties ─────────────────────────────────────────────────────────

COMMENT ON TABLE customer.parties IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.parties
    -- ADR-007: residency region
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    -- ADR-007: jurisdiction
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    -- Appendix A: mandatory baseline fields
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255),
    -- ADR-013: pii_token replaces raw PII (raw columns retained temporarily for migration; removed in 000003)
    ADD COLUMN IF NOT EXISTS pii_token             UUID;

COMMENT ON COLUMN customer.parties.pii_token IS
    'ADR-013: Reference to PII vault entry in identity-tenancy. Replaces first_name/last_name/date_of_birth/legal_name which will be removed in migration 000003 after vault back-fill.';

COMMENT ON COLUMN customer.parties.data_residency_region IS
    'ADR-007: Region where this party record must be stored. Must match the tenant residency configuration.';

-- ─── customer.customers ───────────────────────────────────────────────────────

COMMENT ON TABLE customer.customers IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.customers
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255);

-- ─── customer.accounts ────────────────────────────────────────────────────────

COMMENT ON TABLE customer.accounts IS
    'owner:customer-account | class:B | data_residency:required';

-- ADR-011: credit_limit NUMERIC → integer minor units
-- Step 1: add new exact-money column
ALTER TABLE customer.accounts
    ADD COLUMN IF NOT EXISTS credit_limit_minor_units BIGINT  DEFAULT 0,
    ADD COLUMN IF NOT EXISTS credit_limit_currency_code CHAR(3);

-- Step 2: back-fill from existing NUMERIC column (convert assuming 2 decimal places = multiply by 100)
UPDATE customer.accounts
SET    credit_limit_minor_units   = ROUND(credit_limit * 100)::BIGINT,
       credit_limit_currency_code = currency_code
WHERE  credit_limit IS NOT NULL
  AND  credit_limit_minor_units IS NULL;

COMMENT ON COLUMN customer.accounts.credit_limit_minor_units IS
    'ADR-011: Credit limit in integer minor units (e.g. 100000 = $1000.00 USD). Replaces credit_limit NUMERIC.';

-- Standard baseline fields
ALTER TABLE customer.accounts
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    ADD COLUMN IF NOT EXISTS version               INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS created_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS deleted_by            VARCHAR(255),
    -- Class B: effective period for account configuration
    ADD COLUMN IF NOT EXISTS effective_from        TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    ADD COLUMN IF NOT EXISTS effective_to          TIMESTAMP WITH TIME ZONE;

-- ─── customer.contact_methods ─────────────────────────────────────────────────

COMMENT ON TABLE customer.contact_methods IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.contact_methods
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS correlation_id        VARCHAR(255),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS source_system         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE;

-- ─── customer.addresses ───────────────────────────────────────────────────────

COMMENT ON TABLE customer.addresses IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.addresses
    ADD COLUMN IF NOT EXISTS data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    ADD COLUMN IF NOT EXISTS jurisdiction_code      VARCHAR(50),
    ADD COLUMN IF NOT EXISTS correlation_id        VARCHAR(255),
    ADD COLUMN IF NOT EXISTS causation_id          VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_at            TIMESTAMP WITH TIME ZONE;

-- ─── customer.customer_relationships ─────────────────────────────────────────

COMMENT ON TABLE customer.customer_relationships IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.customer_relationships
    ADD COLUMN IF NOT EXISTS correlation_id  VARCHAR(255),
    ADD COLUMN IF NOT EXISTS evidence_id     VARCHAR(255);

-- ─── customer.customer_preferences ───────────────────────────────────────────

COMMENT ON TABLE customer.customer_preferences IS
    'owner:customer-account | class:C | data_residency:required';

-- ─── customer.outbox — upgrade to ADR-010 extended schema ────────────────────

COMMENT ON TABLE customer.outbox IS
    'owner:customer-account | class:B | data_residency:required';

ALTER TABLE customer.outbox
    ADD COLUMN IF NOT EXISTS retry_count    INT          NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error     TEXT,
    ADD COLUMN IF NOT EXISTS schema_version VARCHAR(20)  NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS processed_at   TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS tenant_id      UUID,
    ADD COLUMN IF NOT EXISTS brand_id       UUID;

-- retry_count must never be negative (ZN-ADR-010 dead-letter accounting).
ALTER TABLE customer.outbox
    DROP CONSTRAINT IF EXISTS customer_outbox_chk_retry_count;
ALTER TABLE customer.outbox
    ADD CONSTRAINT customer_outbox_chk_retry_count CHECK (retry_count >= 0);
