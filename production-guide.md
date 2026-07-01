# ZoikoNex Production — What Changed, How to Test, What to Avoid



This note explains what production actually looks like right now, how the CI/CD pipeline works, and how to work with it safely without needing to loop me in for every change.

---

## 1. Database architecture — Supabase is gone

Production no longer uses Supabase at all. It's fully retired.

We now run **local Postgres on the VM**, with **18 separate databases — one per service** (per the CTO's requirement). Each service has its own dedicated DSN environment variable, e.g.:

| Service | DSN Variable |
|---|---|
| identity-tenancy | `IDENTITY_DSN` |
| fraud-risk | `FRAUD_DSN` |
| payments | `PAYMENTS_DSN` |
| ...and 15 more, one per service | |

**Do not write or push code that assumes a single shared `POSTGRES_DSN`.** That was the old Supabase-era design and it no longer applies. If you're adding a new service or touching DB config, use the per-service DSN pattern.

---

## 2. Which compose file is actually live

There are **two** compose files in the repo. Only one of them is running in production:

| File | Status |
|---|---|
| `docker-compose.yml` (repo root) | **Not running.** Old dev-era stack. Ignore for production purposes. |
| `deployments/docker-compose.production.yml` | **This is what's live.** Paired with `deployments/.env.production` on the VM. |

If you're ever checking config, logs, or trying to understand what's actually running — always look at `deployments/docker-compose.production.yml`, never the root one.

---

## 3. How the CI/CD pipeline works

Every push to `main` triggers this sequence automatically:

```
push to main
   → ZoikoNex Architecture Enforcement (ADR checks, Go build/vet/test, Dockerfile lint)
   → CD - Build, Push, Deploy (only fires if the above passes)
        → Build & push all 18 images to Artifact Registry
        → Migration gate (see below)
        → Deploy to VM
        → Health check (polls all containers for ~3 min)
        → Auto-rollback if any service fails to become healthy
```

You can watch all of this live under the repo's **Actions** tab. Ignore the `cloudrun-backend-git-europe-west1-...` check if you see a red X on it — that's a stale, unrelated integration that always fails and isn't part of our pipeline.

### The migration gate — what it does and why it exists

Before every deploy, a gate step checks: *"Are there any new migration files between what's currently deployed and what I'm about to deploy?"*

- If **no** new migrations → deploy proceeds automatically.
- If there **are** new migrations → **the deploy blocks.** It will not go live until those migrations have actually been applied to production Postgres.

This exists on purpose. This is a financial system across 18 live databases — we don't want app code auto-deploying against a schema that doesn't exist yet. **This gate stays in place. It is not being disabled.**

### Applying migrations yourself (self-serve, no need to loop me in)

If your push includes new migration files and the gate blocks, you have SSH access to the VM already, so:

```bash
cd ~/backend
docker compose -f deployments/docker-compose.production.yml --profile migrate --env-file deployments/.env.production up --no-build <service-name>-migrate
```

Replace `<service-name>-migrate` with the actual migrate service the gate names (e.g. `fraud-migrate`, `payments-migrate`). The gate's own error message will tell you exactly which one(s) are pending.

Once applied, just re-push or re-run the failed deploy from the Actions tab — it'll pass through cleanly.

**Note:** a self-serve GitHub Actions button for this (so you don't even need to run the command manually) may be added soon. Will update this doc if/when that lands.

---

## 4. What's safe to test right now

- Pushing small, low-risk changes (like your Dockerfile tweak today) is fine — the pipeline is fully working end-to-end and will build, gate, and deploy correctly.
- Watching the Actions tab to see your own pushes go through is the best way to learn how it behaves.
- If a deploy fails the health check, it **auto-rolls back** to the previous working version — so a bad deploy won't take production down. Still, treat that as a signal something's wrong, not something to ignore.

## 4a. Config is fail-closed — no hardcoded DSN fallbacks

As of the `harden/production-readiness` branch, **no service carries a hardcoded Postgres DSN default anymore.** Every service reads `POSTGRES_DSN` (usage-ingestion and dunning also accept `DATABASE_URL`) with **no fallback**, and validates it at boot via the shared `packages/platform/configguard.ValidateDSN`:

- Empty/unset DSN → the service **refuses to start** (fail closed) instead of silently connecting to a dev/localhost/Supabase default.
- `sslmode=disable` → rejected unless `ALLOW_INSECURE_DB=true` (local dev only — must **not** be set in production).

> **⚠️ Credential rotation required.** `billing-invoice` previously shipped a hardcoded Supabase DSN (`db.brsvaseqdbcztqrwzstt.supabase.co`, password `zoiko23@nex`) as its default. That literal has been removed from the code, but **it is still in git history**, and the same Supabase password + Upstash token are reused in local `.env` files. **Rotate the Supabase DB password and the Upstash token, update `deployments/.env.production`, then purge the old literal from history.** Until rotated, treat those secrets as compromised.

---

## 5. What NOT to do

- **Don't push straight to `main` for anything non-trivial.** Open a PR first, even a small one — it triggers the same checks *before* merge, so problems get caught before they touch `main` at all. (Today's Dockerfile push went straight to `main` — that's fine for something that tiny, but please don't make it a habit for anything bigger.)
- **Don't assume Supabase or a shared `POSTGRES_DSN` still work.** They don't. Use the per-service DSNs.
- **Don't manually edit `.env.production` on the VM without telling me first.** It holds live secrets for all 18 services — a typo there can take down the whole stack.
- **Don't force-push to shared branches.** If you need to clean up a personal branch before opening a PR, that's fine — just don't force-push anything others might be building on.
- **Don't disable or bypass the migration gate** (e.g. setting `ALLOW_PENDING_MIGRATIONS=true`) without checking with me first. It's there to protect real financial data across live databases.

---

## 6. Quick reference

```bash
# Check what's actually deployed right now
cat ~/backend/.deployed_sha

# Check all 18 services are healthy
docker compose -f deployments/docker-compose.production.yml --env-file deployments/.env.production ps -a --format "table {{.Service}}\t{{.Status}}"

# Apply a specific pending migration (only when the gate tells you to)
docker compose -f deployments/docker-compose.production.yml --profile migrate --env-file deployments/.env.production up --no-build <service-name>-migrate

# Check all subdomains are responding
for svc in identity customer catalogue ordering finance rating settlement assurance tax fraud kyc billing evidence usage dunning payments integration reporting; do
  code=$(curl -sk -o /dev/null -w "%{http_code}" "https://${svc}.api.zoikonex.com/health")
  echo "https://${svc}.api.zoikonex.com  ->  ${code}"
done
```

---

Questions any time — happy to walk through anything above live if it's easier than reading it.
