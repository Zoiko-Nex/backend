-- The PDF of a credit or debit note (ZCG-US-BILL-001), one per note, kept as it
-- was first made. Like a bill's, it holds no customer name or address.
CREATE TABLE IF NOT EXISTS billing.note_documents (
    note_id               UUID         PRIMARY KEY,
    kind                  VARCHAR(10)  NOT NULL CHECK (kind IN ('CREDIT','DEBIT')),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    details_id            UUID         NOT NULL REFERENCES billing.bill_details(details_id) ON DELETE RESTRICT,
    sha256                CHAR(64)     NOT NULL,
    pdf                   BYTEA        NOT NULL,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE billing.note_documents IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE TRIGGER trg_note_documents_immutable BEFORE UPDATE OR DELETE ON billing.note_documents
    FOR EACH ROW EXECUTE FUNCTION billing.bill_document_immutable();
