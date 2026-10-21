-- ⚠ LOSSY: drops received provider notifications and callback endpoints, and
-- the completion recorded on invocations. Prefer a code-only rollback.
DROP INDEX IF EXISTS integration.idx_connector_invocations_connector_txn;
ALTER TABLE integration.connector_invocations
    DROP COLUMN IF EXISTS completion_callback_id,
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS completion_final,
    DROP COLUMN IF EXISTS completed_result_code,
    DROP COLUMN IF EXISTS completed_outcome;
DROP TABLE IF EXISTS integration.provider_callbacks;
DROP TABLE IF EXISTS integration.provider_callback_endpoints;
