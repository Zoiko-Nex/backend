-- migrations/000005 only ever provisioned partitions for June and July 2026.
-- Every audit.audit_trails INSERT from 2026-08-01 onward has been failing
-- with "no partition of relation \"audit_trails\" found for row" — this is a
-- Class A evidence table (CLAUDE.md), so audit logging has been silently
-- broken platform-wide since that date. Adds partitions through end of 2026
-- plus a permanent DEFAULT catch-all so a future missed month can no longer
-- break writes outright (ops should still add the next explicit monthly
-- partition ahead of time for query performance; DEFAULT is a safety net,
-- not a substitute).

CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_08 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-08-01 00:00:00+00') TO ('2026-09-01 00:00:00+00');
CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_09 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-09-01 00:00:00+00') TO ('2026-10-01 00:00:00+00');
CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_10 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00');
CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_11 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00');
CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_12 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00');

CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_08 ON audit.audit_trails_2026_08 (tenant_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_09 ON audit.audit_trails_2026_09 (tenant_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_10 ON audit.audit_trails_2026_10 (tenant_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_11 ON audit.audit_trails_2026_11 (tenant_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_12 ON audit.audit_trails_2026_12 (tenant_id, timestamp DESC);

CREATE TABLE IF NOT EXISTS audit.audit_trails_default PARTITION OF audit.audit_trails DEFAULT;
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_default ON audit.audit_trails_default (tenant_id, timestamp DESC);
