-- Evidence Ledger Service — Primary Schema
-- Service: evidence-ledger
-- ADR: ZN-ADR-012 (Evidence Ledger Cryptography)
-- Class: A — append-only, no UPDATE, no DELETE, ever.
--
-- This is the most security-critical schema in ZoikoNex.
-- The database user for this service has INSERT permission only.
-- UPDATE and DELETE are blocked by PostgreSQL role and trigger.

CREATE SCHEMA IF NOT EXISTS evidence;

-- ─── Evidence Records ─────────────────────────────────────────────────────────
-- Each row is one immutable evidence record linked into a cryptographic hash chain.
-- chain_sequence is a monotonically increasing gapless counter managed by a sequence lock.

CREATE SEQUENCE IF NOT EXISTS evidence.chain_sequence_seq START 1 INCREMENT 1;

CREATE TABLE IF NOT EXISTS evidence.records (
    -- Identity
    evidence_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           UUID         NOT NULL,
    brand_id            UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    chain_sequence      BIGINT       NOT NULL UNIQUE DEFAULT nextval('evidence.chain_sequence_seq'),

    -- Source reference
    aggregate_type      VARCHAR(100) NOT NULL,   -- e.g. 'Invoice', 'Payment', 'RatedCharge', 'KYCApproval'
    aggregate_id        UUID         NOT NULL,
    producer_service    VARCHAR(100) NOT NULL,   -- e.g. 'billing-invoice'
    event_id            UUID,                    -- originating event_id if applicable

    -- Context
    occurred_at         TIMESTAMPTZ  NOT NULL,
    recorded_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    jurisdiction_code   VARCHAR(50),
    data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    correlation_id      UUID,
    causation_id        UUID,
    policy_version_id   VARCHAR(100),

    -- Payload (canonical JSON — keys sorted, no whitespace)
    payload_json        JSONB        NOT NULL,

    -- Cryptographic chain (ZN-ADR-012)
    -- SHA-256 hex of canonical payload_json (RFC 8785 / JCS)
    payload_hash        CHAR(64)     NOT NULL,
    -- payload_hash of the record at chain_sequence - 1
    -- Genesis record (sequence = 1) uses '0000...0000' (64 zeros)
    previous_hash       CHAR(64)     NOT NULL,
    -- Merkle root of the current batch (populated by the batch anchor job)
    merkle_root         CHAR(64),

    -- KMS/HSM signature
    -- Key identifier: AWS KMS ARN or HashiCorp Vault Transit key path
    signing_key_id      VARCHAR(500) NOT NULL,
    -- Algorithm: RSASSA_PKCS1_V1_5_SHA_256 or ECDSA_SHA_256
    signing_algorithm   VARCHAR(50)  NOT NULL DEFAULT 'RSASSA_PKCS1_V1_5_SHA_256',
    -- Base64-encoded signature over:
    --   signing_input = payload_hash || "|" || previous_hash || "|" || chain_sequence::text
    signature           TEXT         NOT NULL,

    -- Mandatory baseline fields (Appendix A)
    source_system       VARCHAR(100),
    created_by          VARCHAR(255) NOT NULL DEFAULT 'SYSTEM'
);

COMMENT ON TABLE evidence.records IS
    'owner:evidence-ledger | class:A | data_residency:required';

COMMENT ON COLUMN evidence.records.chain_sequence IS
    'Monotonically increasing, gapless counter. A gap in chain_sequence indicates a deleted record (CHAIN_BREAK).';

COMMENT ON COLUMN evidence.records.payload_hash IS
    'SHA-256 hex digest of canonical JSON (RFC 8785). Used to detect record tampering.';

COMMENT ON COLUMN evidence.records.previous_hash IS
    'payload_hash of the preceding chain record. Genesis record uses 64 hex zeros. Links records into a tamper-evident chain.';

COMMENT ON COLUMN evidence.records.signature IS
    'KMS/HSM signature over (payload_hash || "|" || previous_hash || "|" || chain_sequence). Base64-encoded.';

-- Indexes for efficient chain traversal and aggregate lookup
CREATE UNIQUE INDEX IF NOT EXISTS idx_evidence_chain_seq    ON evidence.records (chain_sequence);
CREATE INDEX        IF NOT EXISTS idx_evidence_tenant       ON evidence.records (tenant_id, recorded_at DESC);
CREATE INDEX        IF NOT EXISTS idx_evidence_aggregate    ON evidence.records (aggregate_type, aggregate_id);
CREATE INDEX        IF NOT EXISTS idx_evidence_producer     ON evidence.records (producer_service, recorded_at DESC);

-- ─── Tamper Protection Trigger ────────────────────────────────────────────────
-- Belt-and-suspenders: even if the application user somehow gains UPDATE/DELETE
-- rights, this trigger raises an exception to block the operation.

CREATE OR REPLACE FUNCTION evidence.prevent_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION
        'EVIDENCE_IMMUTABILITY_VIOLATION: evidence.records is append-only. '
        'UPDATE and DELETE are prohibited by ZN-ADR-012. '
        'Evidence ID: %, Chain Seq: %',
        OLD.evidence_id, OLD.chain_sequence;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_evidence_no_update
    BEFORE UPDATE ON evidence.records
    FOR EACH ROW EXECUTE FUNCTION evidence.prevent_mutation();

CREATE TRIGGER trg_evidence_no_delete
    BEFORE DELETE ON evidence.records
    FOR EACH ROW EXECUTE FUNCTION evidence.prevent_mutation();

-- ─── Verification Log ─────────────────────────────────────────────────────────
-- Records every verification request (for auditing who verified what and when).
-- This table IS mutable (it is Class C — derived/rebuildable).

CREATE TABLE IF NOT EXISTS evidence.verification_log (
    verification_id     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    evidence_id         UUID        NOT NULL,
    verified_by_service VARCHAR(100) NOT NULL,
    verification_type   VARCHAR(50)  NOT NULL   -- 'SINGLE', 'CHAIN_RANGE'
                            CHECK (verification_type IN ('SINGLE', 'CHAIN_RANGE')),
    result              VARCHAR(50)  NOT NULL   -- 'VALID', 'TAMPERED', 'CHAIN_BREAK', 'SIGNATURE_INVALID'
                            CHECK (result IN ('VALID','TAMPERED','CHAIN_BREAK','SIGNATURE_INVALID')),
    chain_from_seq      BIGINT,
    chain_to_seq        BIGINT,
    detail              TEXT,
    verified_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    correlation_id      UUID,
    tenant_id           UUID         NOT NULL
);

COMMENT ON TABLE evidence.verification_log IS
    'owner:evidence-ledger | class:C | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_verif_log_evidence ON evidence.verification_log (evidence_id, verified_at DESC);
CREATE INDEX IF NOT EXISTS idx_verif_log_tenant   ON evidence.verification_log (tenant_id, verified_at DESC);

-- ─── Merkle Anchor Log ────────────────────────────────────────────────────────
-- Records each Merkle batch anchoring operation (external timestamp).

CREATE TABLE IF NOT EXISTS evidence.merkle_anchors (
    anchor_id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_from_seq      BIGINT      NOT NULL,
    batch_to_seq        BIGINT      NOT NULL,
    merkle_root         CHAR(64)    NOT NULL,
    anchor_type         VARCHAR(50) NOT NULL DEFAULT 'INTERNAL'
                            CHECK (anchor_type IN ('INTERNAL','S3_OBJECT','EXTERNAL_TIMESTAMP')),
    anchor_reference    TEXT,       -- e.g. S3 object key or external timestamp service ID
    anchored_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    signing_key_id      VARCHAR(500) NOT NULL,
    anchor_signature    TEXT        NOT NULL
);

COMMENT ON TABLE evidence.merkle_anchors IS
    'owner:evidence-ledger | class:A | data_residency:required';
