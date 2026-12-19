-- Reverts 000036. Prefer a code-only rollback: this migration only widens
-- constraints, so code built for schema 35 runs against it unchanged.
--
-- Refused while any connector is MFT_SFTP or uses SSH_PASSWORD, or any
-- credential is SSH_PASSWORD, in any status: there is no honest value to
-- reclassify them as.
DO $$
DECLARE
    n BIGINT;
BEGIN
    SELECT (SELECT COUNT(*) FROM integration.connectors
             WHERE connector_type = 'MFT_SFTP' OR auth_type = 'SSH_PASSWORD')
         + (SELECT COUNT(*) FROM integration.connector_credentials WHERE credential_type = 'SSH_PASSWORD')
      INTO n;
    IF n > 0 THEN
        RAISE EXCEPTION 'refusing to roll back 000036: % MFT_SFTP / SSH_PASSWORD row(s) exist (any status). Remove them deliberately, or roll back code only.', n;
    END IF;
END $$;

ALTER TABLE integration.connector_credentials
    DROP CONSTRAINT IF EXISTS connector_credentials_credential_type_check;
ALTER TABLE integration.connector_credentials
    ADD CONSTRAINT connector_credentials_credential_type_check
    CHECK (credential_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC','JWT_PASSWORD_GRANT'));

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_auth_type_check;
ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_auth_type_check
    CHECK (auth_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC','JWT_PASSWORD_GRANT'));

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;
ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS',
        'MVNE_PLATFORM','FIXED_BROADBAND'));
