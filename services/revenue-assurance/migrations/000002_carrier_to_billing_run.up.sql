-- Carrier to billing reconciliation (MVNO-C business flows section 6: "reconcile
-- to subscriptions and retail rating/ledger"). Checks only: carrier usage and
-- state are never charged from (decision 2026-12-19).
--
-- CARRIER_TO_BILLING compares the lines ZoikoNex bills (ACTIVE order
-- activations) with what the carrier reports for each line:
--   CARRIER_PLAN_MISMATCH  billed on one plan, the carrier has the line on another
--   BILLED_LINE_NOT_LIVE   billed, but the carrier has the line suspended or
--                          deactivated
-- Widening only: every existing row satisfies the new constraints.

ALTER TABLE assurance.reconciliation_runs
    DROP CONSTRAINT IF EXISTS reconciliation_runs_run_type_check;
ALTER TABLE assurance.reconciliation_runs
    ADD CONSTRAINT reconciliation_runs_run_type_check
    CHECK (run_type IN ('USAGE_TO_RATING','RATING_TO_BILLING','BILLING_TO_PAYMENT','PAYMENT_TO_SETTLEMENT','FULL_CHAIN',
                        'CARRIER_TO_BILLING'));

ALTER TABLE assurance.leakage_cases
    DROP CONSTRAINT IF EXISTS leakage_cases_leakage_type_check;
ALTER TABLE assurance.leakage_cases
    ADD CONSTRAINT leakage_cases_leakage_type_check
    CHECK (leakage_type IN ('UNRATED_USAGE','UNINVOICED_CHARGE','UNSETTLED_PAYMENT','TAX_DISCREPANCY','SETTLEMENT_GAP',
                            'LEDGER_MISMATCH','EVIDENCE_MISSING','CARRIER_PLAN_MISMATCH','BILLED_LINE_NOT_LIVE'));
