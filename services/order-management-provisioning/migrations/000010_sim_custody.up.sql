-- SIM custody (MVNO-C business flows sections 4 and 6). Provider availability
-- does not prove physical possession or resale eligibility, so ZoikoNex keeps
-- the SIM's physical custody separately from its provider and stock status:
--
--   UNRECORDED     no custody recorded yet (every SIM before this migration)
--   IN_STOCK       held by the brand, sellable once verified
--   DISPATCHED     sent to a customer
--   WITH_CUSTOMER  received by the customer
--   RETURNED       came back; must be inspected (QUARANTINED) before resale
--   LOST           missing
--   QUARANTINED    set aside: lost-then-found, returned, or inconsistent
--   RETIRED        never to be used again (terminal)
--
-- Reservation never takes a RETURNED, LOST, QUARANTINED or RETIRED SIM, and
-- picks unnamed stock only from IN_STOCK or UNRECORDED. Every custody change
-- is kept in sim_custody_events (append-only) with who, when and why.

ALTER TABLE ordering.sim_records
    ADD COLUMN IF NOT EXISTS custody_state      TEXT NOT NULL DEFAULT 'UNRECORDED',
    ADD COLUMN IF NOT EXISTS custody_location   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS custody_changed_at TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS custody_changed_by VARCHAR(255);

ALTER TABLE ordering.sim_records
    ADD CONSTRAINT chk_sim_custody_state CHECK (custody_state IN
        ('UNRECORDED','IN_STOCK','DISPATCHED','WITH_CUSTOMER','RETURNED','LOST','QUARANTINED','RETIRED'));

CREATE TABLE IF NOT EXISTS ordering.sim_custody_events (
    event_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    sim_id                 UUID         NOT NULL,
    iccid                  TEXT         NOT NULL,
    from_state             TEXT         NOT NULL,
    to_state               TEXT         NOT NULL,
    location               TEXT         NOT NULL DEFAULT '',
    reason                 VARCHAR(1000) NOT NULL,
    upload_reference       VARCHAR(200) NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'RECORDED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255) NOT NULL,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_sim_custody_event_status CHECK (status IN ('RECORDED')),
    CONSTRAINT chk_sim_custody_event_reason CHECK (btrim(reason) <> '')
);

CREATE INDEX IF NOT EXISTS idx_sim_custody_events_sim
    ON ordering.sim_custody_events (tenant_id, sim_id, created_at);

COMMENT ON TABLE ordering.sim_custody_events IS
    'owner:order-management-provisioning | class:B | data_residency:required';
