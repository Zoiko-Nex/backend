-- Reverting the credential index narrows it, so any connector holding active
-- credentials for more than one tenant would violate the old constraint. Those
-- rows are retired rather than deleted: a credential is the record of a secret
-- that was installed, and dropping it would lose the audit trail (INT-SEC-008).
-- The newest active credential per connector is kept.
UPDATE integration.connector_credentials c
   SET status = 'ROTATED',
       rotated_at = NOW(),
       updated_at = NOW()
 WHERE c.status = 'ACTIVE'
   AND EXISTS (
       SELECT 1 FROM integration.connector_credentials other
        WHERE other.connector_id = c.connector_id
          AND other.environment = c.environment
          AND other.status = 'ACTIVE'
          AND (other.created_at, other.credential_id) > (c.created_at, c.credential_id)
   );

DROP INDEX IF EXISTS integration.uq_active_credential_per_tenant_env;

CREATE UNIQUE INDEX IF NOT EXISTS uq_active_credential_per_env
    ON integration.connector_credentials (connector_id, environment)
    WHERE status = 'ACTIVE';

-- Connectors and credentials using the values this migration added must move to
-- something the old constraints accept, or the ALTERs below fail.
UPDATE integration.connectors
   SET connector_type = 'ESIM_RSP'
 WHERE connector_type = 'MVNE_PLATFORM';

UPDATE integration.connectors
   SET auth_type = 'API_KEY'
 WHERE auth_type = 'JWT_PASSWORD_GRANT';

UPDATE integration.connector_credentials
   SET credential_type = 'API_KEY'
 WHERE credential_type = 'JWT_PASSWORD_GRANT';

ALTER TABLE integration.connector_credentials
    DROP CONSTRAINT IF EXISTS connector_credentials_credential_type_check;

ALTER TABLE integration.connector_credentials
    ADD CONSTRAINT connector_credentials_credential_type_check
    CHECK (credential_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC'));

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_auth_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_auth_type_check
    CHECK (auth_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC'));

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS'
    ));
