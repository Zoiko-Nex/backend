ALTER TABLE billing.invoices DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON billing.invoices;
