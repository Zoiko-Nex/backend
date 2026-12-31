-- SIM cards sent to customers (closure item 27). The street address stays in the
-- personal data vault of customer-account; only its id and area are kept here.
-- What happens to the parcel also moves the SIM's custody (000010).
CREATE TABLE IF NOT EXISTS ordering.sim_shipments (
    shipment_id            UUID         PRIMARY KEY,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    request_key            VARCHAR(255) NOT NULL,
    customer_id            UUID         NOT NULL,
    address_id             UUID         NOT NULL,
    area                   VARCHAR(60)  NOT NULL DEFAULT '',
    reason                 TEXT         NOT NULL CHECK (btrim(reason) <> ''),
    -- The identity check it was asked on (customer-account).
    check_id               UUID         NOT NULL,
    check_method           VARCHAR(30)  NOT NULL,

    sim_id                 UUID,
    iccid                  TEXT         NOT NULL DEFAULT '',
    courier                VARCHAR(60)  NOT NULL DEFAULT '',
    tracking_number        VARCHAR(100) NOT NULL DEFAULT '',
    note                   TEXT         NOT NULL DEFAULT '',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'TO_PACK'
                               CHECK (status IN ('TO_PACK','SENT','DELIVERED','RETURNED','LOST','CANCELLED')),
    sent_at                TIMESTAMPTZ,
    finished_at            TIMESTAMPTZ,

    country_code           VARCHAR(3)   NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by             VARCHAR(255) NOT NULL,
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by             VARCHAR(255) NOT NULL,
    deleted_at             TIMESTAMPTZ,
    deleted_by             VARCHAR(255),
    correlation_id         TEXT         NOT NULL DEFAULT '',
    causation_id           TEXT         NOT NULL DEFAULT '',
    trace_id               TEXT         NOT NULL DEFAULT '',
    source_system          VARCHAR(100) NOT NULL DEFAULT 'CUSTOMER_PAGE',
    evidence_id            TEXT         NOT NULL DEFAULT '',

    CONSTRAINT uq_sim_shipment_request UNIQUE (tenant_id, request_key),
    CONSTRAINT chk_sim_shipment_sent CHECK ((status IN ('TO_PACK','CANCELLED')) = (sim_id IS NULL)
        AND (sim_id IS NULL OR (iccid <> '' AND courier <> '' AND sent_at IS NOT NULL)))
);
-- A SIM is in one parcel at a time; a SIM that came back may be sent again.
CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_shipment_sim ON ordering.sim_shipments (sim_id)
    WHERE status IN ('SENT','DELIVERED');
CREATE INDEX IF NOT EXISTS idx_sim_shipment_status ON ordering.sim_shipments (tenant_id, brand_id, status, created_at);
CREATE INDEX IF NOT EXISTS idx_sim_shipment_customer ON ordering.sim_shipments (tenant_id, customer_id, created_at DESC);
COMMENT ON TABLE ordering.sim_shipments IS
    'owner:order-management-provisioning | class:B | SIM cards sent to customers | data_residency:required';
