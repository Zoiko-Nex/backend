-- Scope idempotency uniqueness by tenant (P1-4 + tenant isolation).
-- The Idempotency-Key is a client-supplied header; a globally-unique key let
-- one tenant's key collide with another's (silent replay-suppression / DoS).
-- Make (tenant_id, idempotency_key) the uniqueness boundary instead.
ALTER TABLE integration.idempotency DROP CONSTRAINT IF EXISTS idempotency_pkey;
ALTER TABLE integration.idempotency ADD CONSTRAINT idempotency_pkey PRIMARY KEY (tenant_id, idempotency_key);
