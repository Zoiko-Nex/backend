-- FCC SIM-change metrics (47 CFR 64.2010(h)(8); D08, backend #196).
--
-- report_channel: how a case came in. A SIM_SWAP_FRAUD case opened from a
-- customer report (CUSTOMER_REPORT) counts as a customer complaint.
-- fraud_confirmed: the investigator's finding when a case is closed out.
-- Required when a SIM_SWAP_FRAUD case is resolved; FALSE for a false positive;
-- NULL until decided. Only TRUE counts as a successful fraudulent SIM change.

ALTER TABLE fraud.cases
    ADD COLUMN IF NOT EXISTS report_channel  VARCHAR(30),
    ADD COLUMN IF NOT EXISTS fraud_confirmed BOOLEAN;

ALTER TABLE fraud.cases
    ADD CONSTRAINT chk_fraud_case_report_channel CHECK (report_channel IS NULL OR report_channel IN
        ('CUSTOMER_REPORT','AGENT','RULE_ENGINE','AI_MODEL','CARRIER','OTHER'));

CREATE INDEX IF NOT EXISTS idx_fraud_cases_type_detected
    ON fraud.cases (tenant_id, case_type, detected_at);
