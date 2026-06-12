-- Usage Ingestion & Mediation — Primary Schema
-- Service: usage-ingestion-mediation | Domain 6
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Raw usage records are Class A — immutable once written.
-- Bad records go to suspense; they are never deleted.
-- Normalised usage is Class B (state-machine controlled).

CREATE SCHEMA IF NOT EXISTS usage;

-- ─── Raw Usage Records — Class A ──────────────────────────────────────────────
-- Every inbound CDR, data session, voice call, API call, or commercial event
-- is preserved exactly as received. No field is ever modified after insert.

CREATE TABLE IF NOT EXISTS usage.raw_records (
    raw_record_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50),

    -- Source identification
    source_type           VARCHAR(50)  NOT NULL  -- 'CDR_VOICE','CDR_DATA','CDR_SMS','ROAMING','ILD','IOT','NETWORK_API','ESIM','COMMERCIAL'
                              CHECK (source_type IN ('CDR_VOICE','CDR_DATA','CDR_SMS','CDR_MMS','ROAMING','ILD','IOT','NETWORK_API','ESIM','COMMERCIAL','ACTIVATION_FEE','DEVICE_PROTECTION')),
    source_system         VARCHAR(100) NOT NULL,  -- MNO/MVNA system identifier
    feed_batch_id         VARCHAR(255),           -- batch identifier from the source system
    external_record_id    VARCHAR(500),           -- source system's own record ID for deduplication

    -- Network identifiers
    msisdn                VARCHAR(50),
    imsi                  VARCHAR(20),
    iccid                 VARCHAR(22),
    subscriber_id         UUID,
    account_id            UUID,
    customer_id           UUID,

    -- Timing
    usage_start_at        TIMESTAMPTZ  NOT NULL,  -- when usage began
    usage_end_at          TIMESTAMPTZ,            -- when usage ended (null for point-in-time events)
    received_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    -- Raw payload (preserved exactly as received)
    raw_payload           JSONB        NOT NULL,
    raw_payload_format    VARCHAR(50)  NOT NULL DEFAULT 'JSON'
                              CHECK (raw_payload_format IN ('JSON','XML','ASN1_DER','CSV','PROPRIETARY')),

    -- Status
    status                VARCHAR(50)  NOT NULL DEFAULT 'RECEIVED'
                              CHECK (status IN ('RECEIVED','NORMALISED','SUSPENDED','RECYCLED','DUPLICATE')),

    -- Tracing
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    -- Mandatory baseline
    version               INT          NOT NULL DEFAULT 1,
    created_by            VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE usage.raw_records IS
    'owner:usage-ingestion-mediation | class:A | data_residency:required';

COMMENT ON COLUMN usage.raw_records.status IS
    'RECEIVED=just ingested; NORMALISED=successfully mediated; SUSPENDED=failed validation; RECYCLED=reprocessed from suspense; DUPLICATE=deduplicated.';

CREATE INDEX IF NOT EXISTS idx_raw_records_tenant        ON usage.raw_records (tenant_id, received_at DESC);
CREATE INDEX IF NOT EXISTS idx_raw_records_subscriber    ON usage.raw_records (tenant_id, subscriber_id, usage_start_at DESC);
CREATE INDEX IF NOT EXISTS idx_raw_records_status        ON usage.raw_records (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_raw_records_external_id   ON usage.raw_records (tenant_id, external_record_id);
CREATE INDEX IF NOT EXISTS idx_raw_records_batch         ON usage.raw_records (tenant_id, feed_batch_id);

-- ─── Normalised Usage Records — Class B ────────────────────────────────────────
-- Derived from raw records after mediation. Carries enriched, validated,
-- and routable usage data for the rating path.

CREATE TABLE IF NOT EXISTS usage.normalised_records (
    normalised_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    raw_record_id         UUID         NOT NULL,  -- references usage.raw_records
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',

    -- Commercial context (resolved during mediation)
    subscriber_id         UUID         NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    product_id            UUID,
    catalog_version_id    VARCHAR(100) NOT NULL DEFAULT '',

    -- Normalised usage fields
    usage_type            VARCHAR(50)  NOT NULL
                              CHECK (usage_type IN ('DATA','VOICE_MO','VOICE_MT','SMS_MO','SMS_MT','MMS','ILD_VOICE','ROAMING_DATA','ROAMING_VOICE','IOT','API_CALL','ACTIVATION','DEVICE_PROTECTION')),
    charging_model        VARCHAR(50)  NOT NULL DEFAULT 'OFFLINE'
                              CHECK (charging_model IN ('ONLINE','OFFLINE','HYBRID')),

    -- Quantities (type-specific)
    quantity              NUMERIC(18,4) NOT NULL DEFAULT 0,  -- bytes, seconds, units
    quantity_unit         VARCHAR(20)   NOT NULL DEFAULT 'BYTES'
                              CHECK (quantity_unit IN ('BYTES','SECONDS','UNITS','MESSAGES','CALLS')),

    -- Timing
    usage_start_at        TIMESTAMPTZ  NOT NULL,
    usage_end_at          TIMESTAMPTZ,

    -- Routing
    status                VARCHAR(50)  NOT NULL DEFAULT 'PENDING_RATING'
                              CHECK (status IN ('PENDING_RATING','RATED','SUSPENDED','LATE_USAGE','RECYCLED')),

    -- Tracing
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE usage.normalised_records IS
    'owner:usage-ingestion-mediation | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_norm_records_tenant     ON usage.normalised_records (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_norm_records_subscriber ON usage.normalised_records (tenant_id, subscriber_id, usage_start_at DESC);
CREATE INDEX IF NOT EXISTS idx_norm_records_status     ON usage.normalised_records (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_norm_records_raw        ON usage.normalised_records (raw_record_id);

-- ─── Suspense Queue — Class B ─────────────────────────────────────────────────
-- Records that failed mediation validation go to suspense — never deleted.

CREATE TABLE IF NOT EXISTS usage.suspense_queue (
    suspense_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    raw_record_id     UUID         NOT NULL,
    tenant_id         UUID         NOT NULL,
    failure_reason    TEXT         NOT NULL,
    failure_code      VARCHAR(100) NOT NULL,
    status            VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                          CHECK (status IN ('OPEN','UNDER_REVIEW','RECYCLED','WRITTEN_OFF')),
    assigned_to       VARCHAR(255),
    resolution_notes  TEXT,
    correlation_id    VARCHAR(255),
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE usage.suspense_queue IS
    'owner:usage-ingestion-mediation | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_suspense_tenant ON usage.suspense_queue (tenant_id, status, created_at DESC);

-- ─── Deduplication Store — Class C ────────────────────────────────────────────
-- Tracks seen external_record_ids within a TTL window to prevent double processing.

CREATE TABLE IF NOT EXISTS usage.dedup_store (
    dedup_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id         UUID         NOT NULL,
    external_record_id VARCHAR(500) NOT NULL,
    raw_record_id     UUID         NOT NULL,
    seen_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW() + INTERVAL '90 days'
);

COMMENT ON TABLE usage.dedup_store IS
    'owner:usage-ingestion-mediation | class:C | data_residency:required';

CREATE UNIQUE INDEX IF NOT EXISTS idx_dedup_tenant_external ON usage.dedup_store (tenant_id, external_record_id);
CREATE INDEX        IF NOT EXISTS idx_dedup_expires         ON usage.dedup_store (expires_at);

-- ─── Outbox — ADR-010 ─────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS usage.outbox (
    id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(100) NOT NULL,
    aggregate_id    UUID         NOT NULL,
    event_type      VARCHAR(255) NOT NULL,
    payload_json    JSONB        NOT NULL,
    status          VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count     INT          NOT NULL DEFAULT 0,
    last_error      TEXT,
    schema_version  VARCHAR(20)  NOT NULL DEFAULT 'v1',
    tenant_id       UUID,
    brand_id        UUID,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE usage.outbox IS
    'owner:usage-ingestion-mediation | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_usage_outbox_pending ON usage.outbox (created_at ASC) WHERE status = 'PENDING';
