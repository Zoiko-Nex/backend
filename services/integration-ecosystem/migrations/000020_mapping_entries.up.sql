-- Migration 000020: INT-ARC-012 — somewhere to put the actual mappings
--
-- integration_mapping_versions has existed since migration 000010 and holds a
-- mapping's identity: name, version, source and target schema, a spec URL and
-- hash, and an is_registered flag whose comment reads "unregistered mappings
-- embedded only in code are a certification failure".
--
-- What it has never had is the mappings. It records that a MappingDefinition
-- exists and where its document lives; it cannot answer "what provider plan code
-- does product prod_unlimited correspond to". So every mapping in this service
-- was either absent or embedded in code — the exact thing the flag was added to
-- forbid.
--
-- It also had no writer at all: one SELECT in ext.go and nothing else. The
-- registry was a table and a comment.
--
-- This is the blocker on certification gate G4 for ZN-INT-IDD-001. The Nexus
-- adapter's PlanMapper interface refuses an unmapped product rather than
-- defaulting — correct, and it means no activation can resolve a plan until these
-- rows exist.

CREATE TABLE IF NOT EXISTS integration.integration_mapping_entries (
    entry_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    mapping_id            UUID         NOT NULL
                              REFERENCES integration.integration_mapping_versions(mapping_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,

    -- What kind of thing is being mapped. Kept explicit rather than inferred from
    -- the mapping name: a plan and a feature are different translation domains,
    -- and the same provider string can legitimately appear in both.
    entry_kind            VARCHAR(40)  NOT NULL
                              CHECK (entry_kind IN ('PLAN','FEATURE','BILLING_CODE','STATUS','RESULT_CODE')),

    -- The ZoikoNex side. A canonical product, feature or status reference.
    canonical_value       VARCHAR(255) NOT NULL,
    -- The provider side. A T-Mobile plan code, a SOC, a status string.
    provider_value        VARCHAR(255) NOT NULL,

    -- INT-MAP-005 requires a mapping to define its transformations and
    -- validation. Most of these are direct value substitutions; anything that
    -- needs more says so here rather than being implied by the pair.
    notes                 VARCHAR(500),

    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    correlation_id        VARCHAR(255)
);

COMMENT ON TABLE integration.integration_mapping_entries IS
    'owner:integration-ecosystem | class:B | INT-ARC-012 — the contents of a registered MappingDefinition. integration_mapping_versions holds its identity; this holds what it actually maps.';

-- ─────────────────────────────────────────────────────────────────────────────
-- Both directions must be unambiguous.
--
-- The forward index is obvious: one canonical product cannot mean two provider
-- plans, or an activation would have to choose.
--
-- The reverse index matters just as much and is easier to omit. If two canonical
-- products both mapped to TMO_UNL_50, then reading a subscriber back from the
-- provider could not say which product they are on — and the adapter's
-- ToCanonicalPlan would have to guess. A guess there misreports what a customer
-- bought, which reaches revenue assurance as a discrepancy nobody can explain.
--
-- Partial on is_active so a superseded entry does not block a corrected one.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE UNIQUE INDEX IF NOT EXISTS uq_mapping_entry_forward
    ON integration.integration_mapping_entries (mapping_id, entry_kind, canonical_value)
    WHERE is_active;

CREATE UNIQUE INDEX IF NOT EXISTS uq_mapping_entry_reverse
    ON integration.integration_mapping_entries (mapping_id, entry_kind, provider_value)
    WHERE is_active;

COMMENT ON INDEX integration.uq_mapping_entry_reverse IS
    'A provider value must resolve to exactly one canonical value. Without this, reading a subscriber back could not say which product they are on, and the adapter would have to guess.';

CREATE INDEX IF NOT EXISTS idx_mapping_entries_lookup
    ON integration.integration_mapping_entries (mapping_id, entry_kind, is_active);

-- ─────────────────────────────────────────────────────────────────────────────
-- Who registered a mapping, and when.
--
-- is_registered is the assertion that a mapping was reviewed before production
-- use. INT-MON-006 requires a financial mapping change to have independent
-- review, and a plan mapping is a financial mapping — it decides what a
-- subscriber is billed for. An assertion with no attributable author is not one.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.integration_mapping_versions
    ADD COLUMN IF NOT EXISTS registered_by VARCHAR(255);

ALTER TABLE integration.integration_mapping_versions
    ADD COLUMN IF NOT EXISTS registered_at TIMESTAMPTZ;

ALTER TABLE integration.integration_mapping_versions
    ADD COLUMN IF NOT EXISTS created_by VARCHAR(255);

ALTER TABLE integration.integration_mapping_versions
    ADD COLUMN IF NOT EXISTS connector_id UUID
        REFERENCES integration.connectors(connector_id) ON DELETE CASCADE;

COMMENT ON COLUMN integration.integration_mapping_versions.registered_by IS
    'INT-ARC-012/INT-MON-006: who asserted this mapping is fit for production. NULL means unregistered, and an unregistered mapping does not resolve.';

COMMENT ON COLUMN integration.integration_mapping_versions.connector_id IS
    'Which connector this mapping translates for. Nullable because mappings created before this column exist; new ones set it, and resolution requires it.';

-- The constraint that makes is_registered mean something: it cannot be true
-- without an author. A flag anyone can set with no attribution is decoration.
ALTER TABLE integration.integration_mapping_versions
    DROP CONSTRAINT IF EXISTS ck_mapping_registration_attributable;

ALTER TABLE integration.integration_mapping_versions
    ADD CONSTRAINT ck_mapping_registration_attributable
    CHECK (is_registered = FALSE OR (registered_by IS NOT NULL AND registered_at IS NOT NULL));

CREATE INDEX IF NOT EXISTS idx_mapping_versions_connector
    ON integration.integration_mapping_versions (connector_id, is_registered, is_active);
