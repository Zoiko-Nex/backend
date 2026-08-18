-- Reverse of 000011. Dropped in dependency order: sessions and exchanges/certs
-- reference gateways and as2_partners, so they go first.
BEGIN;

DROP TABLE IF EXISTS integration.telecom_gateway_sessions;
DROP TABLE IF EXISTS integration.idds;
DROP TABLE IF EXISTS integration.as2_certificates;
DROP TABLE IF EXISTS integration.as2_exchanges;
DROP TABLE IF EXISTS integration.portability_requests;
DROP TABLE IF EXISTS integration.esim_profiles;
DROP TABLE IF EXISTS integration.roaming_batches;

COMMIT;
