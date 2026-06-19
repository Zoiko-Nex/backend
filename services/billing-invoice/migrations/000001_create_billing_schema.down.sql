-- Billing & Invoice — drop primary schema (reverse of 000001_create_billing_schema.up.sql)
-- Order respects foreign keys: notes & line items reference invoices.

DROP TABLE IF EXISTS billing.outbox;
DROP TABLE IF EXISTS billing.debit_notes;
DROP TABLE IF EXISTS billing.credit_notes;
DROP TABLE IF EXISTS billing.invoice_line_items;
DROP TABLE IF EXISTS billing.invoices;
DROP TABLE IF EXISTS billing.bill_cycles;

DROP SCHEMA IF EXISTS billing;
