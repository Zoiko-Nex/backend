-- On-call alerts (closure item 32, test T19): who is on duty, who is told when
-- an incident opens, whether each message arrived, and who is told next when
-- nobody takes the incident.
--
-- A page is acknowledged by taking the incident (OPEN -> INVESTIGATING), so
-- there is one record of who has it. Off for a tenant until it switches it on.

CREATE TABLE IF NOT EXISTS integration.oncall_settings (
    tenant_id             UUID          PRIMARY KEY,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    enabled               BOOLEAN       NOT NULL DEFAULT FALSE,
    enabled_at            TIMESTAMP WITH TIME ZONE,
    team_name             VARCHAR(60)   NOT NULL,
    page_severities       TEXT[]        NOT NULL,
    ack_minutes           INT           NOT NULL,
    recovery_contact_id   UUID,
    reason                VARCHAR(500)  NOT NULL,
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
    CONSTRAINT chk_oncall_settings CHECK (
        ack_minutes BETWEEN 2 AND 60 AND 'P1' = ANY(page_severities)
        AND page_severities <@ ARRAY['P1','P2','P3','P4'] AND (NOT enabled OR enabled_at IS NOT NULL))
);
COMMENT ON TABLE integration.oncall_settings IS
    'owner:integration-ecosystem | class:B | data_residency:required';

-- Staff who can be on duty. A phone or email is used only after its owner
-- typed back the code sent to it. Removing a person clears both.
CREATE TABLE IF NOT EXISTS integration.oncall_contacts (
    contact_id            UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    name                  VARCHAR(100)  NOT NULL,
    phone                 VARCHAR(16)   NOT NULL DEFAULT '',
    email                 VARCHAR(254)  NOT NULL DEFAULT '',
    phone_confirmed_at    TIMESTAMP WITH TIME ZONE,
    email_confirmed_at    TIMESTAMP WITH TIME ZONE,
    code_channel          VARCHAR(10),
    code_hash             VARCHAR(64),
    code_sent_at          TIMESTAMP WITH TIME ZONE,
    code_attempts         INT           NOT NULL DEFAULT 0,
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
    CONSTRAINT chk_oncall_contact CHECK (
        (deleted_at IS NOT NULL AND phone = '' AND email = '')
        OR (deleted_at IS NULL AND (phone <> '' OR email <> ''))),
    CONSTRAINT chk_oncall_contact_code CHECK (code_channel IS NULL OR code_channel IN ('SMS','EMAIL'))
);
CREATE INDEX IF NOT EXISTS idx_oncall_contacts_tenant ON integration.oncall_contacts (tenant_id) WHERE deleted_at IS NULL;
COMMENT ON TABLE integration.oncall_contacts IS
    'owner:integration-ecosystem | class:B | data_residency:required | pii:STAFF CONTACT';

-- Level 1 is told first; 2 and 3 when the one before does not take it.
CREATE TABLE IF NOT EXISTS integration.oncall_shifts (
    shift_id              UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    level                 SMALLINT      NOT NULL,
    contact_id            UUID          NOT NULL REFERENCES integration.oncall_contacts (contact_id),
    starts_at             TIMESTAMP WITH TIME ZONE NOT NULL,
    ends_at               TIMESTAMP WITH TIME ZONE NOT NULL,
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
    CONSTRAINT chk_oncall_shift CHECK (level BETWEEN 1 AND 3 AND ends_at > starts_at)
);
CREATE INDEX IF NOT EXISTS idx_oncall_shifts_time ON integration.oncall_shifts (tenant_id, level, ends_at) WHERE deleted_at IS NULL;
COMMENT ON TABLE integration.oncall_shifts IS
    'owner:integration-ecosystem | class:B | data_residency:required';

CREATE TABLE IF NOT EXISTS integration.oncall_pages (
    page_id               UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    incident_id           UUID          NOT NULL UNIQUE,
    step                  INT           NOT NULL DEFAULT 0,
    next_at               TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    acknowledged_by       VARCHAR(255),
    acknowledged_at       TIMESTAMP WITH TIME ZONE,
    country_code          CHAR(2)       NOT NULL DEFAULT 'US',
    jurisdiction_code     VARCHAR(50)   NOT NULL DEFAULT 'US',
    data_residency_region VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    status                VARCHAR(20)   NOT NULL DEFAULT 'PAGING',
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
    CONSTRAINT chk_oncall_page_status CHECK (status IN ('PAGING','ACKNOWLEDGED'))
);
CREATE INDEX IF NOT EXISTS idx_oncall_pages_due ON integration.oncall_pages (next_at) WHERE status = 'PAGING';
COMMENT ON TABLE integration.oncall_pages IS
    'owner:integration-ecosystem | class:B | data_residency:required';

-- One message to one person. SENT: the carrier or mail server took it; neither
-- says whether it arrived.
CREATE TABLE IF NOT EXISTS integration.oncall_messages (
    message_id            UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    page_id               UUID          NOT NULL REFERENCES integration.oncall_pages (page_id),
    step                  INT           NOT NULL,
    contact_id            UUID          NOT NULL REFERENCES integration.oncall_contacts (contact_id),
    channel               VARCHAR(10)   NOT NULL,
    provider_ref          VARCHAR(64),
    detail                VARCHAR(500),
    sent_at               TIMESTAMP WITH TIME ZONE,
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
    CONSTRAINT chk_oncall_message CHECK (channel IN ('SMS','EMAIL')
        AND status IN ('PENDING','SENDING','SENT','FAILED','UNKNOWN')),
    CONSTRAINT uq_oncall_message UNIQUE (page_id, step, contact_id, channel)
);
CREATE INDEX IF NOT EXISTS idx_oncall_messages_open ON integration.oncall_messages (status, updated_at)
    WHERE status IN ('PENDING','SENDING');
COMMENT ON TABLE integration.oncall_messages IS
    'owner:integration-ecosystem | class:B | data_residency:required';

-- When the checker last ran. One row for the deployment, not per tenant.
CREATE TABLE IF NOT EXISTS integration.oncall_heartbeat (
    singleton             BOOLEAN       PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    last_run_at           TIMESTAMP WITH TIME ZONE NOT NULL
);
COMMENT ON TABLE integration.oncall_heartbeat IS
    'owner:integration-ecosystem | class:C | data_residency:not-required';
