ALTER TABLE payments.payment_intents ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON payments.payment_intents
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
