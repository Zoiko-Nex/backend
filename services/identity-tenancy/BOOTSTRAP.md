# Bootstrap Super-Admin

## What this does

On every service startup, `internal/bootstrap/superadmin.go` reconciles a
single platform-level super-admin account from environment-configured
credentials:

- If the account does not exist, it is created (user + credential + a
  `super_admin` access-policy binding) in the platform tenant.
- If the account exists and the configured password no longer matches the
  stored hash, the hash is rotated and that person's sessions end.
- If the configured password is one the account had before, it is left alone:
  the owner changed it since, with a reset link, and a restart must not undo
  that. To take the account back, configure a password it never had.
- If the account exists and the password already matches, nothing happens.

This is the mechanism for onboarding and rotating the platform super-admin
credential without a manual SQL step: change `BOOTSTRAP_SUPERADMIN_PASSWORD`
in the environment and restart the service to rotate it.

## What this does NOT do

- It never deletes the account.
- It never suspends the account.
- It never reactivates the account. If the account is found in a
  `Suspended` or `Terminated` state, the service logs a warning and leaves
  it untouched — reactivation is a governed action, not a startup side
  effect.
- It never logs the plaintext password.
- It never runs unless explicitly enabled.

## Env vars

| Variable | Required | Default | Notes |
|---|---|---|---|
| `BOOTSTRAP_SUPERADMIN_ENABLED` | No | `false` | Opt-in per environment. |
| `BOOTSTRAP_SUPERADMIN_EMAIL` | Yes, if enabled | — | Must be a valid email address. |
| `BOOTSTRAP_SUPERADMIN_PASSWORD` | Yes, if enabled | — | Minimum 12 characters. Never committed anywhere. |
| `BOOTSTRAP_SUPERADMIN_FULL_NAME` | No | `ZoikoNex Platform Administrator` | |
| `BOOTSTRAP_PLATFORM_DOMAIN_SUFFIX` | No | `platform.zoikonex.io` | Business key used to look up the platform tenant (its `id` is DB-generated, never hardcoded). Override for multi-region deployments (CLAUDE.md P0-1) that need a distinct platform tenant per region. |
| `BOOTSTRAP_PLATFORM_BRAND_CODE` | No | `platform-ops` | Same idea, for the brand's `code_name`. |

Nobody allocates or configures a tenant/brand UUID by hand: the platform
tenant and brand get a normal DB-generated id (`gen_random_uuid()`), exactly
like every other tenant. The reconciler finds the right row at boot by
looking it up via `domain_suffix`/`code_name`, which are stable, human-chosen
names, not opaque ids.

If `BOOTSTRAP_SUPERADMIN_ENABLED=true` and the email/password/domain-suffix/
brand-code config is invalid, the service refuses to start (`os.Exit(1)`),
the same fail-closed pattern used for `POSTGRES_DSN` validation in `main.go`.

## Operational notes

- **Migration required first.** `migrations/000009_bootstrap_platform_tenant.up.sql`
  must be applied before enabling this feature. It creates the platform
  tenant, brand, and `super_admin` role row (structural only — no
  credentials, no user rows), findable by `domain_suffix = 'platform.zoikonex.io'`
  and `code_name = 'platform-ops'`. If they don't exist yet, the reconciler
  fails closed at boot with an actionable error telling you to run the
  migration first — it does not create the tenant/brand itself.
- **Idempotent and concurrency-safe.** The reconcile runs inside a single
  Postgres transaction guarded by `pg_advisory_xact_lock`, so multiple
  replicas booting at the same time serialize instead of racing to
  double-create the account.
- **Row-Level Security.** The reconcile transaction sets
  `app.current_tenant_id` to the platform tenant ID for its duration, per
  the RLS policies on `tenancy.tenants` and `identity.users`
  (`migrations/000008_enable_rls.up.sql`).
- **Role binding.** The `super_admin` role row created by migration 000009
  is descriptive only. The actual authorization grant is a signed
  `access_policies` row binding the bootstrap user (`subject_type=User`) to
  a wildcard allow rule — the same mechanism used for every other
  role-to-subject binding in this service.
- **Evidence.** Every create or rotation writes an audit trail record
  (`bootstrap_superadmin_created` / `bootstrap_superadmin_password_rotated`)
  and a transactional outbox event, consistent with every other
  state-changing action in this service.
