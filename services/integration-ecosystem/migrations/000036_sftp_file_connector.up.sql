-- SFTP file connector (backend #191; MVNO-C business flows section 4).
--
-- MVNO-C delivers each brand's SIM inventory as files on its SFTP server, not
-- through the Nexus API. MFT_SFTP is a file-transfer connection to such a
-- server; SSH_PASSWORD is its login: a username and password over SSH, kept in
-- Vault like every other credential and never sent anywhere but that server.
-- The server's host key is pinned in the provider catalogue, so a connection
-- to any other key is refused.
--
-- Widening only: every existing row satisfies the new constraints.

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS',
        'MVNE_PLATFORM','FIXED_BROADBAND',
        -- A file-transfer server a provider delivers files on (SFTP).
        'MFT_SFTP'
    ));

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_auth_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_auth_type_check
    CHECK (auth_type IN (
        'OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC','JWT_PASSWORD_GRANT',
        -- Username and password for an SSH login (SFTP).
        'SSH_PASSWORD'
    ));

ALTER TABLE integration.connector_credentials
    DROP CONSTRAINT IF EXISTS connector_credentials_credential_type_check;

ALTER TABLE integration.connector_credentials
    ADD CONSTRAINT connector_credentials_credential_type_check
    CHECK (credential_type IN (
        'OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC','JWT_PASSWORD_GRANT','SSH_PASSWORD'
    ));

COMMENT ON COLUMN integration.connectors.connector_type IS
    'Provider category. MVNE_PLATFORM is a mobile enablement platform (migration 000019); FIXED_BROADBAND is a fixed-access wholesale platform (migration 000027); MFT_SFTP is a provider file server reached over SFTP (migration 000036). Must match connectorTypes in internal/domain/connector/connector.go.';
