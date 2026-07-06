UPDATE "authorization".access_policies
SET rules_json = '[{"effect":"allow","action":"*","resource":"*"}]'::jsonb
WHERE id = 'a1111111-1111-4111-8111-111111111111'
  AND rules_json = '[{"effect":"allow","action_pattern":"*","resource_pattern":"*"}]'::jsonb;
