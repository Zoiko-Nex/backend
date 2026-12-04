-- Removes the catalog entry added by 000017. Access policies that grant
-- orders:fulfil_manual are NOT changed: revoking the permission from people is
-- a deliberate administrative act, not a side effect of a schema rollback.
DELETE FROM "authorization".permissions WHERE id = 'e6800000-0000-4068-8068-000000000068';
