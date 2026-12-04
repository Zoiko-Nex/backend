-- Migration: 000005_manual_fulfilment_queue.up.sql
-- Service: order-management-provisioning
-- Issue #68: manual work queue for suppliers that have no API (e.g. EE Mobile
-- activation handled by BT Ops).
--
-- 1. provisioning_records gains an EXPLICIT fulfilment route (API | MANUAL) and
--    a supplier code. Every existing row becomes API, which is exactly the
--    behaviour it already had: nothing is inferred from provider errors or
--    from a missing connector.
-- 2. ordering.manual_fulfilment_tasks is the queue: one task per MANUAL
--    provisioning record, worked by an operator (OPEN → CLAIMED → COMPLETED |
--    FAILED, or CANCELLED). Class B, state-machine controlled.
-- 3. ordering.manual_fulfilment_task_actions is the append-only audit trail of
--    who did what to a task. UPDATE and DELETE are refused by trigger.

-- ─── 1. Fulfilment route on provisioning records ─────────────────────────────

ALTER TABLE ordering.provisioning_records
    ADD COLUMN IF NOT EXISTS fulfilment_route TEXT NOT NULL DEFAULT 'API',
    ADD COLUMN IF NOT EXISTS supplier_code    TEXT NOT NULL DEFAULT '';

ALTER TABLE ordering.provisioning_records
    ADD CONSTRAINT chk_provisioning_fulfilment_route
        CHECK (fulfilment_route IN ('API','MANUAL')),
    ADD CONSTRAINT chk_provisioning_supplier_code
        CHECK (supplier_code = '' OR supplier_code ~ '^[A-Z][A-Z0-9_]{1,63}$'),
    ADD CONSTRAINT chk_provisioning_manual_requires_supplier
        CHECK (fulfilment_route <> 'MANUAL' OR supplier_code <> '');

COMMENT ON COLUMN ordering.provisioning_records.fulfilment_route IS
    'Issue #68: API (default, generic transitions) or MANUAL (operator queue). Chosen explicitly at creation; immutable once status leaves PENDING (trg_provisioning_route_immutable).';
COMMENT ON COLUMN ordering.provisioning_records.supplier_code IS
    'Issue #68: supplier that fulfils the record, e.g. BT_OPS. Required for MANUAL.';

-- The route decides who may complete the work. Changing it after provisioning
-- has started would silently move a supplier task onto a different path, so
-- the database refuses it even if application code tries.
CREATE OR REPLACE FUNCTION ordering.provisioning_route_immutable()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status <> 'PENDING'
       AND (NEW.fulfilment_route IS DISTINCT FROM OLD.fulfilment_route
            OR NEW.supplier_code IS DISTINCT FROM OLD.supplier_code) THEN
        RAISE EXCEPTION
            'provisioning % fulfilment route is fixed once provisioning has started (status %)',
            OLD.provisioning_id, OLD.status;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_provisioning_route_immutable
    BEFORE UPDATE OF fulfilment_route, supplier_code ON ordering.provisioning_records
    FOR EACH ROW EXECUTE FUNCTION ordering.provisioning_route_immutable();

-- Tenant-qualified key so the task table can reference a provisioning record
-- and its tenant together (same pattern as uq_orders_order_tenant, 000004).
ALTER TABLE ordering.provisioning_records
    ADD CONSTRAINT uq_provisioning_provisioning_tenant UNIQUE (provisioning_id, tenant_id);

-- ─── 2. Manual fulfilment tasks ──────────────────────────────────────────────

CREATE TABLE ordering.manual_fulfilment_tasks (
    task_id               UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    tenant_id             UUID        NOT NULL,
    brand_id              UUID        NOT NULL,
    order_id              UUID        NOT NULL,
    provisioning_id       UUID        NOT NULL,
    supplier_code         TEXT        NOT NULL,
    task_type             TEXT        NOT NULL,
    status                TEXT        NOT NULL,

    -- Assignment. assigned_to is the verified JWT subject of the claimant.
    assigned_to           VARCHAR(255),
    claimed_at            TIMESTAMP WITH TIME ZONE,

    -- Resolution (COMPLETED, FAILED or CANCELLED).
    resolved_by           VARCHAR(255),
    resolved_at           TIMESTAMP WITH TIME ZONE,
    resolution_reason     TEXT        NOT NULL DEFAULT '',
    provider_reference    TEXT        NOT NULL DEFAULT '',
    network_identity      TEXT        NOT NULL DEFAULT '',
    -- Free text for the operator. Must not hold customer personal data; it is
    -- never copied into events or evidence.
    operator_notes        TEXT        NOT NULL DEFAULT '',

    -- Evidence Ledger reference for the completion (ZN-ADR-012), and the
    -- deterministic event id it was appended under (retry dedupe key).
    evidence_id           TEXT        NOT NULL DEFAULT '',
    evidence_event_id     TEXT        NOT NULL DEFAULT '',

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

    CONSTRAINT fk_manual_task_order_tenant
        FOREIGN KEY (order_id, tenant_id) REFERENCES ordering.orders (order_id, tenant_id),
    CONSTRAINT fk_manual_task_provisioning_tenant
        FOREIGN KEY (provisioning_id, tenant_id) REFERENCES ordering.provisioning_records (provisioning_id, tenant_id),
    CONSTRAINT uq_manual_task_task_tenant UNIQUE (task_id, tenant_id),

    CONSTRAINT chk_manual_task_status CHECK (status IN ('OPEN','CLAIMED','COMPLETED','FAILED','CANCELLED')),
    CONSTRAINT chk_manual_task_type   CHECK (task_type IN ('MOBILE_ACTIVATION')),
    CONSTRAINT chk_manual_task_supplier CHECK (supplier_code ~ '^[A-Z][A-Z0-9_]{1,63}$'),
    CONSTRAINT chk_manual_task_version CHECK (version >= 1),
    CONSTRAINT chk_manual_task_notes_length CHECK (char_length(operator_notes) <= 2000),

    -- State consistency: the columns a state needs must be present.
    CONSTRAINT chk_manual_task_claimed CHECK (
        status <> 'CLAIMED' OR (assigned_to IS NOT NULL AND claimed_at IS NOT NULL)),
    CONSTRAINT chk_manual_task_completed CHECK (
        status <> 'COMPLETED' OR (resolved_by IS NOT NULL AND resolved_at IS NOT NULL
                                  AND provider_reference <> '' AND evidence_id <> '')),
    CONSTRAINT chk_manual_task_unsuccessful CHECK (
        status NOT IN ('FAILED','CANCELLED') OR (resolved_by IS NOT NULL AND resolved_at IS NOT NULL
                                                 AND resolution_reason <> ''))
);

COMMENT ON TABLE ordering.manual_fulfilment_tasks IS
    'owner:order-management-provisioning | class:B | data_residency:required';

-- At most one open (OPEN or CLAIMED) task per provisioning record, so a record
-- can never be dispatched to the queue twice.
CREATE UNIQUE INDEX uq_manual_task_open_per_provisioning
    ON ordering.manual_fulfilment_tasks (provisioning_id)
    WHERE status IN ('OPEN','CLAIMED');

-- Queue view: tenant, optionally brand, by status, oldest first.
CREATE INDEX idx_manual_task_queue
    ON ordering.manual_fulfilment_tasks (tenant_id, brand_id, status, created_at);
CREATE INDEX idx_manual_task_tenant_order
    ON ordering.manual_fulfilment_tasks (tenant_id, order_id);

-- ─── 3. Append-only task audit trail ─────────────────────────────────────────

CREATE TABLE ordering.manual_fulfilment_task_actions (
    action_id             UUID        NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    task_id               UUID        NOT NULL,
    tenant_id             UUID        NOT NULL,
    brand_id              UUID        NOT NULL,
    action                TEXT        NOT NULL,
    from_status           TEXT        NOT NULL DEFAULT '',
    to_status             TEXT        NOT NULL,
    -- Verified JWT subject, or the usecase name for a system action.
    actor                 VARCHAR(255) NOT NULL,
    reason                TEXT        NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    created_at            TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    correlation_id        TEXT        NOT NULL DEFAULT '',
    causation_id          TEXT        NOT NULL DEFAULT '',
    trace_id              TEXT        NOT NULL DEFAULT '',
    source_system         VARCHAR(100),

    CONSTRAINT fk_manual_task_action_task_tenant
        FOREIGN KEY (task_id, tenant_id) REFERENCES ordering.manual_fulfilment_tasks (task_id, tenant_id),
    CONSTRAINT chk_manual_task_action CHECK (action IN ('CREATED','CLAIMED','RELEASED','COMPLETED','FAILED','CANCELLED'))
);

COMMENT ON TABLE ordering.manual_fulfilment_task_actions IS
    'owner:order-management-provisioning | class:B | append-only audit of manual fulfilment task actions | data_residency:required';

CREATE INDEX idx_manual_task_actions_task
    ON ordering.manual_fulfilment_task_actions (tenant_id, task_id, created_at);

CREATE OR REPLACE FUNCTION ordering.manual_task_actions_append_only()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'ordering.manual_fulfilment_task_actions is append-only: % is not permitted', TG_OP;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_manual_task_actions_append_only
    BEFORE UPDATE OR DELETE ON ordering.manual_fulfilment_task_actions
    FOR EACH ROW EXECUTE FUNCTION ordering.manual_task_actions_append_only();
