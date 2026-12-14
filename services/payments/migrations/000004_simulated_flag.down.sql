ALTER TABLE payments.refunds DROP COLUMN IF EXISTS simulated;
ALTER TABLE payments.payment_intents DROP COLUMN IF EXISTS simulated;
