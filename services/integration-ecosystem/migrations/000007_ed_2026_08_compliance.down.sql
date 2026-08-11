-- Reverse of 000007. Note ED-2026-08 §12.2(5): a destructive down-migration is
-- not a safe rollback strategy. Dropping these tables discards the
-- DeliveryAttempt and maker-checker approval history, which is evidence.
-- Prefer forward-fix in production; this exists for development resets only.

DROP INDEX IF EXISTS integration.idx_delivery_attempts_outcome;
DROP INDEX IF EXISTS integration.idx_delivery_attempts_tenant_time;
DROP INDEX IF EXISTS integration.idx_delivery_attempts_delivery;
DROP TABLE IF EXISTS integration.webhook_delivery_attempts;

DROP INDEX IF EXISTS integration.idx_webhook_deliveries_retention;
DROP INDEX IF EXISTS integration.idx_webhook_deliveries_due;
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due
    ON integration.webhook_deliveries (next_attempt_at)
    WHERE status IN ('PENDING','FAILED');

ALTER TABLE integration.webhook_deliveries
    DROP CONSTRAINT IF EXISTS chk_delivery_outcome_class;
ALTER TABLE integration.webhook_deliveries
    DROP CONSTRAINT IF EXISTS webhook_deliveries_status_check;
ALTER TABLE integration.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_status_check CHECK (
        status IN ('PENDING','IN_FLIGHT','DELIVERED','FAILED','DEAD_LETTERED')
    );

ALTER TABLE integration.webhook_deliveries
    DROP COLUMN IF EXISTS endpoint_version,
    DROP COLUMN IF EXISTS retention_expires_at,
    DROP COLUMN IF EXISTS payload_erased_at,
    DROP COLUMN IF EXISTS payload_erased,
    DROP COLUMN IF EXISTS consecutive_410,
    DROP COLUMN IF EXISTS final_attempt_made,
    DROP COLUMN IF EXISTS parked_reason,
    DROP COLUMN IF EXISTS outcome_class,
    DROP COLUMN IF EXISTS deadline_at,
    DROP COLUMN IF EXISTS first_failed_at;

ALTER TABLE integration.webhook_subscriptions
    DROP COLUMN IF EXISTS suspended_reason,
    DROP COLUMN IF EXISTS replay_retention_days,
    DROP COLUMN IF EXISTS consecutive_410,
    DROP COLUMN IF EXISTS endpoint_version,
    DROP COLUMN IF EXISTS prev_secret_expires_at,
    DROP COLUMN IF EXISTS prev_signing_key_id,
    DROP COLUMN IF EXISTS prev_secret_ciphertext,
    DROP COLUMN IF EXISTS prev_secret_hash,
    DROP COLUMN IF EXISTS signing_key_id;

DROP INDEX IF EXISTS integration.idx_activation_approvals_activation;
DROP TABLE IF EXISTS integration.connector_activation_approvals;
DROP INDEX IF EXISTS integration.idx_connector_activations_connector;
DROP TABLE IF EXISTS integration.connector_activations;

DROP INDEX IF EXISTS integration.idx_connectors_tenancy_mode;
ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS chk_connector_revenue_presentation,
    DROP CONSTRAINT IF EXISTS chk_connector_tenancy_mode;
ALTER TABLE integration.connectors
    DROP COLUMN IF EXISTS arrangement_version,
    DROP COLUMN IF EXISTS revenue_presentation,
    DROP COLUMN IF EXISTS data_processing_role,
    DROP COLUMN IF EXISTS regulated_role,
    DROP COLUMN IF EXISTS merchant_or_payee_role,
    DROP COLUMN IF EXISTS funds_flow_mode,
    DROP COLUMN IF EXISTS credential_scope,
    DROP COLUMN IF EXISTS contracting_entity,
    DROP COLUMN IF EXISTS tenancy_mode;
