-- Career Applications — rollback role

DROP INDEX IF EXISTS request_forms.idx_career_applications_role;
ALTER TABLE request_forms.career_applications
    DROP COLUMN IF EXISTS role;
