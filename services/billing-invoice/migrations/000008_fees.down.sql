ALTER TABLE billing.invoice_line_items DROP CONSTRAINT IF EXISTS invoice_line_items_line_kind_check;
ALTER TABLE billing.invoice_line_items ADD CONSTRAINT invoice_line_items_line_kind_check CHECK (line_kind IN ('CHARGE','PLAN','DISCOUNT'));
DROP TABLE IF EXISTS billing.fee_charges;
DROP TABLE IF EXISTS billing.fee_rules;
DROP FUNCTION IF EXISTS billing.fee_rule_immutable();
