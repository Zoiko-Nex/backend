-- Makes Role a first-class permission-bearing subject, on par with Group:
-- an AccessPolicy can now bind directly to a Role, and a Role can have
-- User members (mirrors authorization.group_members exactly). This is what
-- powers the tenant-facing "create a role, check the permissions it grants,
-- assign users to it" UI — previously Role was a label with no enforcement
-- link; the actual grant mechanism (AccessPolicy) only accepted
-- User/ServiceAccount/Group subjects.

ALTER TABLE "authorization".access_policies DROP CONSTRAINT chk_policy_subj;
ALTER TABLE "authorization".access_policies ADD CONSTRAINT chk_policy_subj
    CHECK (subject_type IN ('User', 'ServiceAccount', 'Group', 'Role'));

CREATE TABLE IF NOT EXISTS "authorization".role_members (
    role_id UUID NOT NULL REFERENCES "authorization".roles(id) ON DELETE CASCADE,
    user_id UUID NOT NULL, -- Logical reference to identity.users
    joined_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (role_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_role_members_user ON "authorization".role_members (user_id);
