CREATE SCHEMA IF NOT EXISTS catalogue;

-- ─── Products ─────────────────────────────────────────────────────────────────
-- Class B — state-machine controlled.
-- catalog_version_id is mandatory: all rating/billing/tax decisions must
-- reference the catalog version active at event time (Billing Ecosystem Guide §8.1).

CREATE TABLE IF NOT EXISTS catalogue.products (
    product_id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         UUID         NOT NULL,
    brand_id          UUID         NOT NULL,
    country_code      CHAR(2),
    jurisdiction_code VARCHAR(50),
    product_name      VARCHAR(500) NOT NULL,
    product_type      VARCHAR(50)  NOT NULL,
    charging_model    VARCHAR(50)  NOT NULL DEFAULT 'OFFLINE',
    charge_structure  VARCHAR(50)  NOT NULL DEFAULT 'RECURRING',
    currency_code     CHAR(3)      NOT NULL,
    tax_category      VARCHAR(100),
    status            VARCHAR(50)  NOT NULL DEFAULT 'DRAFT',
    catalog_version_id VARCHAR(100),
    policy_version_id  VARCHAR(100),
    effective_from    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    effective_to      TIMESTAMP WITH TIME ZONE,
    trace_id          VARCHAR(255),
    correlation_id    VARCHAR(255),
    evidence_id       VARCHAR(255),
    created_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_product_type CHECK (product_type IN (
        'PREPAID','POSTPAID','HYBRID','BUNDLE','ADDON','ESIM',
        'IOT','DEVICE_PROTECTION','VAS','WHOLESALE','NETWORK_API'
    )),
    CONSTRAINT chk_charging_model   CHECK (charging_model IN ('ONLINE','OFFLINE','HYBRID')),
    CONSTRAINT chk_charge_structure CHECK (charge_structure IN (
        'ONE_TIME','RECURRING','USAGE_BASED','TIERED','VOLUME','POOLED'
    )),
    CONSTRAINT chk_product_status CHECK (status IN ('DRAFT','REVIEW','ACTIVE','SUSPENDED','RETIRED'))
);

CREATE INDEX IF NOT EXISTS idx_products_tenant        ON catalogue.products (tenant_id);
CREATE INDEX IF NOT EXISTS idx_products_tenant_brand  ON catalogue.products (tenant_id, brand_id);
CREATE INDEX IF NOT EXISTS idx_products_tenant_status ON catalogue.products (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_products_effective     ON catalogue.products (tenant_id, effective_from, effective_to);

-- ─── Offers ───────────────────────────────────────────────────────────────────
-- Class B — state-machine controlled.
-- An Offer is a commercial bundle of one or more products with pricing,
-- eligibility rules, validity, and discount rules attached.

CREATE TABLE IF NOT EXISTS catalogue.offers (
    offer_id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id         UUID         NOT NULL REFERENCES catalogue.products(product_id) ON DELETE RESTRICT,
    tenant_id          UUID         NOT NULL,
    brand_id           UUID         NOT NULL,
    country_code       CHAR(2),
    jurisdiction_code  VARCHAR(50),
    offer_name         VARCHAR(500) NOT NULL,
    description        TEXT,
    eligibility_rules  TEXT,
    discount_rules     TEXT,
    contract_rules     TEXT,
    validity_days      INT          NOT NULL DEFAULT 30,
    status             VARCHAR(50)  NOT NULL DEFAULT 'DRAFT',
    catalog_version_id VARCHAR(100),
    policy_version_id  VARCHAR(100),
    effective_from     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    effective_to       TIMESTAMP WITH TIME ZONE,
    trace_id           VARCHAR(255),
    correlation_id     VARCHAR(255),
    evidence_id        VARCHAR(255),
    created_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_offer_status CHECK (status IN ('DRAFT','ACTIVE','EXPIRED','RETIRED'))
);

CREATE INDEX IF NOT EXISTS idx_offers_tenant         ON catalogue.offers (tenant_id);
CREATE INDEX IF NOT EXISTS idx_offers_product        ON catalogue.offers (product_id);
CREATE INDEX IF NOT EXISTS idx_offers_tenant_status  ON catalogue.offers (tenant_id, status);

-- ─── Price Rules ──────────────────────────────────────────────────────────────
-- Class A — financial truth. Append-only preferred; updates create evidence.
-- amount_minor_units stores money as INTEGER in the smallest currency unit
-- (e.g. cents for USD, pence for GBP) per ADR-005 exact money standard.
-- Never store amounts as FLOAT or DECIMAL without explicit rounding policy.

CREATE TABLE IF NOT EXISTS catalogue.price_rules (
    price_rule_id      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id         UUID         NOT NULL REFERENCES catalogue.products(product_id) ON DELETE RESTRICT,
    offer_id           UUID         REFERENCES catalogue.offers(offer_id) ON DELETE SET NULL,
    tenant_id          UUID         NOT NULL,
    brand_id           UUID         NOT NULL,
    country_code       CHAR(2),
    jurisdiction_code  VARCHAR(50),
    -- ADR-005: exact money — integer minor units, never float
    amount_minor_units BIGINT       NOT NULL,
    currency_code      CHAR(3)      NOT NULL,
    rounding_policy_id VARCHAR(100),
    charge_structure   VARCHAR(50)  NOT NULL DEFAULT 'RECURRING',
    billing_period     VARCHAR(50)  NOT NULL DEFAULT 'MONTHLY',
    catalog_version_id VARCHAR(100),
    policy_version_id  VARCHAR(100),
    effective_from     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    effective_to       TIMESTAMP WITH TIME ZONE,
    trace_id           VARCHAR(255),
    correlation_id     VARCHAR(255),
    evidence_id        VARCHAR(255),
    created_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_price_charge_structure CHECK (charge_structure IN (
        'ONE_TIME','RECURRING','USAGE_BASED','TIERED','VOLUME','POOLED'
    )),
    CONSTRAINT chk_amount_non_negative CHECK (amount_minor_units >= 0)
);

CREATE INDEX IF NOT EXISTS idx_price_rules_tenant    ON catalogue.price_rules (tenant_id);
CREATE INDEX IF NOT EXISTS idx_price_rules_product   ON catalogue.price_rules (product_id);
CREATE INDEX IF NOT EXISTS idx_price_rules_offer     ON catalogue.price_rules (offer_id);
CREATE INDEX IF NOT EXISTS idx_price_rules_effective ON catalogue.price_rules (tenant_id, product_id, effective_from);

-- ─── Outbox ───────────────────────────────────────────────────────────────────
-- Transactional outbox for event reliability (ADR-004).
-- Events are written in the same DB transaction as the state change.
-- A relay (CDC or polling) publishes pending events to the message broker.

CREATE TABLE IF NOT EXISTS catalogue.outbox (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(255) NOT NULL,
    payload_json   JSONB        NOT NULL,
    status         VARCHAR(50)  NOT NULL DEFAULT 'PENDING',
    created_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_outbox_status CHECK (status IN ('PENDING','PROCESSED','FAILED'))
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending ON catalogue.outbox (status, created_at) WHERE status = 'PENDING';
