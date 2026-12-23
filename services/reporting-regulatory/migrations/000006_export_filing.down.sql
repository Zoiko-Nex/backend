ALTER TABLE reporting.regulatory_exports
    DROP COLUMN IF EXISTS filing_reference,
    DROP COLUMN IF EXISTS submitted_by;
