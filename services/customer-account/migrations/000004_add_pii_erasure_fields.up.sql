ALTER TABLE customer.customers
    ADD COLUMN IF NOT EXISTS pii_erasure_key_id VARCHAR(255),
    ADD COLUMN IF NOT EXISTS erased_at TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS erased_by VARCHAR(255);

COMMENT ON COLUMN customer.customers.pii_erasure_key_id IS 'Key ID used to shred PII encryption key (ZN-ADR-013)';
COMMENT ON COLUMN customer.customers.erased_at IS 'Timestamp of crypto-shredding (erasure)';
COMMENT ON COLUMN customer.customers.erased_by IS 'Identity of operator who triggered erasure';
