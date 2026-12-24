-- Safe Connections (47 CFR Part 64 Subpart II; directive ZN-PC-004-F): an
-- alert about a line with an active hold in customer-account is finished as
-- WITHHELD. No SMS, no email and no incident; the number is cleared as for
-- any finished alert, so both checks gain the new status.
ALTER TABLE integration.line_alerts DROP CONSTRAINT IF EXISTS chk_line_alert_status;
ALTER TABLE integration.line_alerts ADD CONSTRAINT chk_line_alert_status
    CHECK (status IN ('PENDING','SENDING','SENT','FAILED','UNKNOWN','WITHHELD'));
ALTER TABLE integration.line_alerts DROP CONSTRAINT IF EXISTS chk_line_alert_identifiers;
ALTER TABLE integration.line_alerts ADD CONSTRAINT chk_line_alert_identifiers CHECK (
    (status IN ('PENDING','SENDING') AND msisdn IS NOT NULL AND iccid IS NOT NULL)
    OR (status IN ('SENT','FAILED','UNKNOWN','WITHHELD') AND msisdn IS NULL AND iccid IS NULL));
