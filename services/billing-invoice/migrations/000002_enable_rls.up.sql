ALTER TABLE billing.invoices ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON billing.invoices
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
