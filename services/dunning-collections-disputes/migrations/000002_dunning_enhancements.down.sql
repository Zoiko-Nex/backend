DROP TABLE IF EXISTS dunning.evidence_items;

ALTER TABLE dunning.disputes DROP COLUMN IF EXISTS credit_note_ref;
ALTER TABLE dunning.disputes DROP CONSTRAINT IF EXISTS disputes_status_check;
ALTER TABLE dunning.disputes ADD CONSTRAINT disputes_status_check
    CHECK (status IN ('OPEN','INVESTIGATING','RESOLVED_IN_FAVOUR','RESOLVED_AGAINST','PARTIALLY_ADJUSTED','CLOSED'));

ALTER TABLE dunning.cases DROP COLUMN IF EXISTS suspended_at;
ALTER TABLE dunning.cases DROP COLUMN IF EXISTS restricted_at;
ALTER TABLE dunning.cases DROP COLUMN IF EXISTS grace_period_ends_at;
ALTER TABLE dunning.cases DROP COLUMN IF EXISTS last_retry_at;
ALTER TABLE dunning.cases DROP COLUMN IF EXISTS retry_count;
ALTER TABLE dunning.cases DROP CONSTRAINT IF EXISTS cases_status_check;
ALTER TABLE dunning.cases ADD CONSTRAINT cases_status_check
    CHECK (status IN ('PENDING','NOTIFIED','ESCALATED','COLLECTIONS','RESOLVED','WRITTEN_OFF'));
