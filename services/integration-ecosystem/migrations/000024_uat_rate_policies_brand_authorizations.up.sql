-- ZN-INT-IDD-001 §3, §9, §15 — what MVNOC's answers of 2026-10-21 require the
-- platform to hold as data:
--
--   * how a connector does UAT (§15) — MVNOC has no test environment, so UAT is
--     production traffic confined to registered test subscribers;
--   * the provider's rate limits (§9), enforced across replicas;
--   * T-Mobile reseller approval for a sub-brand provisioning through its
--     parent brand's account (§3);
--   * at most one open activation request per connector and environment.
--
-- Subscriber identifiers (MSISDN/ICCID) are personal data (INT-DPR-006). They
-- are stored as an HMAC under a service secret plus the last four digits for
-- display — never in the clear. A plain hash would not do: the space of US
-- phone numbers is small enough to enumerate.
--
-- Baseline (CLAUDE.md §6) deviations, deliberately, for every table here:
--   country_code, jurisdiction_code — these rows configure a connector, which
--     already carries its jurisdiction; copying it would let the two disagree.

-- ─── UAT mode ────────────────────────────────────────────────────────────────

ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS uat_mode VARCHAR(40) NOT NULL DEFAULT 'PROVIDER_SANDBOX'
        CHECK (uat_mode IN (
            'PROVIDER_SANDBOX',            -- the provider has a sandbox; UAT uses sandbox credentials
            'PRODUCTION_TEST_SUBSCRIBERS'  -- no sandbox; UAT is production, confined to registered test subscribers
        ));

COMMENT ON COLUMN integration.connectors.uat_mode IS
    'How UAT runs before ACTIVE. PRODUCTION_TEST_SUBSCRIBERS (MVNOC Nexus): production credential, state-changing calls only to connector_test_subscribers.';

-- UAT calls are real calls — on Nexus, a UAT activation is a live T-Mobile
-- activation of a test SIM. Flagged on the ledger so revenue assurance and
-- billing can tell them from a customer's.
ALTER TABLE integration.connector_invocations
    ADD COLUMN IF NOT EXISTS is_uat BOOLEAN NOT NULL DEFAULT FALSE;

-- ─── One open activation request per connector and environment ──────────────

-- Parallel open requests can already exist (that is the defect this closes), and
-- would make the unique index fail to build. All but the newest per connector
-- and environment are withdrawn first, with the reason recorded on the row.
UPDATE integration.connector_activations a
   SET state = 'WITHDRAWN',
       reject_reason = 'withdrawn by migration 000024: superseded by a newer open request for the same connector and environment',
       updated_at = NOW(),
       version = version + 1
 WHERE a.state NOT IN ('ACTIVATED','REJECTED','WITHDRAWN')
   AND EXISTS (
       SELECT 1 FROM integration.connector_activations b
        WHERE b.connector_id = a.connector_id
          AND b.environment = a.environment
          AND b.state NOT IN ('ACTIVATED','REJECTED','WITHDRAWN')
          AND (b.created_at, b.activation_id) > (a.created_at, a.activation_id));

CREATE UNIQUE INDEX IF NOT EXISTS uq_open_activation_request
    ON integration.connector_activations (connector_id, environment)
    WHERE state NOT IN ('ACTIVATED','REJECTED','WITHDRAWN');

-- ─── Test subscribers (§15) ──────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.connector_test_subscribers (
    test_subscriber_id    UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    -- 'MSISDN' or 'ICCID'. A test SIM is usually registered by both.
    identifier_type       VARCHAR(10)  NOT NULL CHECK (identifier_type IN ('MSISDN','ICCID')),
    identifier_hmac       VARCHAR(64)  NOT NULL,
    identifier_last4      VARCHAR(4)   NOT NULL,
    -- What the SIM is for, e.g. "UAT SIM 3 — inventory lot 2026-10". No PII.
    label                 VARCHAR(200) NOT NULL,
    expires_at            TIMESTAMPTZ,
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL,
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'CONSOLE',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_connector_test_subscriber
    ON integration.connector_test_subscribers (connector_id, identifier_type, identifier_hmac)
    WHERE is_active;

COMMENT ON TABLE integration.connector_test_subscribers IS
    'owner:integration-ecosystem | class:B | ZN-INT-IDD-001 §15 — subscribers a connector in UAT may change. Identifiers are HMACs; last4 is for display only.';

-- ─── Rate policies (§9) ──────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.connector_rate_policies (
    rate_policy_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    policy_name           VARCHAR(120) NOT NULL,
    -- CONNECTOR: one budget for the whole connector. SUBSCRIBER: one budget per
    -- subscriber the call targets.
    scope                 VARCHAR(20)  NOT NULL CHECK (scope IN ('CONNECTOR','SUBSCRIBER')),
    -- Which calls count. Effect classes are the provider catalogue's (READ,
    -- BATCH_SUBMIT, MUTATE_IRREVERSIBLE, …); ANY_WRITE matches every mutating one.
    applies_to            TEXT[]       NOT NULL CHECK (cardinality(applies_to) > 0),
    max_requests          INT          NOT NULL CHECK (max_requests > 0),
    window_seconds        INT          NOT NULL CHECK (window_seconds > 0),
    -- Minimum spacing between two calls in the same bucket; 0 = none.
    min_interval_seconds  INT          NOT NULL DEFAULT 0 CHECK (min_interval_seconds >= 0),
    -- Provenance of the number: who said so, and when.
    source_reference      VARCHAR(300) NOT NULL,
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL,
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'CONSOLE',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_connector_rate_policy_name
    ON integration.connector_rate_policies (connector_id, policy_name)
    WHERE is_active;

COMMENT ON TABLE integration.connector_rate_policies IS
    'owner:integration-ecosystem | class:B | ZN-INT-IDD-001 §9 / INT-API-018 — provider limits as data, enforced before dispatch across all replicas.';

-- Usage is recorded here rather than in process memory, so the limit holds for
-- the service as a whole and not per replica. A row is a reservation taken
-- before the call leaves, under a transaction-scoped advisory lock on the
-- bucket, so two replicas cannot both take the last slot.
--
-- Keyed by (connector, policy name), not policy id: re-applying a provider's
-- policy file replaces the policy rows, and that must not reset the budget a
-- subscriber has already spent.
CREATE TABLE IF NOT EXISTS integration.rate_policy_usage (
    usage_id              BIGSERIAL    PRIMARY KEY,
    tenant_id             UUID         NOT NULL,
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    policy_name           VARCHAR(120) NOT NULL,
    -- connector_id for CONNECTOR scope; the subscriber HMAC for SUBSCRIBER scope.
    bucket_key            VARCHAR(100) NOT NULL,
    used_at               TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    correlation_id        VARCHAR(255)
);

CREATE INDEX IF NOT EXISTS idx_rate_policy_usage_bucket
    ON integration.rate_policy_usage (connector_id, policy_name, bucket_key, used_at DESC);

CREATE INDEX IF NOT EXISTS idx_rate_policy_usage_prune
    ON integration.rate_policy_usage (connector_id, policy_name, used_at);

COMMENT ON TABLE integration.rate_policy_usage IS
    'owner:integration-ecosystem | class:C | Rebuildable counter for connector_rate_policies; rows older than the longest window are pruned.';

-- ─── Brand authorizations (§3) ───────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.connector_brand_authorizations (
    brand_authorization_id UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    -- The sub-brand allowed to provision through this (parent brand's) connector.
    brand_id              UUID         NOT NULL,
    -- The carrier's approval, e.g. T-Mobile Third-Party Reseller application id.
    authorization_reference VARCHAR(200) NOT NULL,
    authorized_on         DATE         NOT NULL,
    expires_on            DATE,
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL,
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'CONSOLE',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_connector_brand_authorization
    ON integration.connector_brand_authorizations (connector_id, brand_id)
    WHERE is_active;

COMMENT ON TABLE integration.connector_brand_authorizations IS
    'owner:integration-ecosystem | class:B | ZN-INT-IDD-001 §3 — sub-brands authorised (by the carrier) to provision through a parent brand''s connector.';
