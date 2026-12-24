-- D08 A3.3 (backend #196): when the SMS alert about a port-out or SIM-change
-- request was not delivered, one email goes to the customer's verified
-- address, with text the brand writes. Kept apart from line_alert_settings so
-- the email can be set up before the carrier's SMS values are known.

CREATE TABLE IF NOT EXISTS integration.line_alert_email_settings (
    connector_id          UUID          PRIMARY KEY,
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    port_out_subject      VARCHAR(800)  NOT NULL,
    port_out_body         VARCHAR(8000) NOT NULL,
    sim_change_subject    VARCHAR(800)  NOT NULL,
    sim_change_body       VARCHAR(8000) NOT NULL,
    country_code          CHAR(2)       NOT NULL DEFAULT 'US',
    jurisdiction_code     VARCHAR(50)   NOT NULL DEFAULT 'US',
    data_residency_region VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    status                VARCHAR(20)   NOT NULL DEFAULT 'ACTIVE',
    version               INT           NOT NULL DEFAULT 1,
    created_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by            VARCHAR(255)  NOT NULL,
    updated_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMP WITH TIME ZONE,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(100),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),
    CONSTRAINT chk_line_alert_email_text CHECK (
        btrim(port_out_subject) <> '' AND btrim(sim_change_subject) <> ''
        AND position('{last4}' IN port_out_body) > 0 AND position('{last4}' IN sim_change_body) > 0)
);

CREATE INDEX IF NOT EXISTS idx_line_alert_email_settings_tenant
    ON integration.line_alert_email_settings (tenant_id);

COMMENT ON TABLE integration.line_alert_email_settings IS
    'owner:integration-ecosystem | class:B | data_residency:required';

-- The email fallback result on the alert. The address itself is not stored;
-- the detail holds it masked.
ALTER TABLE integration.line_alerts
    ADD COLUMN IF NOT EXISTS fallback_status VARCHAR(20),
    ADD COLUMN IF NOT EXISTS fallback_detail VARCHAR(500),
    ADD COLUMN IF NOT EXISTS fallback_at     TIMESTAMP WITH TIME ZONE;

ALTER TABLE integration.line_alerts
    ADD CONSTRAINT chk_line_alert_fallback_status
    CHECK (fallback_status IS NULL OR fallback_status IN ('SENDING','SENT','FAILED','NOT_AVAILABLE'));
