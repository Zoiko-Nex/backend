-- Whether a brand may sell before its setup is complete (closure item 40).
-- No row: selling does not wait for the setup.
CREATE TABLE tenancy.brand_selling_rules (
    brand_id       UUID        PRIMARY KEY REFERENCES tenancy.brands (id),
    tenant_id      UUID        NOT NULL REFERENCES tenancy.tenants (id),
    setup_required BOOLEAN     NOT NULL,
    reason         TEXT        NOT NULL CHECK (reason <> ''),
    updated_by     TEXT        NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE tenancy.brand_selling_rules IS 'Class B. The brand''s choice to stop new sales until its setup is complete. Each change is in the audit trail.';
