-- Migration: 000006_product_fulfilment_routing.up.sql
-- Service: order-management-provisioning
-- Issue #70: product-level fulfilment routing.
--
-- Order Management owns fulfilment orchestration, so the routing policy lives
-- in the ordering schema. It decides, per tenant, brand and product, whether a
-- provisioning record is fulfilled through a provider API or through the
-- manual fulfilment queue (issue #68). The decision is made by the server; the
-- caller of POST /v1/provisioning no longer chooses it for an enrolled brand.
--
-- 1. ordering.fulfilment_routing_enrolments: brands whose provisioning MUST be
--    resolved through the policy. A brand without a live enrolment keeps the
--    behaviour it had before this migration (caller-selected route, API by
--    default).
-- 2. ordering.product_fulfilment_routes: one ACTIVE route per tenant, brand and
--    product. A route is never edited: it is RETIRED and a new one registered.
-- 3. ordering.provisioning_records.routing_policy_id: the policy a record was
--    created under. Fixed at creation. Records with a policy cannot be
--    activated through the generic ACTIVATE action.
--
-- No rows are inserted. Product IDs and their classifications are tenant
-- configuration, registered per environment (see API.INTEGRATION.md §6.2).

-- ─── 1. Brand enrolment ──────────────────────────────────────────────────────

CREATE TABLE ordering.fulfilment_routing_enrolments (
    enrolment_id          UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id             UUID        NOT NULL,
    brand_id              UUID        NOT NULL,
    status                TEXT        NOT NULL DEFAULT 'ENFORCED',

    -- Mandatory baseline (CLAUDE.md §6)
    country_code          TEXT        NOT NULL DEFAULT '',
    jurisdiction_code     TEXT        NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    version               INT         NOT NULL DEFAULT 1,
    created_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMP WITH TIME ZONE,
    deleted_by            VARCHAR(255),
    correlation_id        TEXT        NOT NULL DEFAULT '',
    causation_id          TEXT        NOT NULL DEFAULT '',
    trace_id              TEXT        NOT NULL DEFAULT '',
    source_system         VARCHAR(100),
    evidence_id           TEXT        NOT NULL DEFAULT '',

    CONSTRAINT chk_routing_enrolment_status  CHECK (status IN ('ENFORCED')),
    CONSTRAINT chk_routing_enrolment_brand   CHECK (brand_id <> '00000000-0000-0000-0000-000000000000'),
    CONSTRAINT chk_routing_enrolment_version CHECK (version >= 1)
);

COMMENT ON TABLE ordering.fulfilment_routing_enrolments IS
    'owner:order-management-provisioning | class:B | issue #70 brands whose provisioning route is resolved by ordering.product_fulfilment_routes | data_residency:required';

-- One live enrolment per tenant and brand. Un-enrolling is a soft delete.
CREATE UNIQUE INDEX uq_routing_enrolment_live
    ON ordering.fulfilment_routing_enrolments (tenant_id, brand_id)
    WHERE deleted_at IS NULL;

-- ─── 2. Product routes ───────────────────────────────────────────────────────

CREATE TABLE ordering.product_fulfilment_routes (
    route_policy_id       UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id             UUID        NOT NULL,
    brand_id              UUID        NOT NULL,
    -- Catalogue product id (owned by product-catalogue-commercial). Referenced,
    -- never copied: this table holds no product or pricing data.
    product_id            UUID        NOT NULL,
    fulfilment_route      TEXT        NOT NULL,
    supplier_code         TEXT        NOT NULL DEFAULT '',
    -- The manual queue task a MANUAL product opens. Only the task types the
    -- queue supports are accepted (migration 000005 chk_manual_task_type).
    manual_task_type      TEXT        NOT NULL DEFAULT '',
    status                TEXT        NOT NULL DEFAULT 'ACTIVE',

    -- Mandatory baseline (CLAUDE.md §6)
    country_code          TEXT        NOT NULL DEFAULT '',
    jurisdiction_code     TEXT        NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    version               INT         NOT NULL DEFAULT 1,
    created_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMP WITH TIME ZONE,
    deleted_by            VARCHAR(255),
    correlation_id        TEXT        NOT NULL DEFAULT '',
    causation_id          TEXT        NOT NULL DEFAULT '',
    trace_id              TEXT        NOT NULL DEFAULT '',
    source_system         VARCHAR(100),
    evidence_id           TEXT        NOT NULL DEFAULT '',

    CONSTRAINT uq_product_route_policy_tenant UNIQUE (route_policy_id, tenant_id),

    CONSTRAINT chk_product_route_route    CHECK (fulfilment_route IN ('API','MANUAL')),
    CONSTRAINT chk_product_route_status   CHECK (status IN ('ACTIVE','RETIRED')),
    CONSTRAINT chk_product_route_brand    CHECK (brand_id <> '00000000-0000-0000-0000-000000000000'),
    CONSTRAINT chk_product_route_version  CHECK (version >= 1),
    CONSTRAINT chk_product_route_supplier CHECK (supplier_code = '' OR supplier_code ~ '^[A-Z][A-Z0-9_]{1,63}$'),
    -- MANUAL needs the supplier that works the task and a supported task type;
    -- API carries neither task type.
    CONSTRAINT chk_product_route_manual CHECK (
        fulfilment_route <> 'MANUAL'
        OR (supplier_code <> '' AND manual_task_type IN ('MOBILE_ACTIVATION'))),
    CONSTRAINT chk_product_route_api CHECK (
        fulfilment_route <> 'API' OR manual_task_type = '')
);

COMMENT ON TABLE ordering.product_fulfilment_routes IS
    'owner:order-management-provisioning | class:B | issue #70 server-controlled API/MANUAL fulfilment route per tenant, brand and product | data_residency:required';

-- At most one live route per tenant, brand and product.
CREATE UNIQUE INDEX uq_product_route_active
    ON ordering.product_fulfilment_routes (tenant_id, brand_id, product_id)
    WHERE status = 'ACTIVE' AND deleted_at IS NULL;

-- A route is a decision records are created under, so it is never rewritten.
-- Only retirement (status ACTIVE → RETIRED, with its audit columns) is allowed;
-- a different decision is a new row.
CREATE OR REPLACE FUNCTION ordering.product_route_immutable()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.tenant_id        IS DISTINCT FROM OLD.tenant_id
       OR NEW.brand_id         IS DISTINCT FROM OLD.brand_id
       OR NEW.product_id       IS DISTINCT FROM OLD.product_id
       OR NEW.fulfilment_route IS DISTINCT FROM OLD.fulfilment_route
       OR NEW.supplier_code    IS DISTINCT FROM OLD.supplier_code
       OR NEW.manual_task_type IS DISTINCT FROM OLD.manual_task_type THEN
        RAISE EXCEPTION 'product fulfilment route % is immutable: retire it and register a new one',
            OLD.route_policy_id;
    END IF;
    IF OLD.status = 'RETIRED' AND NEW.status <> 'RETIRED' THEN
        RAISE EXCEPTION 'product fulfilment route % is retired and cannot be reactivated', OLD.route_policy_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_product_route_immutable
    BEFORE UPDATE ON ordering.product_fulfilment_routes
    FOR EACH ROW EXECUTE FUNCTION ordering.product_route_immutable();

CREATE OR REPLACE FUNCTION ordering.product_route_no_delete()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'product fulfilment routes are retired, never deleted';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_product_route_no_delete
    BEFORE DELETE ON ordering.product_fulfilment_routes
    FOR EACH ROW EXECUTE FUNCTION ordering.product_route_no_delete();

-- ─── 3. Policy reference on provisioning records ─────────────────────────────

ALTER TABLE ordering.provisioning_records
    ADD COLUMN IF NOT EXISTS routing_policy_id UUID;

ALTER TABLE ordering.provisioning_records
    ADD CONSTRAINT fk_provisioning_routing_policy_tenant
        FOREIGN KEY (routing_policy_id, tenant_id)
        REFERENCES ordering.product_fulfilment_routes (route_policy_id, tenant_id);

COMMENT ON COLUMN ordering.provisioning_records.routing_policy_id IS
    'Issue #70: product route the record was created under (NULL for brands not enrolled). Fixed at creation (trg_provisioning_policy_immutable).';

CREATE OR REPLACE FUNCTION ordering.provisioning_policy_immutable()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.routing_policy_id IS DISTINCT FROM OLD.routing_policy_id THEN
        RAISE EXCEPTION 'provisioning % routing policy is fixed at creation', OLD.provisioning_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_provisioning_policy_immutable
    BEFORE UPDATE OF routing_policy_id ON ordering.provisioning_records
    FOR EACH ROW EXECUTE FUNCTION ordering.provisioning_policy_immutable();

-- A policy-routed product is provisioned once per order. A FAILED record does
-- not count, so a failed attempt can be retried with a new record.
CREATE UNIQUE INDEX uq_provisioning_routed_order_product
    ON ordering.provisioning_records (tenant_id, order_id, product_id)
    WHERE routing_policy_id IS NOT NULL AND status <> 'FAILED';
