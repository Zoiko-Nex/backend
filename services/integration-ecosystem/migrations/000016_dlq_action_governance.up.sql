-- Migration 000016: INT-REL-005/006 — replay and write-off are governed actions
--
-- POST /v1/dlq/{id}/reprocess and POST /v1/dlq/{id}/write-off were registered
-- with a bare HandleFunc rather than the scoped() wrapper every neighbouring
-- mutating route uses. Neither took a reason or a case reference, neither
-- recorded who did it, and neither produced evidence.
--
-- INT-REL-005 requires replay to be an authorized operator action carrying a
-- reason and case reference, producing evidence, and re-evaluating current
-- policy before execution. INT-REL-006 requires maker-checker where the action
-- is classified high risk.
--
-- A write-off is that: it abandons a failed message permanently, and it was one
-- unscoped POST with no body.

CREATE TABLE IF NOT EXISTS integration.dlq_actions (
    action_id             UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    dlq_id                UUID          NOT NULL
                              REFERENCES integration.dlq_records(dlq_id) ON DELETE CASCADE,
    tenant_id             UUID          NOT NULL,
    action_type           VARCHAR(20)   NOT NULL CHECK (action_type IN ('REPLAY','WRITE_OFF')),
    -- INT-REL-005: not optional. An action nobody can explain later is not
    -- evidence of anything.
    reason                VARCHAR(1000) NOT NULL CHECK (length(btrim(reason)) >= 10),
    case_reference        VARCHAR(120)  NOT NULL CHECK (length(btrim(case_reference)) > 0),
    requested_by          VARCHAR(255)  NOT NULL,
    requested_at          TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    approved_by           VARCHAR(255),
    approved_at           TIMESTAMPTZ,
    status                VARCHAR(20)   NOT NULL DEFAULT 'PENDING_APPROVAL'
                              CHECK (status IN ('PENDING_APPROVAL','EXECUTED','REJECTED')),
    executed_at           TIMESTAMPTZ,
    correlation_id        VARCHAR(255),

    -- INT-REL-006 maker-checker, enforced by the database rather than by a
    -- service check. connector_activation_approvals already establishes this
    -- pattern here: a constraint holds whichever code path reaches the table,
    -- including a future one that forgets.
    CONSTRAINT ck_dlq_action_maker_checker
        CHECK (approved_by IS NULL OR btrim(lower(approved_by)) <> btrim(lower(requested_by))),

    -- A REPLAY is single-actor and executes immediately; a WRITE_OFF cannot
    -- reach EXECUTED without a second identity having approved it.
    CONSTRAINT ck_dlq_writeoff_requires_approval
        CHECK (
            action_type <> 'WRITE_OFF'
            OR status <> 'EXECUTED'
            OR approved_by IS NOT NULL
        )
);

COMMENT ON TABLE integration.dlq_actions IS
    'owner:integration-ecosystem | class:B | INT-REL-005/006 — every replay and write-off, with reason, case reference and the identities involved.';

COMMENT ON CONSTRAINT ck_dlq_action_maker_checker ON integration.dlq_actions IS
    'INT-REL-006: the approver cannot be the requester. Granting both scopes to one identity therefore surfaces as a rejected write rather than as a silently self-approved write-off.';

CREATE INDEX IF NOT EXISTS idx_dlq_actions_record
    ON integration.dlq_actions (dlq_id, requested_at DESC);

CREATE INDEX IF NOT EXISTS idx_dlq_actions_pending
    ON integration.dlq_actions (tenant_id, requested_at)
    WHERE status = 'PENDING_APPROVAL';
