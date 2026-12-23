-- Who recorded a regulatory filing and the regulator's own reference for it
-- (backend #114). ZoikoNex does not send exports to a regulator: a person files
-- outside the platform and records the filing here, so "submitted" always names
-- a person and a reference the regulator issued.
ALTER TABLE reporting.regulatory_exports
    ADD COLUMN IF NOT EXISTS submitted_by     VARCHAR(255),
    ADD COLUMN IF NOT EXISTS filing_reference VARCHAR(255);
