-- Manual changes made directly in a provider's portal (MVNO-C business flows
-- section 6): allowed only as an approved incident or operational exception.
-- Each records the actor, reason, operation and the incident it falls under.
-- ZoikoNex then re-reads the line from the provider and reconciles; until it
-- has, automated writes to that line are refused, so ZoikoNex never acts on a
-- line state someone else changed behind it.
--
-- The line is kept as keyed hashes and last four digits (as callbacks are),
-- never as the full number.

CREATE TABLE IF NOT EXISTS integration.manual_provider_changes (
    change_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               UUID         NOT NULL,
    brand_id                UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    connector_id            UUID         NOT NULL,
    msisdn_hmac             CHAR(64),
    msisdn_last4            VARCHAR(4),
    iccid_hmac              CHAR(64),
    iccid_last4             VARCHAR(4),
    operation               VARCHAR(30)  NOT NULL,
    incident_reference      VARCHAR(200) NOT NULL,
    reason                  VARCHAR(2000) NOT NULL,
    performed_by            VARCHAR(255) NOT NULL,
    performed_at            TIMESTAMP WITH TIME ZONE NOT NULL,
    reconciled_at           TIMESTAMP WITH TIME ZONE,
    reconciled_by           VARCHAR(255),
    carrier_state           VARCHAR(30),
    carrier_plan_reference  VARCHAR(100),
    reconcile_invocation_id UUID,
    country_code            CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code       VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region   VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                  VARCHAR(20)  NOT NULL DEFAULT 'OPEN',
    version                 INT          NOT NULL DEFAULT 1,
    created_at              TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by              VARCHAR(255) NOT NULL,
    updated_at              TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by              VARCHAR(255),
    deleted_at              TIMESTAMP WITH TIME ZONE,
    deleted_by              VARCHAR(255),
    correlation_id          VARCHAR(255),
    causation_id            VARCHAR(255),
    source_system           VARCHAR(100),
    trace_id                VARCHAR(255),
    evidence_id             VARCHAR(255),
    CONSTRAINT chk_manual_change_status CHECK (status IN ('OPEN','RECONCILED')),
    CONSTRAINT chk_manual_change_operation CHECK (operation IN
        ('SUSPEND','RESTORE','DEACTIVATE','REACTIVATE','PLAN_CHANGE','SIM_CHANGE','MSISDN_CHANGE',
         'FEATURE_CHANGE','PORT','OTHER')),
    CONSTRAINT chk_manual_change_line CHECK (msisdn_hmac IS NOT NULL OR iccid_hmac IS NOT NULL),
    CONSTRAINT chk_manual_change_text CHECK (btrim(incident_reference) <> '' AND btrim(reason) <> '' AND btrim(performed_by) <> ''),
    CONSTRAINT chk_manual_change_reconciled CHECK (
        (status = 'OPEN' AND reconciled_at IS NULL)
        OR (status = 'RECONCILED' AND reconciled_at IS NOT NULL AND reconciled_by IS NOT NULL AND carrier_state IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_manual_changes_open_msisdn
    ON integration.manual_provider_changes (connector_id, msisdn_hmac) WHERE status = 'OPEN' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_manual_changes_open_iccid
    ON integration.manual_provider_changes (connector_id, iccid_hmac) WHERE status = 'OPEN' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_manual_changes_tenant
    ON integration.manual_provider_changes (tenant_id, status, created_at DESC);

COMMENT ON TABLE integration.manual_provider_changes IS
    'owner:integration-ecosystem | class:B | data_residency:required';
