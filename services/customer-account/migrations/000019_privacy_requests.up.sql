-- Privacy requests (closure item 34): a customer asks for a copy of their data or
-- for its erasure. Free text here must not hold personal details.
CREATE TABLE IF NOT EXISTS customer.privacy_requests (
    request_id             UUID         PRIMARY KEY,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    customer_id            UUID         NOT NULL REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    kind                   VARCHAR(10)  NOT NULL CHECK (kind IN ('EXPORT','ERASE')),
    -- CARRIER: erased here, and the carrier must still be asked to do the same.
    status                 VARCHAR(10)  NOT NULL CHECK (status IN ('OPEN','CARRIER','DONE','REFUSED','WITHDRAWN')),
    received_on            DATE         NOT NULL,
    due_on                 DATE         NOT NULL,
    -- The identity check that proved the customer asked.
    check_id               UUID         REFERENCES customer.identity_checks(check_id) ON DELETE RESTRICT,
    checked_by             VARCHAR(255) NOT NULL DEFAULT '',
    exported_at            TIMESTAMP WITH TIME ZONE,
    exported_by            VARCHAR(255) NOT NULL DEFAULT '',
    -- The parts the last copy was made without, because they could not be read.
    export_missing         VARCHAR(500) NOT NULL DEFAULT '',
    erased_at              TIMESTAMP WITH TIME ZONE,
    erased_by              VARCHAR(255) NOT NULL DEFAULT '',
    refusal                VARCHAR(20)  NOT NULL DEFAULT '' CHECK (refusal IN ('','NOT_VERIFIED','MUST_KEEP','OTHER')),
    note                   VARCHAR(500) NOT NULL DEFAULT '',
    closed_at              TIMESTAMP WITH TIME ZONE,
    closed_by              VARCHAR(255) NOT NULL DEFAULT '',
    evidence_id            VARCHAR(255) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    version                INT          NOT NULL DEFAULT 1,
    created_by             VARCHAR(255) NOT NULL,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_privacy_checked CHECK ((erased_at IS NULL AND exported_at IS NULL) OR check_id IS NOT NULL),
    CONSTRAINT chk_privacy_done CHECK (status NOT IN ('CARRIER','DONE') OR (kind = 'ERASE' AND erased_at IS NOT NULL)
        OR (status = 'DONE' AND kind = 'EXPORT' AND exported_at IS NOT NULL AND export_missing = '')),
    CONSTRAINT chk_privacy_refused CHECK ((status = 'REFUSED') = (refusal <> '')),
    CONSTRAINT chk_privacy_closed CHECK ((status IN ('DONE','REFUSED','WITHDRAWN')) = (closed_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_privacy_request_open ON customer.privacy_requests (tenant_id, customer_id, kind) WHERE status IN ('OPEN','CARRIER');
CREATE INDEX IF NOT EXISTS idx_privacy_requests_due ON customer.privacy_requests (tenant_id, due_on) WHERE status IN ('OPEN','CARRIER');
COMMENT ON TABLE customer.privacy_requests IS 'owner:customer-account | class:A | data_residency:required';

-- While a customer has one that is not lifted, nothing of theirs is erased.
CREATE TABLE IF NOT EXISTS customer.legal_holds (
    hold_id                UUID         PRIMARY KEY,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    customer_id            UUID         NOT NULL REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    reason                 VARCHAR(500) NOT NULL CHECK (reason <> ''),
    placed_by              VARCHAR(255) NOT NULL,
    placed_at              TIMESTAMP WITH TIME ZONE NOT NULL,
    lift_reason            VARCHAR(500) NOT NULL DEFAULT '',
    lifted_by              VARCHAR(255) NOT NULL DEFAULT '',
    lifted_at              TIMESTAMP WITH TIME ZONE,
    evidence_id            VARCHAR(255) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    CONSTRAINT chk_legal_hold_lifted CHECK (lifted_at IS NULL OR (lifted_by <> '' AND lift_reason <> ''))
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_legal_hold_current ON customer.legal_holds (tenant_id, customer_id) WHERE lifted_at IS NULL;
COMMENT ON TABLE customer.legal_holds IS 'owner:customer-account | class:A | data_residency:required';

-- Whether another person must approve an erasure. No row: yes.
CREATE TABLE IF NOT EXISTS customer.privacy_settings (
    tenant_id              UUID         PRIMARY KEY,
    second_person_required BOOLEAN      NOT NULL,
    evidence_id            VARCHAR(255) NOT NULL,
    updated_by             VARCHAR(255) NOT NULL,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
COMMENT ON TABLE customer.privacy_settings IS 'owner:customer-account | class:B | data_residency:required';

-- How a request or a hold ended is never changed.
CREATE TRIGGER trg_privacy_requests_kept BEFORE DELETE ON customer.privacy_requests
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();
CREATE TRIGGER trg_privacy_requests_closed BEFORE UPDATE ON customer.privacy_requests
    FOR EACH ROW WHEN (OLD.closed_at IS NOT NULL) EXECUTE FUNCTION customer.search_log_fixed();
CREATE TRIGGER trg_legal_holds_kept BEFORE DELETE ON customer.legal_holds
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();
CREATE TRIGGER trg_legal_holds_lifted BEFORE UPDATE ON customer.legal_holds
    FOR EACH ROW WHEN (OLD.lifted_at IS NOT NULL) EXECUTE FUNCTION customer.search_log_fixed();
