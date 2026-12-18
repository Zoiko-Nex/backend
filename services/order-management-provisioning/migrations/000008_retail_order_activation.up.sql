-- Retail order-to-activation (approved 2026-12-18).
--
-- A brand's retail website submits an authorised order; Order Management
-- reserves a verified SIM, activates it through the Integration Ecosystem's
-- canonical SIM activation, and confirms it only on authoritative provider
-- evidence. Additive only: existing rows, routes and behaviour are unchanged.
--
--   * product_fulfilment_routes gains the canonical plan and billing
--     references an API-routed mobile product activates on. They are the
--     brand's own (the route is per tenant, brand and product); the
--     Integration Ecosystem maps them to provider codes from its registered
--     mappings and refuses an unmapped one before anything is sent.
--   * sim_records gains provider verification and reservation bookkeeping.
--     Existing SIMs are UNVERIFIED and so are never reserved until verified:
--     only stock confirmed against the carrier becomes available.
--   * order_activations is the durable record of one retail activation: the
--     saga state the confirmation worker resumes from after any interruption.

-- ─── Canonical activation references on a product route ──────────────────────

ALTER TABLE ordering.product_fulfilment_routes
    ADD COLUMN IF NOT EXISTS plan_reference    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS billing_reference TEXT NOT NULL DEFAULT '';

-- They are part of the routing decision, so a route stays immutable with them:
-- a different plan is a new route, and the old one is retired (000006 rule).
CREATE OR REPLACE FUNCTION ordering.product_route_immutable()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.tenant_id         IS DISTINCT FROM OLD.tenant_id
       OR NEW.brand_id          IS DISTINCT FROM OLD.brand_id
       OR NEW.product_id        IS DISTINCT FROM OLD.product_id
       OR NEW.fulfilment_route  IS DISTINCT FROM OLD.fulfilment_route
       OR NEW.supplier_code     IS DISTINCT FROM OLD.supplier_code
       OR NEW.manual_task_type  IS DISTINCT FROM OLD.manual_task_type
       OR NEW.plan_reference    IS DISTINCT FROM OLD.plan_reference
       OR NEW.billing_reference IS DISTINCT FROM OLD.billing_reference THEN
        RAISE EXCEPTION 'product fulfilment route % is immutable: retire it and register a new one',
            OLD.route_policy_id;
    END IF;
    IF OLD.status = 'RETIRED' AND NEW.status <> 'RETIRED' THEN
        RAISE EXCEPTION 'product fulfilment route % is retired and cannot be reactivated', OLD.route_policy_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ─── SIM provider verification and reservation ───────────────────────────────

ALTER TABLE ordering.sim_records
    ADD COLUMN IF NOT EXISTS provider_verification     TEXT        NOT NULL DEFAULT 'UNVERIFIED',
    ADD COLUMN IF NOT EXISTS provider_verified_at      TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS provider_verified_by      VARCHAR(255),
    -- What the verification rests on: the Integration Ecosystem invocation id
    -- of the carrier read, or the approved export it was reconciled against.
    ADD COLUMN IF NOT EXISTS provider_verification_ref TEXT        NOT NULL DEFAULT '',
    -- The staged import (an approved carrier export) the SIM arrived in.
    ADD COLUMN IF NOT EXISTS import_batch_ref          TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS reserved_at               TIMESTAMP WITH TIME ZONE;

ALTER TABLE ordering.sim_records
    ADD CONSTRAINT chk_sim_provider_verification
        CHECK (provider_verification IN ('UNVERIFIED','VERIFIED','REJECTED'));

-- Reservation looks for the oldest verified unassigned SIM of a brand and type.
CREATE INDEX IF NOT EXISTS idx_sim_reservable
    ON ordering.sim_records (tenant_id, brand_id, sim_type, created_at)
    WHERE status = 'INVENTORY' AND provider_verification = 'VERIFIED';

-- One live SIM per provisioning record: a second reservation for the same
-- activation fails rather than holding two SIMs.
CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_live_provisioning
    ON ordering.sim_records (tenant_id, provisioning_id)
    WHERE provisioning_id IS NOT NULL AND status IN ('ASSIGNED','ACTIVATED');

-- ─── Retail order activations ────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS ordering.order_activations (
    activation_id             UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id                 UUID        NOT NULL,
    brand_id                  UUID        NOT NULL,
    -- The retail website's own stable order reference: a second submission
    -- with the same reference is the same activation, never a second one.
    external_order_reference  TEXT        NOT NULL,
    request_fingerprint       VARCHAR(64) NOT NULL,

    order_id                  UUID        NOT NULL,
    provisioning_id           UUID        NOT NULL,
    sim_id                    UUID,
    customer_id               UUID        NOT NULL,
    account_id                UUID        NOT NULL,
    product_id                UUID        NOT NULL,
    sim_type                  TEXT        NOT NULL,

    -- Activation inputs, resolved server-side from the product route.
    plan_reference            TEXT        NOT NULL,
    billing_reference         TEXT        NOT NULL,
    postal_code               TEXT        NOT NULL,
    -- Optional US emergency (E911) address. Personal data, kept because an
    -- activation refused before dispatch may be sent again.
    emergency_address         JSONB,

    -- The retail payment authorisation (the brand's PSP), recorded as given.
    -- ZoikoNex checks it covers the order total exactly; it cannot verify it
    -- with the PSP.
    payment_provider          TEXT        NOT NULL,
    payment_authorization_ref TEXT        NOT NULL,
    payment_amount_minor      BIGINT      NOT NULL,
    payment_currency          CHAR(3)     NOT NULL,

    status                    TEXT        NOT NULL,
    -- Last normalised status the provider gateway reported, and its evidence.
    provider_status           TEXT        NOT NULL DEFAULT '',
    provider_transaction_id   TEXT        NOT NULL DEFAULT '',
    provider_result_code      TEXT        NOT NULL DEFAULT '',
    confirmed_by              TEXT        NOT NULL DEFAULT '',
    msisdn                    TEXT        NOT NULL DEFAULT '',
    failure_code              TEXT        NOT NULL DEFAULT '',
    failure_reason            TEXT        NOT NULL DEFAULT '',
    checks                    INT         NOT NULL DEFAULT 0,
    next_check_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    deadline_at               TIMESTAMP WITH TIME ZONE NOT NULL,
    submitted_at              TIMESTAMP WITH TIME ZONE,
    confirmed_at              TIMESTAMP WITH TIME ZONE,

    -- Mandatory baseline (CLAUDE.md §6)
    country_code              TEXT        NOT NULL DEFAULT '',
    jurisdiction_code         TEXT        NOT NULL DEFAULT '',
    data_residency_region     VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    version                   INT         NOT NULL DEFAULT 1,
    created_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_by                VARCHAR(255),
    updated_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_by                VARCHAR(255),
    deleted_at                TIMESTAMP WITH TIME ZONE,
    deleted_by                VARCHAR(255),
    correlation_id            TEXT        NOT NULL DEFAULT '',
    causation_id              TEXT        NOT NULL DEFAULT '',
    trace_id                  TEXT        NOT NULL DEFAULT '',
    source_system             VARCHAR(100),
    evidence_id               TEXT        NOT NULL DEFAULT '',

    CONSTRAINT chk_order_activation_status CHECK (status IN
        ('SIM_RESERVED','SUBMITTED','ACTIVE','FAILED','REQUIRES_ATTENTION')),
    CONSTRAINT chk_order_activation_sim_type CHECK (sim_type IN ('PHYSICAL','ESIM')),
    CONSTRAINT chk_order_activation_brand CHECK (brand_id <> '00000000-0000-0000-0000-000000000000'),
    CONSTRAINT chk_order_activation_amount CHECK (payment_amount_minor >= 0),
    CONSTRAINT chk_order_activation_version CHECK (version >= 1),
    -- ACTIVE only with the evidence that made it so.
    CONSTRAINT chk_order_activation_active_evidence CHECK (
        status <> 'ACTIVE' OR (confirmed_by <> '' AND msisdn <> '' AND sim_id IS NOT NULL AND confirmed_at IS NOT NULL))
);

COMMENT ON TABLE ordering.order_activations IS
    'owner:order-management-provisioning | class:B | retail order-to-activation saga state (approved 2026-12-18) | data_residency:required';

CREATE UNIQUE INDEX IF NOT EXISTS uq_order_activation_external_ref
    ON ordering.order_activations (tenant_id, brand_id, external_order_reference);
-- One PSP authorisation pays for one activation, across every tenant: a
-- reference reused for a second order is refused, whoever sends it. The
-- provider name is compared case-insensitively.
CREATE UNIQUE INDEX IF NOT EXISTS uq_order_activation_payment_authorization
    ON ordering.order_activations (lower(payment_provider), payment_authorization_ref);
CREATE UNIQUE INDEX IF NOT EXISTS uq_order_activation_order
    ON ordering.order_activations (tenant_id, order_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_order_activation_provisioning
    ON ordering.order_activations (tenant_id, provisioning_id);
-- The confirmation worker's queue: unresolved activations by when they are due.
CREATE INDEX IF NOT EXISTS idx_order_activation_due
    ON ordering.order_activations (next_check_at)
    WHERE status IN ('SIM_RESERVED','SUBMITTED','REQUIRES_ATTENTION');
