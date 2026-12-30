-- The PDF of a bill (#61 item 3): who each brand's bills come from, the taxes
-- behind each line, and the PDF kept as it was first made.

-- Who a brand's bills come from. The brand and the company legally selling the
-- service are separate, and the tenant states both. Each change is a new version.
CREATE TABLE IF NOT EXISTS billing.bill_details (
    details_id      UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       UUID         NOT NULL,
    brand_id        UUID         NOT NULL,
    details_version INT          NOT NULL CHECK (details_version > 0),
    brand_name      VARCHAR(200) NOT NULL CHECK (brand_name <> ''),
    legal_name      VARCHAR(200) NOT NULL CHECK (legal_name <> ''),
    address         TEXT         NOT NULL CHECK (address <> ''),
    support_phone   VARCHAR(50)  NOT NULL DEFAULT '',
    support_email   VARCHAR(255) NOT NULL DEFAULT '',
    website         VARCHAR(255) NOT NULL DEFAULT '',
    note            TEXT         NOT NULL DEFAULT '',
    published_by    VARCHAR(255) NOT NULL CHECK (published_by <> ''),
    reason          TEXT         NOT NULL CHECK (reason <> ''),
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (support_phone <> '' OR support_email <> ''),
    UNIQUE (tenant_id, brand_id, details_version)
);
COMMENT ON TABLE billing.bill_details IS 'owner:billing-invoice | class:A | data_residency:required';

-- The PDF of an issued bill, one per bill. It holds no customer name or address:
-- those stay in customer-account, where they can be erased.
CREATE TABLE IF NOT EXISTS billing.invoice_documents (
    document_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL UNIQUE REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    details_id            UUID         NOT NULL REFERENCES billing.bill_details(details_id) ON DELETE RESTRICT,
    sha256                CHAR(64)     NOT NULL,
    pdf                   BYTEA        NOT NULL,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE billing.invoice_documents IS 'owner:billing-invoice | class:A | data_residency:required';

CREATE OR REPLACE FUNCTION billing.bill_document_immutable() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION '% is never changed or deleted', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_bill_details_immutable BEFORE UPDATE OR DELETE ON billing.bill_details
    FOR EACH ROW EXECUTE FUNCTION billing.bill_document_immutable();
CREATE TRIGGER trg_invoice_documents_immutable BEFORE UPDATE OR DELETE ON billing.invoice_documents
    FOR EACH ROW EXECUTE FUNCTION billing.bill_document_immutable();

ALTER TABLE billing.invoice_line_items ADD COLUMN IF NOT EXISTS tax_breakdown JSONB;
COMMENT ON COLUMN billing.invoice_line_items.tax_breakdown IS 'The taxes that make up tax_amount_minor_units, as tax-jurisdiction decided them. NULL when not known.';
