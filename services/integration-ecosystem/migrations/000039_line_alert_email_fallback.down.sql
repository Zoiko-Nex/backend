ALTER TABLE integration.line_alerts DROP CONSTRAINT IF EXISTS chk_line_alert_fallback_status;
ALTER TABLE integration.line_alerts
    DROP COLUMN IF EXISTS fallback_at,
    DROP COLUMN IF EXISTS fallback_detail,
    DROP COLUMN IF EXISTS fallback_status;
DROP TABLE IF EXISTS integration.line_alert_email_settings;
