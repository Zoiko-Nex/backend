-- ZoikoNex Domain 16: AI & Decision Intelligence
-- Architecture Standard: ZN-ADR-001 (Tenancy) & ZN-ADR-004 (Event Reliability)
-- Data Class: Class B (Operational Truth)

BEGIN;

CREATE SCHEMA IF NOT EXISTS ai;

-- 1. Recommendations Table (Class B)
-- Owns the commercial suggestions made by the AI engine.
CREATE TABLE IF NOT EXISTS ai.recommendations (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    
    -- Target of the recommendation
    target_aggregate_type VARCHAR(64) NOT NULL, -- e.g., 'KYCCase', 'Customer'
    target_aggregate_id UUID NOT NULL,
    
    -- Performance & Traceability (CTO Mandatory Section 27.1)
    recommended_action VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'DRAFTED', -- DRAFTED, APPLIED, REJECTED, EXPIRED
    confidence_score DECIMAL(5,4) NOT NULL,
    model_version_id VARCHAR(128) NOT NULL,
    explanation TEXT,
    risk_category VARCHAR(32),
    human_approval_required BOOLEAN DEFAULT TRUE,
    
    -- Mandatory Schema Baseline (Appendix A)
    jurisdiction_code VARCHAR(10),
    data_residency_region VARCHAR(32),
    correlation_id UUID,
    causation_id UUID,
    trace_id UUID,
    evidence_id VARCHAR(128), -- Link to Evidence Ledger (P0-6)
    
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_by VARCHAR(128),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_by VARCHAR(128),
    deleted_at TIMESTAMP WITH TIME ZONE,
    version INTEGER NOT NULL DEFAULT 1
);

-- Index for tenancy isolation (P0-1)
CREATE INDEX idx_reco_tenant_brand ON ai.recommendations(tenant_id, brand_id);
-- Index for target lookups
CREATE INDEX idx_reco_target ON ai.recommendations(target_aggregate_type, target_aggregate_id);

-- 2. Transactional Outbox (P0-4)
-- Ensures revenue-bearing or security events are never lost.
CREATE TABLE IF NOT EXISTS ai.outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(64) NOT NULL,
    aggregate_id UUID NOT NULL,
    event_type VARCHAR(128) NOT NULL,
    payload_json JSONB NOT NULL,
    
    -- Multi-tenancy context
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    
    -- Metadata (Appendix A)
    correlation_id UUID,
    causation_id UUID,
    trace_id UUID,
    evidence_id VARCHAR(128),
    
    status VARCHAR(32) NOT NULL DEFAULT 'PENDING', -- PENDING, PROCESSED, FAILED
    retry_count INTEGER DEFAULT 0,
    locked_until TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMP WITH TIME ZONE
);

CREATE INDEX idx_ai_outbox_pending ON ai.outbox(status) WHERE status = 'PENDING';

COMMIT;
