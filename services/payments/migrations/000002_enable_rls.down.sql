ALTER TABLE payments.payment_intents DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON payments.payment_intents;
