-- The cleared amounts are not restored: they were cost minus revenue, which is
-- not an approved definition. NULL becomes 0, the column's old default.
UPDATE settlement.settlement_runs
   SET net_settlement_minor_units = 0
 WHERE net_settlement_minor_units IS NULL;

ALTER TABLE settlement.settlement_runs
    ALTER COLUMN net_settlement_minor_units SET DEFAULT 0,
    ALTER COLUMN net_settlement_minor_units SET NOT NULL;
