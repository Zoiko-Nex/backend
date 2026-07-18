-- Career Applications — add role
-- Service: request-forms | captures the position applied for
-- Depends on: 000004 (career_applications table must already exist)
--
-- `role` is captured from the apply-page URL (?role=...). It is nullable:
-- the form may be opened without a role, and older rows have none.

ALTER TABLE request_forms.career_applications
    ADD COLUMN IF NOT EXISTS role VARCHAR(255);

COMMENT ON COLUMN request_forms.career_applications.role IS
    'Position applied for, captured from the apply-page URL (?role=...). Nullable.';

CREATE INDEX IF NOT EXISTS idx_career_applications_role
    ON request_forms.career_applications (role, created_at DESC);
