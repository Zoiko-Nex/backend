DROP INDEX IF EXISTS integration.idx_webhook_deliveries_subscription;
DROP INDEX IF EXISTS integration.idx_webhook_deliveries_tenant_time;
DROP INDEX IF EXISTS integration.idx_webhook_deliveries_due;
DROP TABLE IF EXISTS integration.webhook_deliveries;

DROP INDEX IF EXISTS integration.idx_webhook_subscriptions_tenant;
DROP TABLE IF EXISTS integration.webhook_subscriptions;
