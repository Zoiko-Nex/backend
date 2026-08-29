-- Migration 000018: INT-LCM-001 lifecycle and INT-ARC-015 scope
--
-- Two gaps, one of which lets the certification flow be skipped entirely.
--
-- ── The lifecycle ────────────────────────────────────────────────────────────
--
-- INT-LCM-001:
--
--   DRAFT → CONTRACTED → SANDBOX → CERTIFIED → ACTIVE ↔ SUSPENDED
--                                            → DECOMMISSIONING → ARCHIVED
--
-- The column allowed DRAFT, ACTIVE, SUSPENDED and RETIRED. So the four states
-- between DRAFT and ACTIVE — the ones certification happens in — could not be
-- represented, and the domain's Activate() accordingly went DRAFT → ACTIVE
-- directly.
--
-- That matters because there IS a certification flow here: activation-requests,
-- qualification, approvals and a maker-checker activation whose two-identity
-- rule is a DB constraint. Its comment says "this is the only path that flips a
-- connector to ACTIVE". It was not. POST /v1/connectors/{id}/activate was
-- registered with a bare HandleFunc, carried no scope, and called Activate()
-- straight from DRAFT — so every §11 gate could be skipped by one call, while
-- the code asserted it could not be.
--
-- With CERTIFIED in the constraint, ACTIVE becomes reachable only from CERTIFIED
-- or SUSPENDED, and only the approval flow issues CERTIFIED.
--
-- RETIRED stays permitted. Existing rows carry it, and rewriting historical
-- state to fit a new vocabulary is not a migration this should be doing. It is
-- terminal exactly as ARCHIVED is; new decommissioning uses the INT-LCM-001
-- names.

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_status_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_status_check
    CHECK (status IN (
        'DRAFT',
        'CONTRACTED',
        'SANDBOX',
        'CERTIFIED',
        'ACTIVE',
        'SUSPENDED',
        'DECOMMISSIONING',
        'ARCHIVED',
        'RETIRED'
    ));

COMMENT ON COLUMN integration.connectors.status IS
    'INT-LCM-001: DRAFT → CONTRACTED → SANDBOX → CERTIFIED → ACTIVE ↔ SUSPENDED → DECOMMISSIONING → ARCHIVED. Only ACTIVE processes production traffic, and ACTIVE is reachable only from CERTIFIED or SUSPENDED. RETIRED is the pre-existing terminal state, kept for rows that already carry it.';

-- Certification evidence, so INT-LCM-004 can be answered from the row rather
-- than by joining back through the activation records every time.
ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS certified_at TIMESTAMPTZ;

ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS certified_by VARCHAR(255);

COMMENT ON COLUMN integration.connectors.certified_at IS
    'INT-LCM-004: when the applicable G1-G8 gates passed. NULL means the connector has never been certified and cannot become ACTIVE.';

-- ── Scope ────────────────────────────────────────────────────────────────────
--
-- INT-ARC-015: every integration object declares PLATFORM, PARTNER or TENANT.
-- Every table here is tenant_id NOT NULL, so a platform- or partner-scoped
-- connector could not be expressed at all and a shared partner connection had
-- nowhere to live.
--
-- tenant_id stays NOT NULL rather than becoming nullable. INT-ARC-016 is
-- explicit that shared infrastructure never implies cross-tenant data
-- authority, so a PLATFORM-scoped row keeps an owning tenant for its
-- configuration; what changes is that its scope is declared rather than assumed,
-- and record-level resolution decides who its traffic belongs to
-- (integration.tenant_routing_keys, migration 000015).

ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS scope_type VARCHAR(20) NOT NULL DEFAULT 'TENANT'
        CHECK (scope_type IN ('PLATFORM','PARTNER','TENANT'));

COMMENT ON COLUMN integration.connectors.scope_type IS
    'INT-ARC-015. TENANT is the default and the safe one: a connector serves the tenant that owns it unless it has been deliberately declared shared.';

ALTER TABLE integration.integration_connections
    ADD COLUMN IF NOT EXISTS scope_type VARCHAR(20) NOT NULL DEFAULT 'TENANT'
        CHECK (scope_type IN ('PLATFORM','PARTNER','TENANT'));

COMMENT ON COLUMN integration.integration_connections.scope_type IS
    'INT-ARC-015. A SHARED_PARTNER_MULTI_TENANT connection_mode is expected to carry PARTNER or PLATFORM scope; the mode says how traffic is routed, the scope says whose infrastructure it is.';

CREATE INDEX IF NOT EXISTS idx_connectors_scope
    ON integration.connectors (scope_type, status);
