-- A signal the AI scorer could not score (scorer down, or none configured)
-- used to be stored with score 0, which reads as "low risk". Record it as
-- UNSCORED with no score and the reason, so it is routed to people instead.
ALTER TABLE fraud.risk_signals
    ALTER COLUMN signal_score DROP NOT NULL,
    ALTER COLUMN signal_score DROP DEFAULT,
    ADD COLUMN IF NOT EXISTS scoring_status VARCHAR(20) NOT NULL DEFAULT 'SCORED'
        CHECK (scoring_status IN ('SCORED','UNSCORED')),
    ADD COLUMN IF NOT EXISTS scoring_failure_reason TEXT;

ALTER TABLE fraud.risk_signals
    ADD CONSTRAINT risk_signals_unscored_has_no_score CHECK (
        (scoring_status = 'SCORED'   AND signal_score IS NOT NULL) OR
        (scoring_status = 'UNSCORED' AND signal_score IS NULL AND scoring_failure_reason IS NOT NULL)
    );

CREATE INDEX IF NOT EXISTS idx_risk_signals_unscored
    ON fraud.risk_signals (tenant_id, detected_at DESC)
    WHERE scoring_status = 'UNSCORED';
