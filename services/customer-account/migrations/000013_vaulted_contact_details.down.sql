-- Refuses to run once details are in the vault: the tokens would be lost and
-- the details with them.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM customer.contact_methods WHERE pii_token IS NOT NULL OR contact_value IS NULL)
       OR EXISTS (SELECT 1 FROM customer.addresses WHERE pii_token IS NOT NULL OR address_line_1 IS NULL) THEN
        RAISE EXCEPTION 'contact details are in the PII vault: rolling back would lose their tokens';
    END IF;
END $$;
DROP INDEX IF EXISTS customer.uq_contact_current;
DROP INDEX IF EXISTS customer.uq_address_current;
ALTER TABLE customer.contact_methods
    DROP CONSTRAINT IF EXISTS chk_contact_status,
    DROP COLUMN IF EXISTS tenant_id, DROP COLUMN IF EXISTS brand_id, DROP COLUMN IF EXISTS country_code,
    DROP COLUMN IF EXISTS jurisdiction_code, DROP COLUMN IF EXISTS pii_token, DROP COLUMN IF EXISTS masked_value,
    DROP COLUMN IF EXISTS status, DROP COLUMN IF EXISTS version, DROP COLUMN IF EXISTS ended_at,
    DROP COLUMN IF EXISTS verification_code_hash, DROP COLUMN IF EXISTS verification_sent_at,
    DROP COLUMN IF EXISTS verification_expires_at, DROP COLUMN IF EXISTS verification_attempts,
    DROP COLUMN IF EXISTS created_by, DROP COLUMN IF EXISTS updated_by, DROP COLUMN IF EXISTS deleted_by,
    DROP COLUMN IF EXISTS trace_id, DROP COLUMN IF EXISTS evidence_id,
    ALTER COLUMN contact_value SET NOT NULL;
ALTER TABLE customer.addresses
    DROP CONSTRAINT IF EXISTS chk_address_status,
    DROP COLUMN IF EXISTS tenant_id, DROP COLUMN IF EXISTS brand_id, DROP COLUMN IF EXISTS pii_token,
    DROP COLUMN IF EXISTS status, DROP COLUMN IF EXISTS version, DROP COLUMN IF EXISTS ended_at,
    DROP COLUMN IF EXISTS source_system, DROP COLUMN IF EXISTS created_by, DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS deleted_by, DROP COLUMN IF EXISTS trace_id, DROP COLUMN IF EXISTS evidence_id,
    ALTER COLUMN address_line_1 SET NOT NULL;
