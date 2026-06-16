-- Revert: require credential_id again. NULLs must be resolved before this runs.
ALTER TABLE identity.users ALTER COLUMN credential_id SET NOT NULL;
