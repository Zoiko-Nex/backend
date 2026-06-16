-- Migration 000003 (DOWN): PII Vault back-fill — INTENTIONAL NO-OP
-- Service: customer-account
-- ADR: ZN-ADR-013 — Privacy vs. Immutability (PII Vault & Crypto-Shredding)
--
-- The up migration dropped the raw PII columns (first_name, last_name, etc.)
-- AFTER migrating that data into the identity-tenancy PII vault. That move is
-- IRREVERSIBLE by design: the plaintext PII no longer exists in this database
-- and can only be retrieved (subject to audit + DEK availability) from the vault.
--
-- Therefore this down migration deliberately does nothing. Re-adding empty
-- PII columns would create a false impression that PII lives here again and
-- would violate ZN-ADR-013. If a rollback of the *structure* is genuinely
-- required, restore from a pre-000003 backup rather than reversing this file.
--
-- This file exists because golang-migrate requires a matching .down.sql for
-- every version; an empty/no-op body is the correct behavior here.

SELECT 1; -- no-op
