-- Incidents become workable (ZN-INT-IDD-001 G7, RUNBOOK §8.6).
--
-- Connector alerts and reconciliation escalations open incidents, and an open
-- incident suppresses the next one for the same tenant, partner and title. With
-- no way to move an incident on, a condition that recurred after the first
-- alert was never reported again. These columns let a person take an incident
-- (owner), resolve it with a note saying what was found, and close it — each
-- change attributed.
--
-- Additive only: code built for schema 27 never reads these columns.

ALTER TABLE integration.incidents
    ADD COLUMN IF NOT EXISTS owner           VARCHAR(255),
    ADD COLUMN IF NOT EXISTS resolved_by     VARCHAR(255),
    ADD COLUMN IF NOT EXISTS resolution_note VARCHAR(1000),
    ADD COLUMN IF NOT EXISTS updated_at      TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS updated_by      VARCHAR(255);

-- A resolution must say who, when and why, as on reconciliation_exceptions.
-- NOT VALID: rows written before this migration carry no attribution and are
-- left as they are; every row written from now on is checked.
ALTER TABLE integration.incidents
    ADD CONSTRAINT ck_incident_resolution_attributable
    CHECK (
        status NOT IN ('RESOLVED','CLOSED')
        OR (resolved_by IS NOT NULL AND resolved_at IS NOT NULL AND resolution_note IS NOT NULL)
    ) NOT VALID;

-- Serves the "is one already open" check made on every alert evaluation.
CREATE INDEX IF NOT EXISTS idx_incidents_open_title
    ON integration.incidents (tenant_id, partner_name, title)
    WHERE status IN ('OPEN','INVESTIGATING');
