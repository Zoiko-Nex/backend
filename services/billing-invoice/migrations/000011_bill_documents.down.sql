ALTER TABLE billing.invoice_line_items DROP COLUMN IF EXISTS tax_breakdown;
DROP TABLE IF EXISTS billing.invoice_documents;
DROP TABLE IF EXISTS billing.bill_details;
DROP FUNCTION IF EXISTS billing.bill_document_immutable();
