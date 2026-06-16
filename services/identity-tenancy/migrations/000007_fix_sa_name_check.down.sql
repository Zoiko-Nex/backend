-- Restore the original (broken) constraint definition.
ALTER TABLE identity.service_accounts DROP CONSTRAINT IF EXISTS chk_sa_name;
ALTER TABLE identity.service_accounts
  ADD CONSTRAINT chk_sa_name CHECK (technical_name ~ '^[a-z0-9-_]+$');
