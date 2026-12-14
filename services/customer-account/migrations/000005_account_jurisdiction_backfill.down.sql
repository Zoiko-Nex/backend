-- Data-only backfill. The values it replaced were NULL and the default region,
-- which carried no information, so there is nothing to restore.
SELECT 1;
