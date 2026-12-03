-- Migration 000027: register a fixed-broadband wholesale connector (issue #67)
--
-- connector_type has no value for a fixed-access wholesale platform such as BT
-- Wholesale: line and availability checks, ordering, appointing, fault
-- management and cease for FTTP/FTTC/SoGEA-style products. None of the existing
-- values describes it. MVNE_PLATFORM is mobile (SIM activation, porting, mobile
-- usage), and ILD_CARRIER and CRM would put a wrong classification on the row
-- every reviewer reads first.
--
-- One type, not several. As with MVNE_PLATFORM (migration 000019), a provider
-- platform is one connector whose operations are told apart by the capability
-- matrix, UNIQUE (connector_id, operation_name). Splitting availability,
-- ordering and fault into separate types would split one provider account
-- across several connectors and certify its credentials and operations more
-- than once.
--
-- Mobile MVNE/MVNA providers (Nexus, Transatel) stay MVNE_PLATFORM. auth_type
-- and credential_type are deliberately unchanged: no fixed-broadband provider
-- documentation in the repository evidences an auth mechanism outside the five
-- already recorded.
--
-- Widening only: every existing row satisfies the new constraint.

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_connector_type_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_connector_type_check
    CHECK (connector_type IN (
        'TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP',
        'KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS',
        'MVNE_PLATFORM',
        -- A fixed-access wholesale platform (e.g. BT Wholesale): availability,
        -- ordering, appointing, fault and cease for fixed broadband lines.
        'FIXED_BROADBAND'
    ));

COMMENT ON COLUMN integration.connectors.connector_type IS
    'Provider category. MVNE_PLATFORM is a mobile enablement platform (migration 000019); FIXED_BROADBAND is a fixed-access wholesale platform (migration 000027). Must match connectorTypes in internal/domain/connector/connector.go.';
