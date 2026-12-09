DROP INDEX IF EXISTS fraud.idx_risk_signals_unscored;
ALTER TABLE fraud.risk_signals DROP CONSTRAINT IF EXISTS risk_signals_unscored_has_no_score;
-- Unscored rows have no score; they cannot be represented in the old schema.
DELETE FROM fraud.risk_signals WHERE scoring_status = 'UNSCORED';
ALTER TABLE fraud.risk_signals
    DROP COLUMN IF EXISTS scoring_failure_reason,
    DROP COLUMN IF EXISTS scoring_status,
    ALTER COLUMN signal_score SET DEFAULT 0,
    ALTER COLUMN signal_score SET NOT NULL;
