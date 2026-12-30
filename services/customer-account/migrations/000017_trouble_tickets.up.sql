-- Support tickets (closure item 16).
CREATE TABLE IF NOT EXISTS customer.tickets (
    ticket_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    ticket_no              BIGINT       NOT NULL,
    request_key            VARCHAR(255) NOT NULL CHECK (request_key <> ''),
    customer_id            UUID         REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    -- Of another service, checked there when it was linked.
    order_id               UUID,
    line_id                UUID,
    line_label             VARCHAR(30)  NOT NULL DEFAULT '', -- the last digits only
    channel                VARCHAR(20)  NOT NULL CHECK (channel IN ('PHONE','EMAIL','CHAT','WEBSITE','STORE','SOCIAL','LETTER')),
    category               VARCHAR(30)  NOT NULL CHECK (category IN ('BILL','PAYMENT','SERVICE_PROBLEM','SIM_OR_DEVICE','PLAN','NUMBER_TRANSFER','ORDER','FRAUD','PRIVACY','COMPLAINT','OTHER')),
    priority               VARCHAR(10)  NOT NULL CHECK (priority IN ('LOW','NORMAL','HIGH','URGENT')),
    queue                  VARCHAR(50)  NOT NULL DEFAULT '',
    subject                VARCHAR(150) NOT NULL CHECK (subject <> ''),
    status                 VARCHAR(20)  NOT NULL CHECK (status IN ('OPEN','IN_PROGRESS','WAITING_CUSTOMER','SOLVED','CLOSED')),
    assignee               VARCHAR(255) NOT NULL DEFAULT '',
    -- The brand's own targets when the ticket was opened; NULL when it has none.
    answer_due_at          TIMESTAMPTZ,
    solve_due_at           TIMESTAMPTZ,
    answer_late            BOOLEAN      NOT NULL DEFAULT FALSE,
    solve_late             BOOLEAN      NOT NULL DEFAULT FALSE,
    waiting_since          TIMESTAMPTZ,
    escalated_at           TIMESTAMPTZ,
    solved_at              TIMESTAMPTZ,
    closed_at              TIMESTAMPTZ,
    evidence_id            VARCHAR(255) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    version                INT          NOT NULL DEFAULT 1,
    created_by             VARCHAR(255) NOT NULL,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, ticket_no),
    UNIQUE (tenant_id, request_key),
    CHECK ((status = 'WAITING_CUSTOMER') = (waiting_since IS NOT NULL)),
    CHECK (status NOT IN ('SOLVED','CLOSED') OR solved_at IS NOT NULL),
    CHECK ((status = 'CLOSED') = (closed_at IS NOT NULL)),
    CHECK ((order_id IS NULL AND line_id IS NULL) OR customer_id IS NOT NULL)
);
COMMENT ON TABLE customer.tickets IS 'owner:customer-account | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_tickets_list ON customer.tickets (tenant_id, brand_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tickets_customer ON customer.tickets (tenant_id, customer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tickets_due ON customer.tickets (LEAST(answer_due_at, solve_due_at)) WHERE status NOT IN ('SOLVED','CLOSED');

-- Everything that was said and done, in order. An entry never changes; only its
-- words can be taken out, by a manager or when the customer is erased.
CREATE TABLE IF NOT EXISTS customer.ticket_entries (
    entry_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    entry_no               BIGINT       GENERATED ALWAYS AS IDENTITY,
    tenant_id              UUID         NOT NULL,
    ticket_id              UUID         NOT NULL REFERENCES customer.tickets(ticket_id) ON DELETE RESTRICT,
    request_key            VARCHAR(255), -- NULL for a change of the ticket itself
    kind                   VARCHAR(20)  NOT NULL CHECK (kind IN ('CUSTOMER','NOTE','REPLY','ANSWER','CHANGE','ESCALATED')),
    channel                VARCHAR(20)  NOT NULL DEFAULT '',
    change                 VARCHAR(300) NOT NULL DEFAULT '',
    body                   TEXT         NOT NULL DEFAULT '',
    -- Holds protected account details: shown only after the identity check.
    protected              BOOLEAN      NOT NULL DEFAULT FALSE,
    message_id             UUID         REFERENCES customer.messages(message_id) ON DELETE RESTRICT,
    removed_by             VARCHAR(255),
    removed_at             TIMESTAMPTZ,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    created_by             VARCHAR(255) NOT NULL,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (ticket_id, request_key),
    CHECK ((kind = 'REPLY') = (message_id IS NOT NULL))
);
COMMENT ON TABLE customer.ticket_entries IS 'owner:customer-account | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_ticket_entries_ticket ON customer.ticket_entries (ticket_id, entry_no);

CREATE OR REPLACE FUNCTION customer.ticket_entry_fixed() RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'DELETE' OR NEW.removed_at IS NULL OR NEW.body NOT IN ('[removed]', '[erased]')
        OR (to_jsonb(NEW) - '{body,removed_by,removed_at}'::text[]) IS DISTINCT FROM (to_jsonb(OLD) - '{body,removed_by,removed_at}'::text[]) THEN
        RAISE EXCEPTION 'ticket entry % is fixed: only its words can be taken out', OLD.entry_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_ticket_entry_fixed BEFORE UPDATE OR DELETE ON customer.ticket_entries
    FOR EACH ROW EXECUTE FUNCTION customer.ticket_entry_fixed();

-- Each brand's own queues and time targets. No row: one list, no targets.
CREATE TABLE IF NOT EXISTS customer.ticket_settings (
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    queues                 JSONB        NOT NULL,
    targets                JSONB        NOT NULL,
    reason                 TEXT         NOT NULL CHECK (reason <> ''),
    evidence_id            VARCHAR(255) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    version                INT          NOT NULL DEFAULT 1,
    updated_by             VARCHAR(255) NOT NULL,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, brand_id)
);
COMMENT ON TABLE customer.ticket_settings IS 'owner:customer-account | class:B | data_residency:required';
