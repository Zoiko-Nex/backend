-- Reverse of 000008. Per ED-2026-08 §12.2(5) a destructive down-migration is not
-- a safe rollback strategy: dropping this table discards the credential audit
-- trail (who submitted what, when, and whether it was revoked or compromised),
-- which §14 requires as evidence. It does NOT remove the secrets themselves —
-- those live in Vault and must be revoked there separately. Development resets
-- only; prefer forward-fix in production.

DROP INDEX IF EXISTS integration.idx_connector_credentials_expiry;
DROP INDEX IF EXISTS integration.idx_connector_credentials_tenant;
DROP INDEX IF EXISTS integration.uq_active_credential_per_env;
DROP TABLE IF EXISTS integration.connector_credentials;
