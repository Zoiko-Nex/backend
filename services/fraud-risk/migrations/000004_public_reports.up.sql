-- Public fraud reports (closure item 37; 47 CFR 64.2010(h) and 52.37): a free
-- form per brand. A report opens a fraud case. The reporter's name, phone and
-- email, and the number concerned, are in the personal data vault, never here.

CREATE TABLE fraud.report_forms (
    form_id     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   UUID        NOT NULL,
    brand_id    UUID        NOT NULL,
    brand_name  TEXT        NOT NULL,
    help_phone  TEXT        NOT NULL DEFAULT '',
    help_email  TEXT        NOT NULL DEFAULT '',
    enabled     BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by  TEXT        NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by  TEXT        NOT NULL,
    UNIQUE (tenant_id, brand_id),
    CONSTRAINT chk_report_form_help CHECK (NOT enabled OR help_phone <> '' OR help_email <> '')
);

CREATE TABLE fraud.reports (
    fraud_case_id      UUID        PRIMARY KEY REFERENCES fraud.cases (fraud_case_id),
    tenant_id          UUID        NOT NULL,
    form_id            UUID        NOT NULL REFERENCES fraud.report_forms (form_id),
    -- Made by the browser, so a second press of Send is not a second report. It
    -- is also the subject the vault keeps the details under.
    submission_id      UUID        NOT NULL UNIQUE,
    reference          TEXT        NOT NULL UNIQUE,
    kind               TEXT        NOT NULL CHECK (kind IN ('SIM_CHANGE','PORT_OUT','ACCOUNT_ACCESS','PAYMENT','IDENTITY')),
    happened_on        DATE,
    contact_token      UUID        NOT NULL,
    line_token         UUID,
    documents_wanted   BOOLEAN     NOT NULL DEFAULT FALSE,
    documents_given_at TIMESTAMPTZ,
    documents_given_by TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_fraud_reports_tenant ON fraud.reports (tenant_id, created_at);

-- Who opened a reporter's details, written before they are shown.
CREATE TABLE fraud.report_contact_views (
    view_id       UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     UUID        NOT NULL,
    fraud_case_id UUID        NOT NULL REFERENCES fraud.reports (fraud_case_id),
    viewed_by     TEXT        NOT NULL,
    viewed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_fraud_report_views_case ON fraud.report_contact_views (fraud_case_id);
