-- Migration 000021: §28 reconciliation engine — coverage and exceptions
--
-- Migration 000014 made the runner honest: with no engine configured, a due
-- profile records ENGINE_UNAVAILABLE and raises a P1 rather than reporting the
-- 1000/1000 match it used to invent.
--
-- This adds what an engine needs to be honest in the other direction. A
-- reconciliation can now actually run, and the thing that must not happen is a
-- partial comparison being recorded as a complete one.
--
-- ── Why coverage is a column ─────────────────────────────────────────────────
--
-- INT-REC-001: where a ledger effect exists, three-way reconciliation covers
-- ZoikoNex domain state, the provider statement, and the authoritative ledger.
--
-- This service can reach two of those three. Platform state is in
-- connector_invocations; the provider's own account of events is in
-- inbound_webhook_events. The authoritative ledger belongs to
-- finance-fabric-ledger, a different domain, and reading it needs that domain to
-- expose it — not a cross-schema query from here (P0-3).
--
-- So a run must record which legs it actually compared. Without that, a two-way
-- match would be indistinguishable from a three-way one in the table, and
-- "reconciled" would mean two different things on different rows. That is the
-- same failure as the fabricated match, one level subtler: not an invented
-- number, but a true number presented as answering a question it does not.

ALTER TABLE integration.reconciliation_runs
    ADD COLUMN IF NOT EXISTS legs_expected TEXT[] NOT NULL DEFAULT '{}';

ALTER TABLE integration.reconciliation_runs
    ADD COLUMN IF NOT EXISTS legs_compared TEXT[] NOT NULL DEFAULT '{}';

COMMENT ON COLUMN integration.reconciliation_runs.legs_expected IS
    'INT-REC-001: which legs the profile requires. A THREE_WAY profile expects PLATFORM, PROVIDER and LEDGER.';

COMMENT ON COLUMN integration.reconciliation_runs.legs_compared IS
    'Which legs were actually available and compared. Shorter than legs_expected means the run did not answer the question the profile asked, and the status says INCOMPLETE_COVERAGE rather than MATCHED.';

-- INCOMPLETE_COVERAGE: the comparison ran and found nothing wrong in what it
-- could see, but a leg the profile requires was unavailable. Distinct from
-- MATCHED, which asserts the profile's own question was answered, and from
-- DISCREPANCY_FOUND, which asserts breaks were found. Reporting this as MATCHED
-- is how a missing ledger becomes a clean bill of health.
ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS reconciliation_runs_status_check;

ALTER TABLE integration.reconciliation_runs
    ADD CONSTRAINT reconciliation_runs_status_check
    CHECK (status IN (
        'RUNNING',
        'MATCHED',
        'DISCREPANCY_FOUND',
        'INCOMPLETE_COVERAGE',
        'FAILED',
        'ENGINE_UNAVAILABLE'
    ));

-- A MATCHED run must have compared everything it expected. Enforced by the
-- database because it is the one claim in this table nobody should be able to
-- make loosely.
ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS ck_matched_requires_full_coverage;

ALTER TABLE integration.reconciliation_runs
    ADD CONSTRAINT ck_matched_requires_full_coverage
    CHECK (
        status <> 'MATCHED'
        OR legs_expected <@ legs_compared
    );

-- ── Exceptions (INT-REC-003) ─────────────────────────────────────────────────
--
-- "Reconciliation exceptions have owner, materiality, aging, workflow state,
-- evidence, and escalation." incidents covers escalation; this is the exception
-- itself, one row per break, so aging and materiality are queryable rather than
-- buried in an incident description.

CREATE TABLE IF NOT EXISTS integration.reconciliation_exceptions (
    exception_id          UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id                UUID          NOT NULL
                              REFERENCES integration.reconciliation_runs(run_id) ON DELETE CASCADE,
    tenant_id             UUID          NOT NULL,
    profile_id            UUID          NOT NULL,

    -- What kind of break. Each maps to a different remedy, which is why they are
    -- distinguished rather than lumped into a description string.
    exception_type        VARCHAR(50)   NOT NULL
                              CHECK (exception_type IN (
                                  -- An invocation whose outcome was never resolved. Each one
                                  -- is a subscriber whose provider state nobody knows
                                  -- (INT-API-016).
                                  'UNRESOLVED_OUTCOME',
                                  -- Same idempotency key, two different recorded outcomes.
                                  'CONFLICTING_OUTCOME',
                                  -- The provider reported an event with no corresponding
                                  -- platform record.
                                  'PROVIDER_ONLY',
                                  -- The platform believes something happened that the
                                  -- provider never confirmed.
                                  'PLATFORM_ONLY',
                                  -- Amounts differ.
                                  'VALUE_MISMATCH',
                                  -- Counts differ (INT-REC-002 completeness).
                                  'COUNT_MISMATCH'
                              )),

    -- INT-REC-003 materiality. P1 blocks period close under Finance Controls
    -- policy (INT-REC-004); the runner escalates on it.
    materiality           VARCHAR(20)   NOT NULL DEFAULT 'P3'
                              CHECK (materiality IN ('P1','P2','P3','P4')),

    -- What the break is about, in canonical terms.
    subject_type          VARCHAR(80),
    subject_reference     VARCHAR(255),
    -- Provider-side reference, for support. Diagnostic only.
    provider_reference    VARCHAR(255),

    -- Monetary difference where there is one. Integer minor units with an ISO
    -- 4217 code (INT-MON-001); NULL where the break is not monetary, which is
    -- most of them here — an unresolved provisioning outcome has no amount.
    variance_minor_units  BIGINT,
    currency_code         VARCHAR(3),

    description           VARCHAR(1000) NOT NULL,

    -- Workflow state and owner.
    status                VARCHAR(30)   NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','INVESTIGATING','RESOLVED','WRITTEN_OFF')),
    owner                 VARCHAR(255),
    resolution_note       VARCHAR(1000),
    resolved_by           VARCHAR(255),
    resolved_at           TIMESTAMPTZ,

    -- Aging is derived from this rather than stored, so it cannot go stale.
    first_detected_at     TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    last_seen_at          TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    -- How many runs have found this same break. A break seen once may be timing;
    -- a break seen twenty times is a defect.
    occurrence_count      INT           NOT NULL DEFAULT 1,

    evidence_ref          VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),

    -- A resolution must say who and why. An exception closed with no author is
    -- indistinguishable from one that was never really resolved.
    CONSTRAINT ck_exception_resolution_attributable
        CHECK (
            status NOT IN ('RESOLVED','WRITTEN_OFF')
            OR (resolved_by IS NOT NULL AND resolved_at IS NOT NULL
                AND resolution_note IS NOT NULL)
        )
);

COMMENT ON TABLE integration.reconciliation_exceptions IS
    'owner:integration-ecosystem | class:B | INT-REC-003 — one row per break, with owner, materiality, aging and workflow state.';

-- The same break found by a later run updates the existing row rather than
-- creating a second: occurrence_count and last_seen_at are what turn a list of
-- breaks into an aging report.
CREATE UNIQUE INDEX IF NOT EXISTS uq_reconciliation_exception_open
    ON integration.reconciliation_exceptions
       (profile_id, exception_type, COALESCE(subject_reference, ''))
    WHERE status IN ('OPEN','INVESTIGATING');

CREATE INDEX IF NOT EXISTS idx_reconciliation_exceptions_open
    ON integration.reconciliation_exceptions (tenant_id, status, materiality, first_detected_at);

CREATE INDEX IF NOT EXISTS idx_reconciliation_exceptions_run
    ON integration.reconciliation_exceptions (run_id);
