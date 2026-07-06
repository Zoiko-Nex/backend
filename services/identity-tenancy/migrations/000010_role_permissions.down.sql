DROP INDEX IF EXISTS "authorization".idx_role_members_user;
DROP TABLE IF EXISTS "authorization".role_members;

ALTER TABLE "authorization".access_policies DROP CONSTRAINT chk_policy_subj;
ALTER TABLE "authorization".access_policies ADD CONSTRAINT chk_policy_subj
    CHECK (subject_type IN ('User', 'ServiceAccount', 'Group'));
