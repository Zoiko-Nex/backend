# ZoikoNex — Production Hardening Work Log

**Date:** 2026-07-01
**Author:** Ayush Singh (ayush@zoikogroup.com)
**Branch:** `harden/production-readiness` (off `main`)
**Status:** All fixes implemented, committed, building. **Not pushed** — awaiting review + pipeline.

---

## 1. Summary

Starting point: all 18 services were deployed and returning healthy `/health` (Postgres +
Kafka up), and every module compiled. But a senior-level audit found that the
financial-correctness invariants a telecom billing platform must guarantee — no duplicate
charges, immutable ledgers, real settlement, verifiable evidence, no fund leakage — were
stubbed or unenforced.

This branch closes every correctness **blocker** plus the High and Medium findings. It does
**not** yet make the system fully production-grade (see §6 Remaining Gaps).

**Scope:** 62 files changed, +1,850 / −286 (excluding the `go_local` untrack), 15 commits,
5 new migrations. All 20 modules build; touched-module tests pass.

---

## 2. Audit findings (the starting picture)

Verdict: **deployed and running, but not production-grade.** "Healthy `/health`" only proves
the process boots and can reach its dependencies — it says nothing about the invariants below.

### 🔴 Blockers
1. **Committed live credential** — `billing-invoice` shipped a real Supabase DSN
   (`db.brsvaseqdbcztqrwzstt.supabase.co`, password `zoiko23@nex`) as its default
   `POSTGRES_DSN`, in git history. Same password + an Upstash token reused across services.
2. **Idempotency fake or absent (P1-4)** — the shared `platform/idempotency` package was
   imported by no one. Payments only looked up an aggregate by key (no request fingerprint —
   a replay with a different body silently returned the original). Billing, orders and
   settlement had none. → duplicate invoices / credit notes / charges / settlements on retry.
3. **Payment provider was a hardcoded stub** — `SimulatedGateway.Capture/Refund` always
   returned success with no external call, and it was wired as the live gateway.
4. **Finance ledger not append-only at the DB layer** — Class A immutability was convention
   only; no `BEFORE UPDATE/DELETE` triggers on `journal_entries` / `ledger_lines`.
5. **Rating money integrity** — `DebitPrepaid` accepted debits larger than the reservation
   and silently clamped a negative balance to zero (money vanished); no DB `CHECK`;
   reservations never expired (funds locked forever); the reserve path swallowed authorise
   errors.

### 🟠 High
6. **Evidence `Verify` ignored the stored `signing_key_id`** — always verified against the
   current in-memory key, with an ephemeral-key fallback. Broke P0-6 (rotation must preserve
   historical verification).
7. **7 services wrote to an outbox nothing drained** — events accumulated, never published.
8. **Error envelope non-compliant** in payments / rating / billing / usage.

### 🟡 Medium / hygiene
9. Money leaked as a JSON float (`RatedAmount *float64`).
10. `ALLOW_INSECURE_DB=true` on all 18 services in prod compose.
11. Image tags defaulted to `:latest`.
12. `go_local/` (14,812 files of vendored Go toolchain) committed and not gitignored.

### What already passed (verified, no action)
Real RS256/JWKS auth on all 18 (fails closed, tenant from claims not header); outbox-in-same-tx
where a relay ran; money as `int64` minor units everywhere; evidence hash chain real; finance
debits==credits enforced.

---

## 3. What was fixed (by blocker)

### Blocker 1 — Credential + fail-closed config
- Removed the hardcoded Supabase DSN and all localhost/dev-secret defaults from **all 18**
  services. Each now reads `POSTGRES_DSN` with no fallback (usage/dunning keep `DATABASE_URL`)
  and validates via the shared `configguard.ValidateDSN` → refuses to boot without an explicit
  DSN.
- **Out of band (owner action):** rotate the Supabase password + Upstash token and purge the
  literal from git history. Code-only fix done; no history rewrite performed.

### Blocker 2 — Real idempotency (P1-4)
- Extended `packages/platform/idempotency`: `Fingerprint(method, path, body)`, a
  fingerprint-aware `Store` (`GetOrLock` returns `ErrFingerprintMismatch` → 422), a cached
  status code on `Entry`, and a reusable HTTP `Middleware` that caches 2xx responses and
  replays them (409 while a duplicate is in flight; non-2xx not cached).
- Added a race-safe, tenant-scoped **Postgres store** + `idempotency_keys` migration to
  **billing, payments, order-management**. Wired onto every mutating route.
- Unit tests for fingerprint stability, mismatch rejection, lock/replay, release.

### Blocker 3 — Payment provider fail-closed
- Payments no longer silently wires the simulated gateway. Gateway selection is explicit:
  real adapter (`PROVIDER_GATEWAY_GRPC_ADDR`, not yet built), else simulated only with
  `PAYMENTS_ALLOW_SIMULATED_GATEWAY=true` (dev/CI), else the service refuses to start.
- Prod compose sets the opt-in **temporarily** (commented remove-me) so the live deploy stays
  healthy until the real adapter lands.

### Blocker 4 — Finance append-only
- Migration `000002_append_only_triggers` adds `BEFORE UPDATE/DELETE` triggers
  (`finance.prevent_mutation`) on `journal_entries` and `ledger_lines`, mirroring
  evidence-ledger.

### Blocker 5 — Rating integrity
- `DebitPrepaid` rejects a debit greater than the reservation and **errors instead of
  clamping** a negative balance/reserved hold.
- Migration `000002_balance_non_negative` adds `CHECK (balance_minor_units >= 0)` and
  `CHECK (reserved_minor_units >= 0)`.
- The reserve path now aborts the transaction if authorise fails (previously swallowed).
- Added `ListExpiredReservations` + `ExpireStaleReservations` + a periodic sweeper that
  releases funds held by timed-out reservations.

### High + Medium
- **Evidence:** `Verify` resolves the public key by the record's `key_id` from a trusted set
  (current + rotated-out keys via `EVIDENCE_TRUSTED_KEYS_DIR`), rejects unknown key ids, and
  fails closed unless `EVIDENCE_SIGNING_KEY_PATH` is set or
  `EVIDENCE_ALLOW_EPHEMERAL_KEY=true` (dev). Prod compose has the ephemeral flag temporarily.
- **Outbox relay** started in 6 services (identity — `audit` schema, customer-account,
  catalogue, order-management, kyc, revenue-assurance). **fraud-risk left untouched** — it
  already runs a Kafka outbox poller; a second relay would double-publish.
- **Error envelope** made compliant (`{code, message, details, correlation_id, retryable}`)
  in rating + usage (billing/payments/ordering were fixed alongside their idempotency work).
- **Money-as-float** removed: `RatedAmount *float64` → `rated_amount_minor_units *int64` +
  `rated_currency_code`.
- **`ALLOW_INSECURE_DB=true`** removed from all 18 services in prod compose (DSNs already
  `sslmode=require`).
- **`go_local/`** (14,812 files) untracked (`git rm --cached`) and gitignored.
- **Image tags** left as `${IMAGE_TAG:-latest}` — CD pins the exact SHA; `latest` is a
  documented manual-use fallback, so forcing `:?required` would break `docker compose up`.

---

## 4. Commits (branch `harden/production-readiness`)

Ordered so the branch compiles at every commit. No co-author trailers.

| # | Commit | Summary |
|---|--------|---------|
| 1 | `8839ff5e` | `feat(platform)` — request fingerprinting + HTTP idempotency middleware |
| 2 | `5a7e925a` | `fix(config)` — fail closed on missing DB DSN across all services |
| 3 | `7e02d5cb` | `feat(billing)` — idempotency on invoice/note mutations |
| 4 | `98297143` | `feat(payments)` — idempotency on money-moving mutations |
| 5 | `86d711bb` | `feat(ordering)` — idempotency on order/provisioning mutations |
| 6 | `11fbb4ad` | `fix(payments)` — fail closed instead of wiring the simulated gateway |
| 7 | `8cbb37bc` | `feat(finance)` — ledger append-only DB triggers |
| 8 | `206ca94d` | `fix(rating)` — reject overspend + release timed-out reservations |
| 9 | `1a3609f7` | `fix(evidence)` — verify against the record's key, fail closed without a key |
| 10 | `7b98af00` | `fix(rating,usage)` — emit the full error envelope |
| 11 | `56efcbb0` | `fix(usage)` — rated amount as integer minor units, not float |
| 12 | `17707139` | `fix(deploy)` — drop ALLOW_INSECURE_DB escape hatch from production |
| 13 | `beedfaf0` | `chore` — stop tracking vendored go_local toolchain |
| 14 | `accffe4f` | `fix(outbox)` — start the relay in services that only wrote to it |

(`06531de3 Added the production guide` also present on the branch.)

---

## 5. Deploy notes

**New migrations — will trip the migration gate.** Apply each via the self-serve
`<svc>-migrate` profile before the deploy passes:

| Service | Migration |
|---|---|
| billing-invoice | `000003_idempotency_keys` |
| payments | `000003_idempotency_keys` |
| order-management-provisioning | `000003_idempotency_keys` |
| finance-fabric-ledger | `000002_append_only_triggers` |
| rating-charging | `000002_balance_non_negative` |

**Temporary env flags (remove once the real thing is provisioned; both commented in compose):**
- `PAYMENTS_ALLOW_SIMULATED_GATEWAY=true` → replace with the real provider adapter +
  `PROVIDER_GATEWAY_GRPC_ADDR`.
- `EVIDENCE_ALLOW_EPHEMERAL_KEY=true` → mount a PEM key (Docker secret) +
  `EVIDENCE_SIGNING_KEY_PATH`.

**Client impact:** mutating requests to billing / payments / ordering now require an
`Idempotency-Key` header (a missing key returns 400).

---

## 6. Remaining gaps (NOT closed by this branch — before "production-grade")

- **No real payment provider adapter** — still simulated; the gateway now fails closed rather
  than faking money, but there is no live Stripe/Adyen/MoMo integration yet.
- ~~**Payments webhook still fabricates an evidence id** (`ev_sim_...`)~~ — **CLOSED
  (2026-07-02).** The webhook capture path now appends a real Evidence Ledger record via the
  injected `evidenceclient.Client`, matching the synchronous capture path. Dead
  `generateEvidenceRef` helpers removed from payment/refund/settlement.
- ~~**Idempotency tables have no retention/cleanup job**~~ — **CLOSED (2026-07-02).** Added a
  shared `idempotency.Sweeper` (Pruner interface + `DeleteExpiredBefore` on the Postgres store
  in billing/payments/order-management), started from each service `main` (72h retention,
  hourly sweep) alongside the outbox relay.
- ~~**billing `CancelInvoice`** routed through the shared `UpdateInvoice`~~ — **CLOSED
  (2026-07-02).** Cancel now goes through a dedicated `SetInvoiceStatus` repo method whose SQL
  never lists monetary columns, so issued-invoice amounts are structurally immutable (P1-6).
- ~~**Cross-currency journal guard** not added in finance~~ — **CLOSED (2026-07-02).**
  `JournalEntry.Validate` now rejects any line whose currency differs from the entry currency
  (`ErrLineCurrencyMismatch`), so debits/credits can no longer "balance" across currencies;
  inherited line currencies are stamped on `Post`. Unit tests added.
- **Test coverage is still thin**, but the two new domain guards (finance currency, sweeper
  retention) now have unit tests. Billing cancel immutability is structural in SQL and needs a
  Postgres integration test to fully cover.
- **mTLS between services (P1-14)** and **NFR/SLO catalogue, load tests, chaos drills (P2)**
  are not in place.
- **Out of band:** rotate the leaked Supabase/Upstash credentials and purge git history.

---

## 7. Verification performed

- `go build ./...` — **all 20 modules build clean.**
- `go test ./...` on touched modules (platform, evidence, rating, usage, billing, payments,
  order-management, finance, identity, customer-account) — **pass**, including new idempotency
  and evidence-signer tests.
- All 18 live `/health` endpoints checked — healthy.
- Independent adversarial review of the diff was started (did not complete before the session
  limit).
