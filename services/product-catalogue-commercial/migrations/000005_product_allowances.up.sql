-- What a plan or add-on includes (closure item 29). One row per service; no row
-- means that service is not included.
CREATE TABLE IF NOT EXISTS catalogue.product_allowances (
    product_id             UUID         NOT NULL REFERENCES catalogue.products(product_id) ON DELETE RESTRICT,
    service                VARCHAR(10)  NOT NULL CHECK (service IN ('DATA','HOTSPOT','CALLS','TEXTS')),
    tenant_id              UUID         NOT NULL,
    unlimited              BOOLEAN      NOT NULL,
    -- As the plan is advertised: 5 GB is stored as 5 GB, never converted.
    amount                 BIGINT,
    unit                   VARCHAR(10),
    after_limit            VARCHAR(10)  CHECK (after_limit IN ('SLOWED','STOPS')),
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    created_by             VARCHAR(255) NOT NULL,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (product_id, service),
    CONSTRAINT chk_allowance_amount CHECK (
        (unlimited AND amount IS NULL AND unit IS NULL AND after_limit IS NULL)
        OR (NOT unlimited AND amount > 0
            AND ((service IN ('DATA','HOTSPOT') AND unit IN ('MB','GB') AND after_limit IS NOT NULL)
              OR (service = 'CALLS' AND unit = 'MINUTES' AND after_limit IS NULL)
              OR (service = 'TEXTS' AND unit = 'MESSAGES' AND after_limit IS NULL))
            AND unit IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_product_allowances_tenant ON catalogue.product_allowances (tenant_id, product_id);
COMMENT ON TABLE catalogue.product_allowances IS
    'owner:product-catalogue-commercial | class:B | data_residency:required';
