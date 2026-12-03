-- Reverts 000027. Prefer a code-only rollback: this migration only widens a
-- constraint, so code built for schema 26 runs against it unchanged.
--
-- Refused while any connector is FIXED_BROADBAND, in any status (retired and
-- decommissioned connectors included — connectors are never hard-deleted, and
-- the old constraint would reject them all the same). There is no honest nearest
-- value to remap them to, unlike 000019's MVNE_PLATFORM -> ESIM_RSP: recording a
-- broadband wholesale connector as CRM or ILD_CARRIER would falsify the
-- classification of a governed record.
DO $$
DECLARE
    n BIGINT;
BEGIN
    SELECT COUNT(*) INTO n
      FROM integration.connectors
     WHERE connector_type = 'FIXED_BROADBAND';
    IF n > 0 THEN
        RAISE EXCEPTION 'refusing to roll back 000027: % connector(s) use connector_type FIXED_BROADBAND (any status). Reclassify them deliberately, or roll back code only.', n;
    END IF;
END $$;

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;

-- Exactly the constraint migration 000019 installed.
ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS',
        'MVNE_PLATFORM'
    ));

-- No COMMENT existed on connector_type before 000027.
COMMENT ON COLUMN integration.connectors.connector_type IS NULL;
