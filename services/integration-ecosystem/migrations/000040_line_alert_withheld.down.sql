-- A WITHHELD alert has no earlier status to return to; keep it as FAILED so
-- the record survives the rollback.
UPDATE integration.line_alerts SET status = 'FAILED',
    detail = COALESCE(detail, 'Withheld: protected case.')
WHERE status = 'WITHHELD';
ALTER TABLE integration.line_alerts DROP CONSTRAINT IF EXISTS chk_line_alert_identifiers;
ALTER TABLE integration.line_alerts ADD CONSTRAINT chk_line_alert_identifiers CHECK (
    (status IN ('PENDING','SENDING') AND msisdn IS NOT NULL AND iccid IS NOT NULL)
    OR (status IN ('SENT','FAILED','UNKNOWN') AND msisdn IS NULL AND iccid IS NULL));
ALTER TABLE integration.line_alerts DROP CONSTRAINT IF EXISTS chk_line_alert_status;
ALTER TABLE integration.line_alerts ADD CONSTRAINT chk_line_alert_status
    CHECK (status IN ('PENDING','SENDING','SENT','FAILED','UNKNOWN'));
