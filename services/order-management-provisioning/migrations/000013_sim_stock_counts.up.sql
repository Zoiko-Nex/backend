-- Physical SIM stock counts and their reconciliation (issue #192).
--
-- One stock count is a complete count of one location of one brand: the
-- ICCIDs found there, who counted them and when, and control totals. When the
-- count is submitted it is compared, in one REPEATABLE READ transaction, with
-- the brand's sim_records and custody, and the differences are kept as
-- findings: a dated snapshot of what was observed.
--
-- Reconciliation never changes a SIM: status, provider verification,
-- reservation and custody are only read. A correction is made by a person
-- through the existing workflows, and a corrected count is a new count.
--
-- All three tables are immutable: UPDATE, DELETE and TRUNCATE are refused by
-- triggers (the repository has no database-role setup to revoke privileges
-- through, so the refusal lives in the tables themselves). A row and its count
-- are tied by (count_id, tenant_id, brand_id), so a line or finding can never
-- belong to another tenant's or brand's count.

CREATE TABLE IF NOT EXISTS ordering.sim_stock_counts (
    count_id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                 UUID         NOT NULL,
    brand_id                  UUID         NOT NULL,
    location_code             VARCHAR(100) NOT NULL,
    count_reference           VARCHAR(200) NOT NULL,
    -- SHA-256 of the submitted payload: the same reference with another
    -- payload is refused; the same payload returns this count.
    payload_sha256            CHAR(64)     NOT NULL,
    counted_by                VARCHAR(255) NOT NULL,
    counted_at                TIMESTAMP WITH TIME ZONE NOT NULL,
    declared_total            INT          NOT NULL,
    line_count                INT          NOT NULL,
    valid_lines               INT          NOT NULL,
    invalid_lines             INT          NOT NULL,
    duplicate_lines           INT          NOT NULL,
    distinct_iccids           INT          NOT NULL,
    invalid_iccid_findings            INT  NOT NULL,
    duplicate_in_count_findings       INT  NOT NULL,
    counted_not_registered_findings   INT  NOT NULL,
    counted_custody_mismatch_findings INT  NOT NULL,
    registered_not_counted_findings   INT  NOT NULL,
    in_stock_not_verified_findings    INT  NOT NULL,
    lost_or_retired_assigned_findings INT  NOT NULL,
    reconciled_at             TIMESTAMP WITH TIME ZONE NOT NULL,
    jurisdiction_code         VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code              CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region     VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                    VARCHAR(20)  NOT NULL DEFAULT 'RECONCILED',
    version                   INT          NOT NULL DEFAULT 1,
    created_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by                VARCHAR(255) NOT NULL,
    updated_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by                VARCHAR(255),
    deleted_at                TIMESTAMP WITH TIME ZONE,
    deleted_by                VARCHAR(255),
    correlation_id            VARCHAR(255),
    causation_id              VARCHAR(255),
    source_system             VARCHAR(100),
    trace_id                  VARCHAR(255),
    evidence_id               VARCHAR(255),
    CONSTRAINT uq_sim_stock_count_scope UNIQUE (count_id, tenant_id, brand_id),
    CONSTRAINT chk_sim_stock_count_status CHECK (status IN ('RECONCILED')),
    CONSTRAINT chk_sim_stock_count_location CHECK (
        location_code ~ '^[ -~]{1,100}$' AND location_code = upper(btrim(location_code))),
    CONSTRAINT chk_sim_stock_count_reference CHECK (btrim(count_reference) <> ''),
    CONSTRAINT chk_sim_stock_count_counted_by CHECK (btrim(counted_by) <> ''),
    CONSTRAINT chk_sim_stock_count_payload CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT chk_sim_stock_count_totals CHECK (
        declared_total BETWEEN 1 AND 50000
        AND line_count = declared_total
        AND valid_lines >= 0 AND invalid_lines >= 0 AND duplicate_lines >= 0
        AND line_count = valid_lines + invalid_lines + duplicate_lines
        AND distinct_iccids = valid_lines
        AND invalid_iccid_findings = invalid_lines
        AND duplicate_in_count_findings BETWEEN 0 AND duplicate_lines
        AND counted_not_registered_findings >= 0
        AND counted_custody_mismatch_findings >= 0
        AND counted_not_registered_findings + counted_custody_mismatch_findings <= distinct_iccids
        AND registered_not_counted_findings >= 0
        AND in_stock_not_verified_findings >= 0
        AND lost_or_retired_assigned_findings >= 0),
    CONSTRAINT chk_sim_stock_count_times CHECK (counted_at <= reconciled_at)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_stock_count_reference
    ON ordering.sim_stock_counts (tenant_id, brand_id, count_reference);

CREATE INDEX IF NOT EXISTS idx_sim_stock_counts_brand
    ON ordering.sim_stock_counts (tenant_id, brand_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_sim_stock_counts_location
    ON ordering.sim_stock_counts (tenant_id, brand_id, location_code, created_at DESC);

CREATE TABLE IF NOT EXISTS ordering.sim_stock_count_lines (
    line_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    count_id               UUID         NOT NULL,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    line_number            INT          NOT NULL,
    -- As submitted (at most 64 characters kept), and the ICCID it normalises
    -- to ('' when INVALID).
    submitted_iccid        VARCHAR(64)  NOT NULL,
    iccid                  VARCHAR(40)  NOT NULL,
    outcome                VARCHAR(20)  NOT NULL,
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'RECORDED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255) NOT NULL,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT fk_sim_stock_count_line_count FOREIGN KEY (count_id, tenant_id, brand_id)
        REFERENCES ordering.sim_stock_counts (count_id, tenant_id, brand_id),
    CONSTRAINT chk_sim_stock_count_line_number CHECK (line_number >= 1),
    CONSTRAINT chk_sim_stock_count_line_outcome CHECK (outcome IN ('VALID','INVALID','DUPLICATE')),
    CONSTRAINT chk_sim_stock_count_line_iccid CHECK ((outcome = 'INVALID') = (iccid = '')),
    CONSTRAINT chk_sim_stock_count_line_status CHECK (status IN ('RECORDED'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_stock_count_line_number
    ON ordering.sim_stock_count_lines (count_id, line_number);

CREATE INDEX IF NOT EXISTS idx_sim_stock_count_lines_outcome
    ON ordering.sim_stock_count_lines (tenant_id, brand_id, count_id, outcome, line_number);

CREATE TABLE IF NOT EXISTS ordering.sim_stock_count_findings (
    finding_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    count_id                  UUID         NOT NULL,
    tenant_id                 UUID         NOT NULL,
    brand_id                  UUID         NOT NULL,
    category                  VARCHAR(40)  NOT NULL,
    scope                     VARCHAR(10)  NOT NULL,
    iccid                     VARCHAR(64)  NOT NULL,
    line_numbers              INT[]        NOT NULL DEFAULT '{}',
    -- The brand's SIM as observed when the count was reconciled (NULL when no
    -- SIM of the brand matches). sim_records is never changed.
    sim_id                    UUID,
    observed_status           TEXT,
    observed_verification     TEXT,
    observed_custody_state    TEXT,
    observed_custody_location TEXT,
    observed_sim_type         TEXT,
    observed_assigned         BOOLEAN,
    observed_order_id         UUID,
    jurisdiction_code         VARCHAR(50)  NOT NULL DEFAULT 'US',
    country_code              CHAR(2)      NOT NULL DEFAULT 'US',
    data_residency_region     VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                    VARCHAR(20)  NOT NULL DEFAULT 'RECORDED',
    version                   INT          NOT NULL DEFAULT 1,
    created_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by                VARCHAR(255) NOT NULL,
    updated_at                TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by                VARCHAR(255),
    deleted_at                TIMESTAMP WITH TIME ZONE,
    deleted_by                VARCHAR(255),
    correlation_id            VARCHAR(255),
    causation_id              VARCHAR(255),
    source_system             VARCHAR(100),
    trace_id                  VARCHAR(255),
    evidence_id               VARCHAR(255),
    CONSTRAINT fk_sim_stock_count_finding_count FOREIGN KEY (count_id, tenant_id, brand_id)
        REFERENCES ordering.sim_stock_counts (count_id, tenant_id, brand_id),
    CONSTRAINT chk_sim_stock_count_finding_category CHECK (category IN (
        'INVALID_ICCID','DUPLICATE_IN_COUNT','COUNTED_NOT_REGISTERED','COUNTED_CUSTODY_MISMATCH',
        'REGISTERED_NOT_COUNTED','IN_STOCK_NOT_VERIFIED','LOST_OR_RETIRED_ASSIGNED')),
    CONSTRAINT chk_sim_stock_count_finding_scope CHECK (scope IN ('LOCATION','BRAND')),
    CONSTRAINT chk_sim_stock_count_finding_category_scope CHECK (
        (category = 'LOST_OR_RETIRED_ASSIGNED') = (scope = 'BRAND')),
    -- A finding about the brand's SIM names it; the others never do, so an
    -- ICCID held by another tenant or brand is never tied to its holder.
    CONSTRAINT chk_sim_stock_count_finding_sim CHECK (
        (category IN ('COUNTED_CUSTODY_MISMATCH','REGISTERED_NOT_COUNTED','IN_STOCK_NOT_VERIFIED','LOST_OR_RETIRED_ASSIGNED'))
        = (sim_id IS NOT NULL)),
    CONSTRAINT chk_sim_stock_count_finding_status CHECK (status IN ('RECORDED'))
);

CREATE INDEX IF NOT EXISTS idx_sim_stock_count_findings
    ON ordering.sim_stock_count_findings (tenant_id, brand_id, count_id, category, iccid);

-- Immutability: counts, lines and findings are written once, with the count.
CREATE OR REPLACE FUNCTION ordering.sim_stock_counts_immutable()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'ordering.% is immutable: % is not permitted', TG_TABLE_NAME, TG_OP
        USING ERRCODE = 'restrict_violation';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_sim_stock_counts_immutable
    BEFORE UPDATE OR DELETE ON ordering.sim_stock_counts
    FOR EACH ROW EXECUTE FUNCTION ordering.sim_stock_counts_immutable();
CREATE TRIGGER trg_sim_stock_counts_no_truncate
    BEFORE TRUNCATE ON ordering.sim_stock_counts
    FOR EACH STATEMENT EXECUTE FUNCTION ordering.sim_stock_counts_immutable();

CREATE TRIGGER trg_sim_stock_count_lines_immutable
    BEFORE UPDATE OR DELETE ON ordering.sim_stock_count_lines
    FOR EACH ROW EXECUTE FUNCTION ordering.sim_stock_counts_immutable();
CREATE TRIGGER trg_sim_stock_count_lines_no_truncate
    BEFORE TRUNCATE ON ordering.sim_stock_count_lines
    FOR EACH STATEMENT EXECUTE FUNCTION ordering.sim_stock_counts_immutable();

CREATE TRIGGER trg_sim_stock_count_findings_immutable
    BEFORE UPDATE OR DELETE ON ordering.sim_stock_count_findings
    FOR EACH ROW EXECUTE FUNCTION ordering.sim_stock_counts_immutable();
CREATE TRIGGER trg_sim_stock_count_findings_no_truncate
    BEFORE TRUNCATE ON ordering.sim_stock_count_findings
    FOR EACH STATEMENT EXECUTE FUNCTION ordering.sim_stock_counts_immutable();

COMMENT ON TABLE ordering.sim_stock_counts IS
    'owner:order-management-provisioning | class:B | data_residency:required';
COMMENT ON TABLE ordering.sim_stock_count_lines IS
    'owner:order-management-provisioning | class:B | data_residency:required';
COMMENT ON TABLE ordering.sim_stock_count_findings IS
    'owner:order-management-provisioning | class:B | data_residency:required';
