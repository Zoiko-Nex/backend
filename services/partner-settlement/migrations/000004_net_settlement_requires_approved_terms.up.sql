-- Net settlement is the signed amount owed to or by the partner under the
-- approved settlement agreement (ZN-PC-004 C04-07B). It is not cost minus
-- revenue, and no agreement terms are approved yet, so the column becomes
-- nullable: NULL means "not determined", and a run without it cannot be paid.
ALTER TABLE settlement.settlement_runs
    ALTER COLUMN net_settlement_minor_units DROP DEFAULT,
    ALTER COLUMN net_settlement_minor_units DROP NOT NULL;

-- Runs not yet paid hold a net computed as cost minus revenue, which was never
-- an approved definition. Clear it. Runs already in payment or settled keep
-- their recorded amount: what was paid is history and is not rewritten.
UPDATE settlement.settlement_runs
   SET net_settlement_minor_units = NULL
 WHERE status IN ('OPEN', 'CLOSED', 'STATEMENT_GENERATED', 'APPROVED', 'DISPUTED');
