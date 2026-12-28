-- Refuses to run while details are held: dropping the tables would lose them.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pii_vault.records) THEN
        RAISE EXCEPTION 'pii_vault.records is not empty: rolling back would destroy customer details';
    END IF;
END $$;
DROP TABLE IF EXISTS pii_vault.records;
DROP TABLE IF EXISTS pii_vault.subjects;
DROP SCHEMA IF EXISTS pii_vault;
