-- Reverts 000034. The previous code resumes every suspended connector to ACTIVE,
-- so a connector suspended before go-live must be resumed first; otherwise the
-- rollback would let it skip certification.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM integration.connectors WHERE status = 'SUSPENDED' AND suspended_from IN ('SANDBOX', 'CERTIFIED')) THEN
        RAISE EXCEPTION 'resume connectors suspended before go-live, then roll back 000034';
    END IF;
END $$;
ALTER TABLE integration.connectors DROP COLUMN IF EXISTS suspended_from;
