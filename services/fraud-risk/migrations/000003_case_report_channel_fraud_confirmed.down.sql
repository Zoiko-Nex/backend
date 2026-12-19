DROP INDEX IF EXISTS fraud.idx_fraud_cases_type_detected;
ALTER TABLE fraud.cases DROP CONSTRAINT IF EXISTS chk_fraud_case_report_channel;
ALTER TABLE fraud.cases DROP COLUMN IF EXISTS fraud_confirmed, DROP COLUMN IF EXISTS report_channel;
