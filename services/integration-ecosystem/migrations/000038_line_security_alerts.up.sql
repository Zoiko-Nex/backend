-- Customer alerts for port-out and SIM-change requests (D08, backend #196;
-- 47 CFR 64.2010(h) and 52.37). An alert is queued when a request is received,
-- before the carrier acts, and sent once to the line through the carrier's
-- admin SMS. A duplicate is visible to the customer, so an alert is never
-- resent: one with no known outcome is finished as UNKNOWN and opens an
-- incident.
--
-- msisdn and iccid are kept only while an alert waits to be sent; finishing it
-- clears them (chk_line_alert_identifiers), leaving the last four digits.

CREATE TABLE IF NOT EXISTS integration.line_alert_settings (
    connector_id          UUID          PRIMARY KEY,
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    service_grade         VARCHAR(50)   NOT NULL,
    language              VARCHAR(10)   NOT NULL,
    port_out_message      VARCHAR(1300) NOT NULL,
    sim_change_message    VARCHAR(1300) NOT NULL,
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
    CONSTRAINT chk_line_alert_settings_text CHECK (
        btrim(service_grade) <> '' AND btrim(language) <> ''
        AND position('{last4}' IN port_out_message) > 0 AND position('{last4}' IN sim_change_message) > 0)
);

CREATE INDEX IF NOT EXISTS idx_line_alert_settings_tenant ON integration.line_alert_settings (tenant_id);

COMMENT ON TABLE integration.line_alert_settings IS
    'owner:integration-ecosystem | class:B | data_residency:required';

CREATE TABLE IF NOT EXISTS integration.line_alerts (
    alert_id              UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    connector_id          UUID          NOT NULL,
    request_type          VARCHAR(20)   NOT NULL,
    source_ref            VARCHAR(255)  NOT NULL,
    decision              VARCHAR(50),
    msisdn                VARCHAR(15),
    iccid                 VARCHAR(22),
    msisdn_last4          VARCHAR(4)    NOT NULL,
    invocation_id         UUID,
    detail                VARCHAR(500),
    sent_at               TIMESTAMP WITH TIME ZONE,
    overdue_raised        BOOLEAN       NOT NULL DEFAULT FALSE,
    country_code          CHAR(2)       NOT NULL DEFAULT 'US',
    jurisdiction_code     VARCHAR(50)   NOT NULL DEFAULT 'US',
    data_residency_region VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    status                VARCHAR(20)   NOT NULL DEFAULT 'PENDING',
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
    CONSTRAINT chk_line_alert_type CHECK (request_type IN ('PORT_OUT','SIM_CHANGE')),
    CONSTRAINT chk_line_alert_status CHECK (status IN ('PENDING','SENDING','SENT','FAILED','UNKNOWN')),
    CONSTRAINT chk_line_alert_identifiers CHECK (
        (status IN ('PENDING','SENDING') AND msisdn IS NOT NULL AND iccid IS NOT NULL)
        OR (status IN ('SENT','FAILED','UNKNOWN') AND msisdn IS NULL AND iccid IS NULL)),
    CONSTRAINT uq_line_alert_source UNIQUE (connector_id, request_type, source_ref)
);

CREATE INDEX IF NOT EXISTS idx_line_alerts_open
    ON integration.line_alerts (status, created_at) WHERE status IN ('PENDING','SENDING');
CREATE INDEX IF NOT EXISTS idx_line_alerts_tenant
    ON integration.line_alerts (tenant_id, created_at DESC);

COMMENT ON TABLE integration.line_alerts IS
    'owner:integration-ecosystem | class:B | data_residency:required';
