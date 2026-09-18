-- AI-assisted reading of a carrier's API documentation.
--
-- A proposal is evidence that an operation probably exists, not authorisation
-- to call it. It is stored separately from integration.connector_operations on
-- purpose: the capability matrix is an allowlist that authorises real calls
-- against a real carrier, and nothing reaches it without a human selecting the
-- specific rows and confirming. Merging the two tables would make "proposed"
-- and "registered" a column rather than a boundary.

CREATE TABLE IF NOT EXISTS integration.doc_proposals (
    proposal_id      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id     UUID NOT NULL REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    tenant_id        UUID NOT NULL,

    -- The submitted document is NOT stored. It is a third party's documentation,
    -- can be large, and is of no use once the operations have been extracted;
    -- the digest is enough to recognise a resubmission of the same text.
    document_digest  VARCHAR(64) NOT NULL,
    document_bytes   INT NOT NULL,

    -- Which model produced this reading, so a proposal reviewed months later
    -- says what wrote it.
    model            VARCHAR(100) NOT NULL,
    analysed_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,

    detected_auth    VARCHAR(100),
    detected_base_url VARCHAR(500),
    summary          TEXT,

    state            VARCHAR(20) NOT NULL DEFAULT 'DRAFT',
    created_by       VARCHAR(255) NOT NULL,
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    reviewed_by      VARCHAR(255),
    reviewed_at      TIMESTAMP WITH TIME ZONE,
    applied_count    INT NOT NULL DEFAULT 0,

    CONSTRAINT chk_doc_proposal_state CHECK (state IN ('DRAFT', 'APPLIED', 'DISCARDED')),
    CONSTRAINT chk_doc_proposal_applied CHECK (applied_count >= 0)
);

CREATE INDEX IF NOT EXISTS idx_doc_proposals_connector ON integration.doc_proposals (connector_id, created_at DESC);

CREATE TABLE IF NOT EXISTS integration.doc_proposal_operations (
    item_id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    proposal_id    UUID NOT NULL REFERENCES integration.doc_proposals(proposal_id) ON DELETE CASCADE,

    operation_name VARCHAR(120) NOT NULL,
    http_method    VARCHAR(10) NOT NULL,
    path_template  VARCHAR(500) NOT NULL,

    -- The effect class the analyser assigned. is_retryable is derived from it
    -- rather than stored independently, so the two cannot disagree: only READ
    -- is retryable, and a mutating call that claimed otherwise would be retried
    -- against live subscribers.
    effect         VARCHAR(30) NOT NULL,
    is_retryable   BOOLEAN NOT NULL,

    description    TEXT,

    -- The verbatim documentation snippet each operation was read from. This is
    -- what makes review possible: without it a reviewer is confirming a list of
    -- plausible-looking endpoints on trust, which is indistinguishable from not
    -- reviewing at all.
    evidence       TEXT,
    confidence     VARCHAR(10),
    concern        TEXT,

    selected       BOOLEAN NOT NULL DEFAULT FALSE,
    applied        BOOLEAN NOT NULL DEFAULT FALSE,
    skip_note      TEXT,

    created_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT chk_doc_proposal_op_method CHECK (http_method IN ('GET','POST','PUT','PATCH','DELETE')),
    CONSTRAINT chk_doc_proposal_op_effect CHECK (effect IN
        ('READ','MUTATE_REVERSIBLE','MUTATE_IRREVERSIBLE','COMMERCIAL','NOTIFY','CONFIG','BATCH_SUBMIT')),
    -- Enforces the derivation in the schema itself, not only in Go.
    CONSTRAINT chk_doc_proposal_op_retryable CHECK (is_retryable = (effect = 'READ'))
);

CREATE INDEX IF NOT EXISTS idx_doc_proposal_ops_proposal ON integration.doc_proposal_operations (proposal_id);

-- Provenance on the capability matrix itself: an operation registered from an
-- AI proposal must be distinguishable from one seeded off a written adapter
-- catalogue, for as long as it exists. Certification is what closes that gap,
-- and certification still requires exercising the operation against the
-- provider — a proposal never certifies anything.
ALTER TABLE integration.connector_operations
    ADD COLUMN IF NOT EXISTS source VARCHAR(30) NOT NULL DEFAULT 'ADAPTER_CATALOGUE',
    ADD COLUMN IF NOT EXISTS source_proposal_id UUID;

COMMENT ON COLUMN integration.connector_operations.source IS
    'ADAPTER_CATALOGUE (seeded from a written adapter) or AI_PROPOSED (read from provider documentation and confirmed by a human reviewer).';
