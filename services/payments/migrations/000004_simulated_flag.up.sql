-- Record whether a payment or refund result came from the dev SimulatedGateway.
-- Before this column, simulated approvals were stored and published exactly like
-- real provider results, so nothing downstream could tell them apart.

ALTER TABLE payments.payment_intents
    ADD COLUMN IF NOT EXISTS simulated BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE payments.refunds
    ADD COLUMN IF NOT EXISTS simulated BOOLEAN NOT NULL DEFAULT FALSE;

-- Backfill from the SimulatedGateway's own markers: it issues provider ids
-- prefixed sim_ / simref_ and a fixed decline reason. No real provider adapter
-- has been wired yet, so these markers cover every simulated row.
UPDATE payments.payment_intents
   SET simulated = TRUE
 WHERE provider_payment_id LIKE 'sim\_%'
    OR failure_reason LIKE '%simulated decline%';

UPDATE payments.refunds
   SET simulated = TRUE
 WHERE provider_refund_id LIKE 'simref\_%';
