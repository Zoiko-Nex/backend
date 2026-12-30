ALTER TABLE credential.authenticators DROP COLUMN IF EXISTS sessions_valid_after;
DROP TABLE IF EXISTS identity.password_resets;
