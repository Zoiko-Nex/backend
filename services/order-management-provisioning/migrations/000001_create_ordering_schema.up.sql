-- ADR-004: Transactional Outbox — all state changes in the same DB transaction as outbox insert.
-- ADR-005: Exact money — amount_minor_units is BIGINT, never float.
-- All tables include tenant_id for row-level tenant isolation.

CREATE SCHEMA IF NOT EXISTS ordering;

-- ─── Orders ───────────────────────────────────────────────────────────────────

CREATE TABLE ordering.orders (
    order_id          UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id         UUID        NOT NULL,
    brand_id          UUID        NOT NULL,
    customer_id       UUID        NOT NULL,
    account_id        UUID        NOT NULL,
    subscriber_id     UUID,
    order_type        TEXT        NOT NULL,
    status            TEXT        NOT NULL,
    catalog_version_id TEXT       NOT NULL,
    policy_version_id TEXT        NOT NULL DEFAULT '',
    jurisdiction_code TEXT        NOT NULL DEFAULT '',
    country_code      TEXT        NOT NULL DEFAULT '',
    currency_code     TEXT        NOT NULL,
    failure_reason    TEXT        NOT NULL DEFAULT '',
    correlation_id    TEXT        NOT NULL DEFAULT '',
    trace_id          TEXT        NOT NULL DEFAULT '',
    evidence_id       TEXT        NOT NULL DEFAULT '',
    created_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_order_type CHECK (order_type IN (
        'NEW_SERVICE','ADD_ON','UPGRADE','DOWNGRADE','CANCELLATION',
        'PORT_IN','PORT_OUT','SIM_REPLACEMENT','ESIM_ACTIVATION','RENEWAL'
    )),
    CONSTRAINT chk_order_status CHECK (status IN (
        'PENDING','VALIDATING','CONFIRMED','PROVISIONING','ACTIVE','FAILED','CANCELLED','COMPLETED'
    ))
);

CREATE INDEX idx_orders_tenant_customer ON ordering.orders (tenant_id, customer_id);
CREATE INDEX idx_orders_tenant_account  ON ordering.orders (tenant_id, account_id);
CREATE INDEX idx_orders_status          ON ordering.orders (tenant_id, status);

-- ─── Order Items ──────────────────────────────────────────────────────────────

-- ADR-005: amount_minor_units BIGINT — exact money, never float.
CREATE TABLE ordering.order_items (
    order_item_id       UUID    NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    order_id            UUID    NOT NULL REFERENCES ordering.orders(order_id),
    product_id          UUID    NOT NULL,
    offer_id            UUID,
    catalog_version_id  TEXT    NOT NULL,
    quantity            INT     NOT NULL,
    -- ADR-005: exact money — integer minor units, never float
    amount_minor_units  BIGINT  NOT NULL,
    currency_code       TEXT    NOT NULL,
    status              TEXT    NOT NULL DEFAULT 'PENDING',
    trace_id            TEXT    NOT NULL DEFAULT '',
    correlation_id      TEXT    NOT NULL DEFAULT '',
    created_at          TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_order_item_quantity    CHECK (quantity >= 1),
    CONSTRAINT chk_order_item_amount      CHECK (amount_minor_units >= 0)
);

COMMENT ON COLUMN ordering.order_items.amount_minor_units IS
    'ADR-005: exact money — integer minor units, never float. Agreed price at order time.';

CREATE INDEX idx_order_items_order ON ordering.order_items (order_id);

-- ─── Provisioning Records ─────────────────────────────────────────────────────

CREATE TABLE ordering.provisioning_records (
    provisioning_id   UUID    NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    order_id          UUID    NOT NULL,
    tenant_id         UUID    NOT NULL,
    brand_id          UUID    NOT NULL,
    customer_id       UUID    NOT NULL,
    account_id        UUID    NOT NULL,
    subscriber_id     UUID,
    product_id        UUID    NOT NULL,
    network_identity  TEXT    NOT NULL DEFAULT '',
    service_type      TEXT    NOT NULL DEFAULT '',
    status            TEXT    NOT NULL,
    failure_reason    TEXT    NOT NULL DEFAULT '',
    provider_ref      TEXT    NOT NULL DEFAULT '',
    jurisdiction_code TEXT    NOT NULL DEFAULT '',
    correlation_id    TEXT    NOT NULL DEFAULT '',
    trace_id          TEXT    NOT NULL DEFAULT '',
    evidence_id       TEXT    NOT NULL DEFAULT '',
    created_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_provisioning_status CHECK (status IN (
        'PENDING','IN_PROGRESS','ACTIVATED','SUSPENDED','DEACTIVATED','FAILED'
    ))
);

CREATE INDEX idx_provisioning_tenant_order    ON ordering.provisioning_records (tenant_id, order_id);
CREATE INDEX idx_provisioning_tenant_customer ON ordering.provisioning_records (tenant_id, customer_id);
CREATE INDEX idx_provisioning_status          ON ordering.provisioning_records (tenant_id, status);

-- ─── SIM Records ──────────────────────────────────────────────────────────────

CREATE TABLE ordering.sim_records (
    sim_id                  UUID    NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id               UUID    NOT NULL,
    brand_id                UUID    NOT NULL,
    iccid                   TEXT    NOT NULL,
    eid                     TEXT    NOT NULL DEFAULT '',
    imsi                    TEXT    NOT NULL DEFAULT '',
    msisdn                  TEXT    NOT NULL DEFAULT '',
    sim_type                TEXT    NOT NULL,
    status                  TEXT    NOT NULL,
    assigned_customer_id    UUID,
    assigned_account_id     UUID,
    assigned_subscriber_id  UUID,
    provisioning_id         UUID,
    order_id                UUID,
    jurisdiction_code       TEXT    NOT NULL DEFAULT '',
    correlation_id          TEXT    NOT NULL DEFAULT '',
    trace_id                TEXT    NOT NULL DEFAULT '',
    created_at              TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_sim_type   CHECK (sim_type IN ('PHYSICAL','ESIM')),
    CONSTRAINT chk_sim_status CHECK (status IN (
        'INVENTORY','ASSIGNED','ACTIVATED','SUSPENDED','TERMINATED','REPLACED'
    ))
);

CREATE UNIQUE INDEX idx_sim_iccid_tenant ON ordering.sim_records (tenant_id, iccid);
CREATE INDEX idx_sim_tenant_customer     ON ordering.sim_records (tenant_id, assigned_customer_id);
CREATE INDEX idx_sim_status              ON ordering.sim_records (tenant_id, status);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

-- ADR-004: Transactional outbox — events written in the same DB transaction as the state change.
CREATE TABLE ordering.outbox (
    outbox_id       UUID    NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    aggregate_id    TEXT    NOT NULL,
    aggregate_type  TEXT    NOT NULL,
    event_type      TEXT    NOT NULL,
    payload_json    JSONB   NOT NULL,
    status          TEXT    NOT NULL DEFAULT 'PENDING',
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_outbox_status CHECK (status IN ('PENDING','PROCESSED','FAILED'))
);

CREATE INDEX idx_outbox_pending ON ordering.outbox (status, created_at)
    WHERE status = 'PENDING';
