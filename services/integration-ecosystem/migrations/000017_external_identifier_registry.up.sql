-- Migration 000017: §9 External Identifier Registry — the columns it was missing
--
-- integration.external_identifiers was created by migration 000009 and has never
-- had a single line of Go referencing it. So §9 was a table and nothing else:
-- no registry, no conflict detection (INT-MAP-004), no lineage (INT-MAP-006),
-- and no way to tombstone a mapping when a partner is decommissioned
-- (INT-LCM-007).
--
-- Three things were also absent from the shape itself.

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. State. INT-MAP-003 lists it among the fields the registry stores, and
--    INT-LCM-007 requires ExternalIdentifier tombstoning on decommissioning —
--    which is not a delete: INT-LCM-008 says decommissioning never removes
--    legally or financially required evidence.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS state VARCHAR(20) NOT NULL DEFAULT 'ACTIVE'
        CHECK (state IN ('ACTIVE','SUPERSEDED','TOMBSTONED'));

COMMENT ON COLUMN integration.external_identifiers.state IS
    'INT-LCM-007: a decommissioned mapping is TOMBSTONED, never deleted — the evidence of what it once pointed at has to survive.';

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. Which connection produced it, and the lineage INT-MAP-006 requires:
--    source partner/interface, the source event/file/message reference, and the
--    mapping version in force.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS connection_id UUID
        REFERENCES integration.integration_connections(connection_id) ON DELETE SET NULL;

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS interface_id UUID;

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS source_reference VARCHAR(255);

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS mapping_version VARCHAR(40);

ALTER TABLE integration.external_identifiers
    ADD COLUMN IF NOT EXISTS correlation_id VARCHAR(255);

COMMENT ON COLUMN integration.external_identifiers.source_reference IS
    'INT-MAP-006: the event, file or message this mapping was derived from.';

COMMENT ON COLUMN integration.external_identifiers.mapping_version IS
    'INT-MAP-006: the MappingDefinition version in force when it was recorded (INT-ARC-012).';

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. The uniqueness that makes INT-MAP-004 a hard conflict.
--
-- uq_external_identifier covered every row for all time, which is both too
-- strict and too loose. Too strict: a tombstoned mapping permanently blocked
-- re-registering that external id, even though the partner scope it belonged to
-- is over. Too loose: INT-MAP-004 is about reuse "inside the same effective
-- partner scope", so the constraint should bind active rows.
--
-- A partial unique index on ACTIVE rows expresses exactly that, and makes the
-- conflict a database refusal rather than a check the service has to remember.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.external_identifiers
    DROP CONSTRAINT IF EXISTS uq_external_identifier;

CREATE UNIQUE INDEX IF NOT EXISTS uq_external_identifier_active
    ON integration.external_identifiers (tenant_id, partner_id, external_resource_type, external_id)
    WHERE state = 'ACTIVE';

COMMENT ON INDEX integration.uq_external_identifier_active IS
    'INT-MAP-004: an external id resolving to a second canonical resource in the same active partner scope is a hard conflict, never a silent overwrite.';

-- INT-MAP-001 in the other direction: the registry is also read canonical-first,
-- to answer "what does this partner call our order".
CREATE INDEX IF NOT EXISTS idx_external_ids_canonical_active
    ON integration.external_identifiers (tenant_id, canonical_resource_type, canonical_id)
    WHERE state = 'ACTIVE';
