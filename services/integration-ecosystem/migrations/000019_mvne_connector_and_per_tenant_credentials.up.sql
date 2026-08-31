-- Migration 000019: register an MVNE platform connector, and let one connector
-- hold a credential per tenant
--
-- Groundwork for ZN-INT-IDD-001 (Nexus / MVNOC, the T-Mobile MVNO enablement
-- platform). Three constraints in the registry refuse it as it stands, and the
-- third is a latent bug independent of Nexus.
--
-- ── 1. connector_type has no value for an MVNE platform ──────────────────────
--
-- The allowed set is TAX_PROVIDER, PAYMENT_GATEWAY, MOBILE_MONEY, ILD_CARRIER,
-- ESIM_RSP, KYC_VENDOR, ROAMING_CLEARING, DEVICE_PROTECTION, CRM, ERP,
-- ANALYTICS. Nexus spans subscriber lifecycle, number portability, eSIM/RSP,
-- plans and SOCs, device capability and usage — roughly forty-six operations.
-- ESIM_RSP covers about a fifth of it, and registering it as that would put a
-- wrong classification on the row every reviewer reads first.

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS',
        -- An MVNE / MVNO-enablement platform: the southbound provider that
        -- actually activates a SIM, ports a number and reports usage. Distinct
        -- from ESIM_RSP, which is only the profile-download subset of it.
        'MVNE_PLATFORM'
    ));

-- ── 2. auth_type has no value for a password-grant JWT ───────────────────────
--
-- OAUTH2_CLIENT_CREDENTIALS, API_KEY, MTLS and HMAC. Nexus authenticates with
-- POST /auth/login carrying a username and password, and returns a JWT valid for
-- four hours.
--
-- That is not OAuth 2.0 — there is no token endpoint, no grant_type, no scope —
-- so recording it as OAUTH2_CLIENT_CREDENTIALS would make the registry describe
-- a protocol the adapter does not speak. It is not API_KEY either: an API key
-- does not expire on a timer, and the difference is the whole reason a refresher
-- has to exist. INT-SEC-002 requires the constraint a provider forces on us to
-- be recorded rather than disguised.

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_auth_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_auth_type_check
    CHECK (auth_type IN (
        'OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC',
        -- Username and password exchanged for a short-lived bearer token. The
        -- stored secret is the password; the token is derived, cached in memory
        -- and never persisted.
        'JWT_PASSWORD_GRANT'
    ));

ALTER TABLE integration.connector_credentials
    DROP CONSTRAINT IF EXISTS connector_credentials_credential_type_check;

ALTER TABLE integration.connector_credentials
    ADD CONSTRAINT connector_credentials_credential_type_check
    CHECK (credential_type IN (
        'OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC','JWT_PASSWORD_GRANT'
    ));

COMMENT ON COLUMN integration.connectors.auth_type IS
    'INT-SEC-001/002. JWT_PASSWORD_GRANT is a provider-forced mechanism, not a ZoikoNex-owned one: the password is the stored secret and the bearer token is derived from it with a finite lifetime.';

-- ── 3. One connector could hold only one active credential ───────────────────
--
--   uq_active_credential_per_env ON (connector_id, environment) WHERE ACTIVE
--
-- This quietly assumes one connector serves one tenant. A platform- or
-- partner-scoped connector breaks that assumption, and scope_type exists as of
-- migration 000018 precisely so such connectors can be declared.
--
-- Nexus is the concrete case: Zoiko Mobile and DriverX Mobile hold separate
-- T-Mobile partner accounts producing independently-scoped tokens, but the
-- capability matrix is keyed UNIQUE (connector_id, operation_name), so two
-- connectors would mean registering and certifying the same forty-six
-- operations twice and watching them drift.
--
-- INT-TEN-002 states the rule this should have encoded from the start: for a
-- DEDICATED_TENANT connection the connection binding and the credential binding
-- must resolve to the same tenant. Tenant belongs in the key.

DROP INDEX IF EXISTS integration.uq_active_credential_per_env;

CREATE UNIQUE INDEX IF NOT EXISTS uq_active_credential_per_tenant_env
    ON integration.connector_credentials (connector_id, tenant_id, environment)
    WHERE status = 'ACTIVE';

COMMENT ON INDEX integration.uq_active_credential_per_tenant_env IS
    'INT-TEN-002: one active credential per (connector, tenant, environment). Supersedes uq_active_credential_per_env, which permitted only one credential per connector and so could not support a PARTNER- or PLATFORM-scoped connector serving more than one tenant.';

-- This is a widening, so nothing that satisfied the old index violates the new
-- one. It does mean resolution must now be tenant-aware: a lookup that selects
-- an active credential by connector alone would have returned the only possible
-- row before and could return another tenant's row now. The resolver is updated
-- in the same change; this comment is here for whoever adds the next reader.
