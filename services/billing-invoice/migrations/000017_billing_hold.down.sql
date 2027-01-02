-- Without the hold the next run would bill these plans, so they are not let go
-- of silently.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM billing.subscriptions WHERE billing_hold AND status <> 'CANCELLED') THEN
        RAISE EXCEPTION 'plans are on billing hold: end the holds or cancel the plans first';
    END IF;
END $$;
ALTER TABLE billing.subscriptions
    DROP COLUMN IF EXISTS internal, DROP COLUMN IF EXISTS billing_hold, DROP COLUMN IF EXISTS hold_reason, DROP COLUMN IF EXISTS billed_elsewhere_to;
DROP TABLE IF EXISTS billing.internal_lines;
