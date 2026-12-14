-- Accounts were opened without a jurisdiction: the API never set one and the
-- region was always the column default. Billing now taxes an account by its
-- jurisdiction, so fill both from the account holder's party, where they are
-- captured. Only accounts with no jurisdiction are touched; accounts whose
-- party has none stay NULL and must be fixed by hand before invoicing.

UPDATE customer.accounts a
   SET jurisdiction_code     = UPPER(TRIM(p.jurisdiction_code)),
       data_residency_region = COALESCE(NULLIF(TRIM(p.data_residency_region), ''), a.data_residency_region),
       updated_at            = NOW()
  FROM customer.customers c
  JOIN customer.parties   p ON p.party_id = c.party_id AND p.tenant_id = c.tenant_id
 WHERE c.customer_id = a.customer_id
   AND c.tenant_id   = a.tenant_id
   AND (a.jurisdiction_code IS NULL OR TRIM(a.jurisdiction_code) = '')
   AND NULLIF(TRIM(p.jurisdiction_code), '') IS NOT NULL;
