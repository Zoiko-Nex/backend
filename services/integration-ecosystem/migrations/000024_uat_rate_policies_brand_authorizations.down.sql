-- ⚠ LOSSY: drops registered test subscribers, rate policies and brand
-- authorizations. Prefer a code-only rollback — this migration only adds, so
-- code built for schema 23 runs against it unchanged.
--
-- Refused while UAT calls are on the ledger: is_uat is the only record of which
-- real provider calls were tests, and billing and revenue assurance depend on it.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM integration.connector_invocations WHERE is_uat) THEN
        RAISE EXCEPTION 'refusing to drop connector_invocations.is_uat: UAT invocations are recorded. Export them first, or roll back code only.';
    END IF;
END $$;
DROP TABLE IF EXISTS integration.connector_brand_authorizations;
DROP TABLE IF EXISTS integration.rate_policy_usage;
DROP TABLE IF EXISTS integration.connector_rate_policies;
DROP TABLE IF EXISTS integration.connector_test_subscribers;
DROP INDEX IF EXISTS integration.uq_open_activation_request;
ALTER TABLE integration.connector_invocations DROP COLUMN IF EXISTS is_uat;
ALTER TABLE integration.connectors DROP COLUMN IF EXISTS uat_mode;
