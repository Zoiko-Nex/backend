-- Rating & Charging — Rollback Primary Schema
-- Reverses 000001_create_rating_schema.up.sql

DROP TABLE IF EXISTS rating.outbox;
DROP TABLE IF EXISTS rating.bill_cycle_accumulations;
DROP TABLE IF EXISTS rating.rated_charges;
DROP TABLE IF EXISTS rating.ocs_reservations;
DROP TABLE IF EXISTS rating.balance_accounts;

DROP SCHEMA IF EXISTS rating CASCADE;
