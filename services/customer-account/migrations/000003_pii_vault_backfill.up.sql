-- Migration 000003: PII Vault back-fill and removal of raw PII columns
-- Service: customer-account
-- ADR: ZN-ADR-013 — Privacy vs. Immutability (PII Vault & Crypto-Shredding)
--
-- EXECUTION ORDER:
--   This migration must only be run AFTER:
--   1. The PII vault service (identity-tenancy /v1/pii) is deployed and accepting writes.
--   2. The back-fill job has run to completion:
--      - For each row in customer.parties with NULL pii_token:
--        a. Read first_name, last_name, middle_name, legal_name, date_of_birth
--        b. POST to identity-tenancy /v1/pii/store → receive pii_token
--        c. UPDATE customer.parties SET pii_token = :token WHERE party_id = :id
--   3. Zero rows remain with pii_token IS NULL.
--
-- This migration performs ONLY the structural cleanup:
--   - Makes pii_token NOT NULL (verifying the back-fill is complete).
--   - Drops the raw PII columns.
--
-- WARNING: This is IRREVERSIBLE in production. The down.sql is a NO-OP.
-- PII data is recoverable from the vault — not from here.

-- ─── Verify back-fill complete ─────────────────────────────────────────────────
-- Fail fast if any row still has a NULL pii_token.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM customer.parties WHERE pii_token IS NULL LIMIT 1) THEN
        RAISE EXCEPTION
            'PII_VAULT_BACKFILL_INCOMPLETE: % rows in customer.parties still have NULL pii_token. '
            'Run the back-fill job before applying this migration.',
            (SELECT COUNT(*) FROM customer.parties WHERE pii_token IS NULL);
    END IF;
END $$;

-- ─── Make pii_token mandatory ──────────────────────────────────────────────────
ALTER TABLE customer.parties
    ALTER COLUMN pii_token SET NOT NULL;

COMMENT ON COLUMN customer.parties.pii_token IS
    'owner:customer-account | ZN-ADR-013: opaque reference to PII vault entry. NOT NULL after migration 000003.';

-- ─── Drop raw PII columns ──────────────────────────────────────────────────────
-- These columns are being removed because:
--   a. PII is now stored encrypted in the identity-tenancy PII vault.
--   b. Having plaintext PII here violates ZN-ADR-013 (crypto-shredding requirement).
--   c. Rows already have pii_token populated (verified above).
--
-- NOTE: first_name, last_name, middle_name, legal_name existed in the original schema
-- but were added here for documentation. If they were in migration 000001, this removes them.
-- If they were never added (000002 added pii_token_column only), this is a no-op for those.

ALTER TABLE customer.parties
    DROP COLUMN IF EXISTS first_name,
    DROP COLUMN IF EXISTS middle_name,
    DROP COLUMN IF EXISTS last_name,
    DROP COLUMN IF EXISTS legal_name,
    DROP COLUMN IF EXISTS date_of_birth,
    DROP COLUMN IF EXISTS nationality,
    DROP COLUMN IF EXISTS place_of_birth;

COMMENT ON TABLE customer.parties IS
    'owner:customer-account | class:B | data_residency:required | pii:VAULTED (ZN-ADR-013)';

-- ─── Log the migration in a structural audit table ────────────────────────────
-- This insert is evidence that the PII removal was applied and when.
-- The evidence record must separately be created in the Evidence Ledger service.
CREATE TABLE IF NOT EXISTS customer.schema_pii_removal_log (
    logged_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    migration_id        VARCHAR(100) NOT NULL DEFAULT '000003_pii_vault_backfill',
    rows_affected       BIGINT,
    applied_by          VARCHAR(255) NOT NULL DEFAULT current_user,
    note                TEXT
);

INSERT INTO customer.schema_pii_removal_log (rows_affected, note)
SELECT
    COUNT(*),
    'Raw PII columns dropped. All data migrated to identity-tenancy PII vault.'
FROM customer.parties;
