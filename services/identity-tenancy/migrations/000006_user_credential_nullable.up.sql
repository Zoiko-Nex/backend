-- A user is created at registration time, BEFORE any credential exists
-- (the credential is attached later when a password/secret is set). The
-- original NOT NULL constraint made the onboarding insert impossible.
-- Relax credential_id to allow NULL until a credential is linked.
ALTER TABLE identity.users ALTER COLUMN credential_id DROP NOT NULL;
