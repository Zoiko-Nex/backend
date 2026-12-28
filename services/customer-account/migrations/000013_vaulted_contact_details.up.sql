-- Customer contact details and addresses in the personal data vault
-- (ZN-ADR-013, backend #223, CL05-34).
--
-- The email, phone number and street address are held by identity-tenancy. These
-- tables keep the pii_token and a masked hint. Postal code, state and country stay
-- readable here: the port-out ZIP check must answer within two seconds.
--
-- A detail is never overwritten: a new one replaces it and the earlier row stays
-- (status REPLACED), so a security notice can go to the earlier contact.
--
-- contact_value and address_line_1 become optional and are not written any more.
-- A later migration drops the plain-text columns.
ALTER TABLE customer.contact_methods
    ALTER COLUMN contact_value DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS tenant_id                UUID,
    ADD COLUMN IF NOT EXISTS brand_id                 UUID,
    ADD COLUMN IF NOT EXISTS country_code             VARCHAR(10),
    ADD COLUMN IF NOT EXISTS jurisdiction_code        VARCHAR(50),
    ADD COLUMN IF NOT EXISTS pii_token                UUID,
    ADD COLUMN IF NOT EXISTS masked_value             VARCHAR(255),
    ADD COLUMN IF NOT EXISTS status                   VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    ADD COLUMN IF NOT EXISTS version                  INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS ended_at                 TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS verification_code_hash   VARCHAR(255),
    ADD COLUMN IF NOT EXISTS verification_sent_at     TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS verification_expires_at  TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS verification_attempts    INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS created_by               VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by               VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_by               VARCHAR(255),
    ADD COLUMN IF NOT EXISTS trace_id                 VARCHAR(255),
    ADD COLUMN IF NOT EXISTS evidence_id              VARCHAR(255);

ALTER TABLE customer.addresses
    ALTER COLUMN address_line_1 DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS tenant_id      UUID,
    ADD COLUMN IF NOT EXISTS brand_id       UUID,
    ADD COLUMN IF NOT EXISTS pii_token      UUID,
    ADD COLUMN IF NOT EXISTS status         VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    ADD COLUMN IF NOT EXISTS version        INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS ended_at       TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS source_system  VARCHAR(100),
    ADD COLUMN IF NOT EXISTS created_by     VARCHAR(255),
    ADD COLUMN IF NOT EXISTS updated_by     VARCHAR(255),
    ADD COLUMN IF NOT EXISTS deleted_by     VARCHAR(255),
    ADD COLUMN IF NOT EXISTS trace_id       VARCHAR(255),
    ADD COLUMN IF NOT EXISTS evidence_id    VARCHAR(255);

UPDATE customer.contact_methods m SET tenant_id = p.tenant_id, brand_id = p.brand_id
  FROM customer.parties p WHERE p.party_id = m.party_id AND m.tenant_id IS NULL;
UPDATE customer.addresses m SET tenant_id = p.tenant_id, brand_id = p.brand_id
  FROM customer.parties p WHERE p.party_id = m.party_id AND m.tenant_id IS NULL;

ALTER TABLE customer.contact_methods
    ALTER COLUMN tenant_id SET NOT NULL,
    ADD CONSTRAINT chk_contact_status CHECK (status IN ('ACTIVE','REPLACED','ERASED'));
ALTER TABLE customer.addresses
    ALTER COLUMN tenant_id SET NOT NULL,
    ADD CONSTRAINT chk_address_status CHECK (status IN ('ACTIVE','REPLACED','ERASED'));

-- One current contact of each type, and one current address of each type.
CREATE UNIQUE INDEX uq_contact_current ON customer.contact_methods (party_id, contact_type)
    WHERE status = 'ACTIVE' AND pii_token IS NOT NULL;
CREATE UNIQUE INDEX uq_address_current ON customer.addresses (party_id, address_type)
    WHERE status = 'ACTIVE' AND pii_token IS NOT NULL;

COMMENT ON COLUMN customer.contact_methods.contact_value IS 'Not written since 000013. The value is in the PII vault under pii_token.';
COMMENT ON COLUMN customer.addresses.address_line_1 IS 'Not written since 000013. The street address is in the PII vault under pii_token.';
