-- Brand setup (closure item 40): the companies behind each brand, its contacts
-- and its terms. The brand customers see is never assumed to be the seller.

-- Each change is a new version. A version's content never changes.
CREATE TABLE tenancy.brand_setups (
    setup_id      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     UUID        NOT NULL,
    brand_id      UUID        NOT NULL REFERENCES tenancy.brands (id),
    version       INT         NOT NULL CHECK (version > 0),
    status        TEXT        NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED','APPROVED','REPLACED','REJECTED')),
    content       JSONB       NOT NULL,
    reason        TEXT        NOT NULL CHECK (reason <> ''),
    proposed_by   TEXT        NOT NULL,
    proposed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_by    TEXT        NOT NULL DEFAULT '',
    decided_at    TIMESTAMPTZ,
    decision_note TEXT        NOT NULL DEFAULT '',
    UNIQUE (tenant_id, brand_id, version),
    CHECK (status = 'PROPOSED' OR (decided_by <> '' AND decided_at IS NOT NULL))
);
CREATE UNIQUE INDEX uq_brand_setup_in_force ON tenancy.brand_setups (brand_id) WHERE status = 'APPROVED';
CREATE UNIQUE INDEX uq_brand_setup_proposed ON tenancy.brand_setups (brand_id) WHERE status = 'PROPOSED';

CREATE FUNCTION tenancy.brand_setup_fixed() RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'DELETE' OR (NEW.tenant_id, NEW.brand_id, NEW.version, NEW.content, NEW.reason, NEW.proposed_by, NEW.proposed_at)
        IS DISTINCT FROM (OLD.tenant_id, OLD.brand_id, OLD.version, OLD.content, OLD.reason, OLD.proposed_by, OLD.proposed_at) THEN
        RAISE EXCEPTION 'a brand setup version is never changed or deleted: propose a new one';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_brand_setup_fixed BEFORE UPDATE OR DELETE ON tenancy.brand_setups
    FOR EACH ROW EXECUTE FUNCTION tenancy.brand_setup_fixed();

-- Whether a second person approves. No row: a second person is needed.
CREATE TABLE tenancy.brand_setup_rules (
    tenant_id              UUID        PRIMARY KEY REFERENCES tenancy.tenants (id),
    second_person_required BOOLEAN     NOT NULL,
    reason                 TEXT        NOT NULL CHECK (reason <> ''),
    updated_by             TEXT        NOT NULL,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', 'tenant', v.description
FROM (VALUES
    ('e2400000-0000-4024-8024-000000000001', 'View Brands', 'tenant:brand:read', 'See the brands, and the companies, contacts and terms behind each'),
    ('e2400000-0000-4024-8024-000000000002', 'Manage Brands', 'tenant:brand:write', 'Add brands and propose changes to their setup'),
    ('e2400000-0000-4024-8024-000000000003', 'Approve Brand Setup', 'tenant:brand:approve', 'Approve or reject a proposed brand setup, and choose if a second person is needed')
) AS v(id, name, action, description)
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = v.action);
