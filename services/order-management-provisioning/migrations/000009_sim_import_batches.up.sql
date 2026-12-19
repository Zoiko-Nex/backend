-- SIM inventory import batches (backend #192; MVNO-C business flows section 4).
--
-- A carrier export is staged as a batch before any SIM enters stock. Every
-- source row is kept with its outcome: ACCEPTED, QUARANTINED (with a reason)
-- or DUPLICATE (an ICCID repeated in the same file). The control totals are
-- enforced: source rows = accepted + quarantined + duplicate.
--
-- Approving a batch publishes its ACCEPTED rows through the existing SIM
-- import (ordering.sim_records, 000008): they arrive UNVERIFIED and are never
-- reserved until each is verified against the carrier. Rejecting a batch
-- publishes nothing. A batch is never published twice, and an import never
-- retires or releases stock.
--
-- Data class B (operational truth).

CREATE TABLE IF NOT EXISTS ordering.sim_import_batches (
    batch_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    batch_reference        VARCHAR(200) NOT NULL,
    source_account         VARCHAR(200) NOT NULL,
    source_file_name       VARCHAR(500) NOT NULL,
    source_file_sha256     CHAR(64)     NOT NULL,
    snapshot_at            TIMESTAMP WITH TIME ZONE NOT NULL,
    total_rows             INT          NOT NULL,
    accepted_rows          INT          NOT NULL,
    quarantined_rows       INT          NOT NULL,
    duplicate_rows         INT          NOT NULL,
    -- Filled on approval, from the publication's own answer.
    published_rows         INT,
    already_held_rows      INT,
    refused_other_tenant   INT,
    staged_by              VARCHAR(255) NOT NULL,
    decided_by             VARCHAR(255),
    decided_at             TIMESTAMP WITH TIME ZONE,
    decision_note          VARCHAR(2000),
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'STAGED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_sim_import_batch_status CHECK (status IN ('STAGED','APPROVED','REJECTED')),
    CONSTRAINT chk_sim_import_batch_totals CHECK (
        total_rows >= 0 AND accepted_rows >= 0 AND quarantined_rows >= 0 AND duplicate_rows >= 0
        AND total_rows = accepted_rows + quarantined_rows + duplicate_rows),
    CONSTRAINT chk_sim_import_batch_decision CHECK (
        (status = 'STAGED' AND decided_at IS NULL)
        OR (status <> 'STAGED' AND decided_at IS NOT NULL AND decided_by IS NOT NULL AND decision_note IS NOT NULL)),
    CONSTRAINT chk_sim_import_batch_published CHECK (status = 'APPROVED' OR published_rows IS NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_import_batch_reference
    ON ordering.sim_import_batches (tenant_id, batch_reference) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sim_import_batches_tenant
    ON ordering.sim_import_batches (tenant_id, brand_id, created_at DESC);

CREATE TABLE IF NOT EXISTS ordering.sim_import_rows (
    row_id                 UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id               UUID         NOT NULL REFERENCES ordering.sim_import_batches(batch_id) ON DELETE RESTRICT,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    row_number             INT          NOT NULL,
    -- As given in the source file: an ICCID is a string, never a number.
    iccid                  VARCHAR(40)  NOT NULL,
    eid                    VARCHAR(64)  NOT NULL DEFAULT '',
    sim_type               VARCHAR(20)  NOT NULL DEFAULT '',
    provider_status        VARCHAR(100) NOT NULL DEFAULT '',
    outcome                VARCHAR(20)  NOT NULL,
    reason                 VARCHAR(50)  NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'STAGED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_sim_import_row_outcome CHECK (outcome IN ('ACCEPTED','QUARANTINED','DUPLICATE')),
    CONSTRAINT chk_sim_import_row_reason  CHECK ((outcome = 'ACCEPTED') = (reason = '')),
    CONSTRAINT chk_sim_import_row_status  CHECK (status IN ('STAGED'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_import_row_number
    ON ordering.sim_import_rows (batch_id, row_number);

CREATE INDEX IF NOT EXISTS idx_sim_import_rows_outcome
    ON ordering.sim_import_rows (tenant_id, batch_id, outcome, row_number);

COMMENT ON TABLE ordering.sim_import_batches IS
    'owner:order-management-provisioning | class:B | data_residency:required';
COMMENT ON TABLE ordering.sim_import_rows IS
    'owner:order-management-provisioning | class:B | data_residency:required';
