ALTER TABLE integration.quarantine_records
    ALTER COLUMN tenant_id SET NOT NULL;

DROP INDEX IF EXISTS integration.idx_inbound_events_status;
DROP INDEX IF EXISTS integration.idx_inbound_events_tenant;
DROP INDEX IF EXISTS integration.uq_inbound_event_dedup;
DROP TABLE IF EXISTS integration.inbound_webhook_events;

DROP INDEX IF EXISTS integration.uq_routing_key_value;
DROP TABLE IF EXISTS integration.tenant_routing_keys;

DROP INDEX IF EXISTS integration.idx_inbound_endpoints_tenant;
DROP INDEX IF EXISTS integration.uq_inbound_endpoint_connection_env;
DROP TABLE IF EXISTS integration.inbound_webhook_endpoints;
