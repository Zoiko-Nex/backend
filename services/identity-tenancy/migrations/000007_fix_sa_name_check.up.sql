-- The original chk_sa_name regex '^[a-z0-9-_]+$' is invalid: inside a character
-- class, '9-_' is parsed as a range (9 .. _) which Postgres rejects at evaluation
-- time ("invalid character range", SQLSTATE 2201B). This blocks ALL inserts into
-- identity.service_accounts. Fix by placing the hyphen last so it is a literal.
ALTER TABLE identity.service_accounts DROP CONSTRAINT IF EXISTS chk_sa_name;
ALTER TABLE identity.service_accounts
  ADD CONSTRAINT chk_sa_name CHECK (technical_name ~ '^[a-z0-9_-]+$');
