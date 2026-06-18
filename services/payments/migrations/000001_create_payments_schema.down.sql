-- Payments — Primary Schema (down)
-- Reverses 000001_create_payments_schema.up.sql.

DROP TABLE IF EXISTS payments.outbox;
DROP TABLE IF EXISTS payments.settlement_records;
DROP TABLE IF EXISTS payments.refunds;
DROP TABLE IF EXISTS payments.payment_events;
DROP TABLE IF EXISTS payments.payment_intents;

DROP SCHEMA IF EXISTS payments;
