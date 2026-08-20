-- INT-EXT-002: the seven entities whose handlers existed but had no table.
--
-- ext_handlers.go served all of these from hardcoded literals. Migrations
-- 000009 and 000010 created tables for the rest of the INT-EXT surface and
-- stopped short of these, so they were the last place the integration console
-- could still show invented data as if it were live.
--
-- Every table follows the mandatory baseline (CLAUDE.md §6): tenant_id on every
-- row, soft-delete columns, and the correlation/audit fields. Class B —
-- operational truth, state-machine controlled, soft delete only (§7).

BEGIN;

-- ─── Roaming (TAP3 / NRTRDE) batches ─────────────────────────────────────────
-- control_total is money: integer minor units, never a float (§16).
CREATE TABLE IF NOT EXISTS integration.roaming_batches (
    batch_id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               UUID NOT NULL,
    brand_id                UUID,
    partner_name            VARCHAR(120) NOT NULL,
    file_type               VARCHAR(30)  NOT NULL,
    file_name               VARCHAR(255) NOT NULL,
    sequence_number         INT          NOT NULL,
    expected_records        BIGINT       NOT NULL DEFAULT 0,
    actual_records          BIGINT       NOT NULL DEFAULT 0,
    control_total_minor_units BIGINT     NOT NULL DEFAULT 0,
    currency_code           CHAR(3),
    state                   VARCHAR(30)  NOT NULL DEFAULT 'RECEIVED',
    timeliness_breach       BOOLEAN      NOT NULL DEFAULT FALSE,
    received_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    processed_at            TIMESTAMPTZ,
    correlation_id          VARCHAR(64),
    evidence_id             VARCHAR(64),
    created_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at              TIMESTAMPTZ,
    -- A partner cannot send the same file type and sequence twice; duplicate
    -- submission is the normal failure here, so the constraint catches it
    -- rather than the pipeline double-billing a roaming period.
    CONSTRAINT roaming_batches_seq_unique UNIQUE (tenant_id, partner_name, file_type, sequence_number)
);
CREATE INDEX IF NOT EXISTS idx_roaming_batches_tenant ON integration.roaming_batches (tenant_id, received_at DESC);

-- ─── eSIM profiles (GSMA SGP.22) ─────────────────────────────────────────────
-- activation_code_ref and matching_id_ref are REFERENCES, never the secrets
-- themselves: an activation code is bearer material and must not sit in a
-- readable table (§15).
CREATE TABLE IF NOT EXISTS integration.esim_profiles (
    profile_id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id            UUID NOT NULL,
    brand_id             UUID,
    iccid                VARCHAR(22) NOT NULL,
    profile_type         VARCHAR(30) NOT NULL,
    rsp_spec_version     VARCHAR(20) NOT NULL DEFAULT 'SGP.22 v2.3',
    state                VARCHAR(30) NOT NULL DEFAULT 'AVAILABLE',
    activation_code_ref  VARCHAR(120),
    matching_id_ref      VARCHAR(120),
    correlation_id       VARCHAR(64),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at           TIMESTAMPTZ,
    CONSTRAINT esim_profiles_iccid_unique UNIQUE (tenant_id, iccid)
);
CREATE INDEX IF NOT EXISTS idx_esim_profiles_tenant ON integration.esim_profiles (tenant_id, state);

-- ─── Number portability requests ─────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS integration.portability_requests (
    request_id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           UUID NOT NULL,
    brand_id            UUID,
    jurisdiction_code   VARCHAR(20) NOT NULL,
    msisdn              VARCHAR(20) NOT NULL,
    donor_operator      VARCHAR(120) NOT NULL,
    recipient_operator  VARCHAR(120) NOT NULL,
    status              VARCHAR(30) NOT NULL DEFAULT 'REQUESTED',
    rejection_reason    TEXT,
    requested_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at        TIMESTAMPTZ,
    correlation_id      VARCHAR(64),
    evidence_id         VARCHAR(64),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_portability_tenant ON integration.portability_requests (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_portability_msisdn ON integration.portability_requests (tenant_id, msisdn);

-- ─── AS2 exchanges ───────────────────────────────────────────────────────────
-- is_financial drives retention and evidence duty, so it is a column rather
-- than something inferred from the payload later.
CREATE TABLE IF NOT EXISTS integration.as2_exchanges (
    exchange_id       UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         UUID NOT NULL,
    as2_partner_id    UUID NOT NULL REFERENCES integration.as2_partners (as2_partner_id),
    message_id        VARCHAR(255) NOT NULL,
    direction         VARCHAR(10) NOT NULL,
    payload_ref       VARCHAR(500),
    is_signed         BOOLEAN NOT NULL DEFAULT FALSE,
    is_encrypted      BOOLEAN NOT NULL DEFAULT FALSE,
    is_financial      BOOLEAN NOT NULL DEFAULT FALSE,
    mdn_mode          VARCHAR(20),
    mdn_status        VARCHAR(30),
    mdn_received_at   TIMESTAMPTZ,
    evidence_ref      VARCHAR(64),
    correlation_id    VARCHAR(64),
    sent_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ,
    -- AS2 message ids are unique per partner by protocol; enforcing it makes a
    -- replayed message a constraint violation rather than a duplicate exchange.
    CONSTRAINT as2_exchanges_msgid_unique UNIQUE (tenant_id, as2_partner_id, message_id)
);
CREATE INDEX IF NOT EXISTS idx_as2_exchanges_tenant ON integration.as2_exchanges (tenant_id, sent_at DESC);

-- ─── AS2 certificates ────────────────────────────────────────────────────────
-- alert_days is how far ahead expiry is warned about. An AS2 certificate
-- expiring unnoticed silently stops financial file exchange, which is why the
-- warning window is stored per certificate rather than assumed globally.
CREATE TABLE IF NOT EXISTS integration.as2_certificates (
    cert_id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       UUID NOT NULL,
    as2_partner_id  UUID REFERENCES integration.as2_partners (as2_partner_id),
    serial_number   VARCHAR(120) NOT NULL,
    subject         VARCHAR(500) NOT NULL,
    issuer          VARCHAR(500) NOT NULL,
    not_before      TIMESTAMPTZ NOT NULL,
    not_after       TIMESTAMPTZ NOT NULL,
    alert_days      INT NOT NULL DEFAULT 30,
    is_revoked      BOOLEAN NOT NULL DEFAULT FALSE,
    revoked_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT as2_certificates_serial_unique UNIQUE (tenant_id, serial_number)
);
CREATE INDEX IF NOT EXISTS idx_as2_certs_expiry ON integration.as2_certificates (tenant_id, not_after);

-- ─── Interface Definition Documents ──────────────────────────────────────────
CREATE TABLE IF NOT EXISTS integration.idds (
    idd_id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       UUID NOT NULL,
    connector_id    UUID REFERENCES integration.connectors (connector_id),
    idd_reference   VARCHAR(80) NOT NULL,
    title           VARCHAR(255) NOT NULL,
    provider_name   VARCHAR(120),
    connector_type  VARCHAR(60),
    idd_version     VARCHAR(40) NOT NULL,
    standard_ref    VARCHAR(120),
    schema_version  VARCHAR(40),
    is_certified    BOOLEAN NOT NULL DEFAULT FALSE,
    certified_at    TIMESTAMPTZ,
    status          VARCHAR(30) NOT NULL DEFAULT 'DRAFT',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT idds_reference_unique UNIQUE (tenant_id, idd_reference, idd_version)
);
CREATE INDEX IF NOT EXISTS idx_idds_tenant ON integration.idds (tenant_id, status);

-- ─── Telecom gateway sessions (SMPP binds and similar) ───────────────────────
CREATE TABLE IF NOT EXISTS integration.telecom_gateway_sessions (
    session_id      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    gateway_id      UUID NOT NULL REFERENCES integration.telecom_gateways (gateway_id),
    tenant_id       UUID NOT NULL,
    provider_name   VARCHAR(120),
    system_id       VARCHAR(120),
    bind_state      VARCHAR(30) NOT NULL DEFAULT 'UNBOUND',
    throughput_tps  INT NOT NULL DEFAULT 0,
    window_size     INT NOT NULL DEFAULT 0,
    is_redundant    BOOLEAN NOT NULL DEFAULT FALSE,
    connected_at    TIMESTAMPTZ,
    disconnected_at TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_gateway_sessions ON integration.telecom_gateway_sessions (tenant_id, gateway_id, connected_at DESC);

COMMIT;
