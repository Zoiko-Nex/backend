-- ⚠ LOSSY. Prefer a code-only rollback: this migration only adds, so code built
-- for schema 22 runs against schema 23 unchanged. Run this down only if the
-- schema itself must go back.
--
-- What is lost: PENDING and OUTCOME_UNKNOWN become PROVIDER_ERROR, which erases
-- "accepted, not yet applied" and "do not retry — query provider state first";
-- and provider_transaction_id is dropped, which is the only key an asynchronous
-- callback is matched on. Before running it, resolve every PENDING and
-- OUTCOME_UNKNOWN invocation against provider state.
-- Rows recorded with the new outcomes cannot satisfy the old constraint, so they
-- are folded back to the nearest old outcome first. PENDING and
-- PROVIDER_REJECTED were provider answers (PROVIDER_ERROR); OUTCOME_UNKNOWN keeps
-- its meaning best as PROVIDER_ERROR too, since TIMEOUT would claim no answer.
UPDATE integration.connector_invocations
   SET outcome = 'PROVIDER_ERROR'
 WHERE outcome IN ('PENDING','PROVIDER_REJECTED','OUTCOME_UNKNOWN');

DROP INDEX IF EXISTS integration.idx_connector_invocations_provider_txn;

ALTER TABLE integration.connector_invocations
    DROP COLUMN IF EXISTS provider_transaction_id,
    DROP COLUMN IF EXISTS provider_warning_codes,
    DROP COLUMN IF EXISTS provider_result_class,
    DROP COLUMN IF EXISTS provider_result_code;

ALTER TABLE integration.connector_invocations
    DROP CONSTRAINT IF EXISTS connector_invocations_outcome_check;

ALTER TABLE integration.connector_invocations
    ADD CONSTRAINT connector_invocations_outcome_check
    CHECK (outcome IN ('SUCCESS','PROVIDER_ERROR','TIMEOUT','TRANSPORT_ERROR','RATE_LIMITED','REJECTED'));

DROP TABLE IF EXISTS integration.provider_result_codes;
