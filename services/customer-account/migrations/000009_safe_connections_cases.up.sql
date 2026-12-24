-- Safe Connections line separation cases (47 CFR Part 64 Subpart II;
-- directive ZN-PC-004-F, 24 Dec 2026). Restricted: read and written only with
-- customer:safe-connections:manage; never published as events.
--
-- No raw personal data (ZN-ADR-013): no names, contact details or documents.
-- The checklist records whether each element of a complete request
-- (64.6401(a)) was provided. Submitted detail (the checklist, the contact
-- method and language, and the lines) is disposed of 90 days after receipt
-- (64.6401(d)); the verification record (status, dates, authentication result,
-- outcome) stays (64.6401(d)(3)).
CREATE TABLE IF NOT EXISTS customer.safe_connections_cases (
    case_id                       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                     UUID         NOT NULL,
    brand_id                      UUID,
    account_id                    UUID,
    relief_requested              BOOLEAN,
    names_provided                BOOLEAN,
    contact_method                VARCHAR(20),
    contact_language              VARCHAR(35),
    represented                   BOOLEAN,
    representative_info_provided  BOOLEAN,
    in_care_affidavit             BOOLEAN,
    evidence_type                 VARCHAR(40),
    auth_status                   VARCHAR(20)  NOT NULL DEFAULT 'PENDING',
    auth_method                   VARCHAR(40),
    received_at                   TIMESTAMP WITH TIME ZONE NOT NULL,
    completed_at                  TIMESTAMP WITH TIME ZONE,
    due_at                        TIMESTAMP WITH TIME ZONE NOT NULL,
    submission_notice_at          TIMESTAMP WITH TIME ZONE,
    outcome_notice_at             TIMESTAMP WITH TIME ZONE,
    formal_notice_date_at         TIMESTAMP WITH TIME ZONE,
    closed_at                     TIMESTAMP WITH TIME ZONE,
    close_reason                  VARCHAR(40),
    alternatives_offered          BOOLEAN      NOT NULL DEFAULT FALSE,
    dispose_after                 TIMESTAMP WITH TIME ZONE NOT NULL,
    disposed_at                   TIMESTAMP WITH TIME ZONE,
    handled_by                    VARCHAR(255) NOT NULL,
    country_code                  CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code             VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region         VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                        VARCHAR(20)  NOT NULL DEFAULT 'RECEIVED',
    version                       INT          NOT NULL DEFAULT 1,
    created_at                    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by                    VARCHAR(255),
    updated_at                    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by                    VARCHAR(255),
    deleted_at                    TIMESTAMP WITH TIME ZONE,
    deleted_by                    VARCHAR(255),
    correlation_id                VARCHAR(255),
    causation_id                  VARCHAR(255),
    source_system                 VARCHAR(100),
    trace_id                      VARCHAR(255),
    evidence_id                   VARCHAR(255),
    CONSTRAINT chk_sc_case_status CHECK (status IN ('RECEIVED','COMPLETE','SEPARATED','NOT_FEASIBLE','REJECTED','WITHDRAWN')),
    CONSTRAINT chk_sc_case_auth   CHECK (auth_status IN ('PENDING','VERIFIED','FAILED')),
    CONSTRAINT chk_sc_case_closed CHECK ((status IN ('RECEIVED','COMPLETE')) = (closed_at IS NULL)),
    CONSTRAINT chk_sc_case_done   CHECK (status <> 'COMPLETE' OR completed_at IS NOT NULL),
    -- Disposed detail is gone, not hidden.
    CONSTRAINT chk_sc_case_disposed CHECK (disposed_at IS NULL OR (relief_requested IS NULL AND names_provided IS NULL
        AND contact_method IS NULL AND contact_language IS NULL AND represented IS NULL
        AND representative_info_provided IS NULL AND in_care_affidavit IS NULL AND evidence_type IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_sc_cases_open
    ON customer.safe_connections_cases (tenant_id, due_at) WHERE closed_at IS NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sc_cases_dispose
    ON customer.safe_connections_cases (dispose_after) WHERE disposed_at IS NULL;

-- The numbers a request names and in what role. Deleted at disposal.
CREATE TABLE IF NOT EXISTS customer.safe_connections_case_lines (
    case_id                UUID         NOT NULL REFERENCES customer.safe_connections_cases (case_id),
    tenant_id              UUID         NOT NULL,
    msisdn                 VARCHAR(15)  NOT NULL,
    role                   VARCHAR(20)  NOT NULL,
    protection_id          UUID,
    brand_id               UUID,
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    PRIMARY KEY (case_id, msisdn),
    CONSTRAINT chk_sc_line_role CHECK (role IN ('SURVIVOR','IN_CARE','ABUSER'))
);

COMMENT ON TABLE customer.safe_connections_cases IS
    'owner:customer-account | class:B | data_residency:required | restricted:safe-connections';
COMMENT ON TABLE customer.safe_connections_case_lines IS
    'owner:customer-account | class:B | data_residency:required | restricted:safe-connections';
