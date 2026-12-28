-- Messages to customers (closure items #20 and #21): each brand's sender and
-- wording, and a log of what was sent.

-- One brand's sender. Nothing is sent until the brand has proved that it reads
-- the reply address.
CREATE TABLE IF NOT EXISTS customer.message_settings (
    tenant_id               UUID         NOT NULL,
    brand_id                UUID         NOT NULL,
    sender_name             VARCHAR(100) NOT NULL CHECK (sender_name <> ''),
    reply_address           VARCHAR(254) NOT NULL CHECK (reply_address <> ''),
    send_from_reply_address BOOLEAN      NOT NULL DEFAULT FALSE,
    locale                  VARCHAR(35)  NOT NULL,
    second_person_required  BOOLEAN      NOT NULL DEFAULT TRUE,
    verified_at             TIMESTAMPTZ,
    verified_by             VARCHAR(255) NOT NULL DEFAULT '',
    code_hash               VARCHAR(255) NOT NULL DEFAULT '',
    code_sent_at            TIMESTAMPTZ,
    code_attempts           INT          NOT NULL DEFAULT 0,
    updated_by              VARCHAR(255) NOT NULL CHECK (updated_by <> ''),
    reason                  TEXT         NOT NULL CHECK (reason <> ''),
    evidence_id             VARCHAR(255) NOT NULL CHECK (evidence_id <> ''),
    version                 INT          NOT NULL DEFAULT 1,
    created_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, brand_id)
);
COMMENT ON TABLE customer.message_settings IS 'owner:customer-account | class:B | data_residency:required';

-- One version of one brand's wording. Wording never changes: an edit is a new
-- version, so the log can always show what a customer was told.
CREATE TABLE IF NOT EXISTS customer.message_templates (
    template_id      UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        UUID         NOT NULL,
    brand_id         UUID         NOT NULL,
    kind             VARCHAR(50)  NOT NULL,
    channel          VARCHAR(20)  NOT NULL CHECK (channel IN ('EMAIL')),
    locale           VARCHAR(35)  NOT NULL,
    template_version INT          NOT NULL CHECK (template_version > 0),
    subject          VARCHAR(150) NOT NULL CHECK (subject <> ''),
    body             TEXT         NOT NULL CHECK (body <> ''),
    status           VARCHAR(20)  NOT NULL DEFAULT 'DRAFT'
                         CHECK (status IN ('DRAFT','APPROVED','REPLACED','REJECTED','WITHDRAWN')),
    created_by       VARCHAR(255) NOT NULL CHECK (created_by <> ''),
    tested_by        VARCHAR(255) NOT NULL DEFAULT '',
    tested_at        TIMESTAMPTZ,
    decided_by       VARCHAR(255) NOT NULL DEFAULT '',
    decided_at       TIMESTAMPTZ,
    decision_note    TEXT         NOT NULL DEFAULT '',
    evidence_id      VARCHAR(255) NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, brand_id, kind, channel, locale, template_version),
    CHECK (status = 'DRAFT' OR (decided_by <> '' AND evidence_id <> '')),
    CHECK (status NOT IN ('APPROVED','REPLACED','WITHDRAWN') OR tested_at IS NOT NULL)
);
COMMENT ON TABLE customer.message_templates IS 'owner:customer-account | class:B | data_residency:required';
-- One wording in force.
CREATE UNIQUE INDEX IF NOT EXISTS uq_message_template_in_force
    ON customer.message_templates (tenant_id, brand_id, kind, channel, locale) WHERE status = 'APPROVED';

CREATE OR REPLACE FUNCTION customer.message_template_wording_fixed() RETURNS TRIGGER AS $$
BEGIN
    IF (NEW.tenant_id, NEW.brand_id, NEW.kind, NEW.channel, NEW.locale, NEW.template_version, NEW.subject, NEW.body, NEW.created_by)
        IS DISTINCT FROM
       (OLD.tenant_id, OLD.brand_id, OLD.kind, OLD.channel, OLD.locale, OLD.template_version, OLD.subject, OLD.body, OLD.created_by) THEN
        RAISE EXCEPTION 'the wording of message template % is fixed: add a new version', OLD.template_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_message_template_wording_fixed BEFORE UPDATE ON customer.message_templates
    FOR EACH ROW EXECUTE FUNCTION customer.message_template_wording_fixed();

-- One message. reference names the fact it is about, so the same fact asked for
-- twice is one message. ACCEPTED means the mail server took it, not that it
-- reached the customer.
CREATE TABLE IF NOT EXISTS customer.messages (
    message_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          UUID         NOT NULL,
    brand_id           UUID         NOT NULL,
    account_id         UUID         NOT NULL REFERENCES customer.accounts (account_id) ON DELETE RESTRICT,
    customer_id        UUID         NOT NULL REFERENCES customer.customers (customer_id) ON DELETE RESTRICT,
    kind               VARCHAR(50)  NOT NULL,
    channel            VARCHAR(20)  NOT NULL CHECK (channel IN ('EMAIL')),
    reference          VARCHAR(255) NOT NULL CHECK (reference <> ''),
    requested_by       VARCHAR(255) NOT NULL CHECK (requested_by <> ''),
    facts              JSONB        NOT NULL,
    status             VARCHAR(20)  NOT NULL
                           CHECK (status IN ('QUEUED','SENDING','ACCEPTED','FAILED','UNKNOWN','NOT_SENT')),
    reason             VARCHAR(50)  NOT NULL DEFAULT '',
    template_id        UUID         REFERENCES customer.message_templates (template_id) ON DELETE RESTRICT,
    sender_name        VARCHAR(100) NOT NULL DEFAULT '',
    masked_recipient   VARCHAR(255) NOT NULL DEFAULT '',
    provider_reference VARCHAR(255) NOT NULL DEFAULT '',
    attempts           INT          NOT NULL DEFAULT 0, -- since it was last queued by a person or an event
    next_attempt_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    claimed_at         TIMESTAMPTZ,
    accepted_at        TIMESTAMPTZ,
    resent_by          VARCHAR(255) NOT NULL DEFAULT '',
    resend_reason      TEXT         NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, reference),
    CHECK (status <> 'ACCEPTED' OR (accepted_at IS NOT NULL AND template_id IS NOT NULL)),
    CHECK (status NOT IN ('FAILED','UNKNOWN','NOT_SENT') OR reason <> '')
);
COMMENT ON TABLE customer.messages IS 'owner:customer-account | class:A | data_residency:required';
COMMENT ON COLUMN customer.messages.provider_reference IS 'The Message-ID header of the last attempt. Mail servers give no other reference that lasts.';
CREATE INDEX IF NOT EXISTS idx_messages_due ON customer.messages (next_attempt_at) WHERE status = 'QUEUED';
CREATE INDEX IF NOT EXISTS idx_messages_sending ON customer.messages (claimed_at) WHERE status = 'SENDING';
CREATE INDEX IF NOT EXISTS idx_messages_account ON customer.messages (tenant_id, account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_messages_brand ON customer.messages (tenant_id, brand_id, created_at DESC);

-- Every try, including the ones that failed.
CREATE TABLE IF NOT EXISTS customer.message_attempts (
    attempt_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          UUID         NOT NULL,
    message_id         UUID         NOT NULL REFERENCES customer.messages (message_id) ON DELETE RESTRICT,
    template_id        UUID         REFERENCES customer.message_templates (template_id) ON DELETE RESTRICT,
    masked_recipient   VARCHAR(255) NOT NULL DEFAULT '',
    provider_reference VARCHAR(255) NOT NULL DEFAULT '',
    outcome            VARCHAR(20)  NOT NULL CHECK (outcome IN ('ACCEPTED','RETRY','FAILED','UNKNOWN','NOT_SENT')),
    reason             VARCHAR(50)  NOT NULL DEFAULT '',
    resent_by          VARCHAR(255) NOT NULL DEFAULT '',
    resend_reason      TEXT         NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE customer.message_attempts IS 'owner:customer-account | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_message_attempts_message ON customer.message_attempts (tenant_id, message_id, created_at);
