-- Refused while a CARRIER_TO_BILLING run or one of its case types exists.
DO $$
DECLARE n BIGINT;
BEGIN
    SELECT (SELECT COUNT(*) FROM assurance.reconciliation_runs WHERE run_type = 'CARRIER_TO_BILLING')
         + (SELECT COUNT(*) FROM assurance.leakage_cases
             WHERE leakage_type IN ('CARRIER_PLAN_MISMATCH','BILLED_LINE_NOT_LIVE'))
      INTO n;
    IF n > 0 THEN
        RAISE EXCEPTION 'refusing to roll back 000002: % carrier-to-billing row(s) exist', n;
    END IF;
END $$;

ALTER TABLE assurance.leakage_cases DROP CONSTRAINT IF EXISTS leakage_cases_leakage_type_check;
ALTER TABLE assurance.leakage_cases ADD CONSTRAINT leakage_cases_leakage_type_check
    CHECK (leakage_type IN ('UNRATED_USAGE','UNINVOICED_CHARGE','UNSETTLED_PAYMENT','TAX_DISCREPANCY','SETTLEMENT_GAP',
                            'LEDGER_MISMATCH','EVIDENCE_MISSING'));
ALTER TABLE assurance.reconciliation_runs DROP CONSTRAINT IF EXISTS reconciliation_runs_run_type_check;
ALTER TABLE assurance.reconciliation_runs ADD CONSTRAINT reconciliation_runs_run_type_check
    CHECK (run_type IN ('USAGE_TO_RATING','RATING_TO_BILLING','BILLING_TO_PAYMENT','PAYMENT_TO_SETTLEMENT','FULL_CHAIN'));
