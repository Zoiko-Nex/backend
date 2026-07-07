DROP POLICY IF EXISTS tenant_isolation ON identity.user_invites;
DROP INDEX IF EXISTS identity.idx_user_invites_tenant_email;
DROP INDEX IF EXISTS identity.idx_user_invites_token;
DROP TABLE IF EXISTS identity.user_invites;
