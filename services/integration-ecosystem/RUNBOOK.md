# integration-ecosystem — Operations Runbook

Domain 18 · Integration & Ecosystem

Covers enabling the outbound gateway and outbound webhooks, connecting a first
provider, and the incident procedures for this service. Written to satisfy
ED-2026-08 §16 gate 12 (runbook tested) and v2.2 §17 (runbook completed).

**Audience:** Platform/SRE for sections 1–4, Integration Engineering for 5,
Security for 7.

---

## 0. Current state and what this unlocks

The service has been running the **connector registry** and the **DLQ** in
production for months. Three subsystems were added and are **opt-in**: absent
their configuration the service still boots and serves the registry and DLQ, and
only the new routes answer `503` with the missing variable named.

| Subsystem | Enabled by | Routes affected while disabled |
|---|---|---|
| Outbound provider calls | `VAULT_ADDR` | `POST /v1/connectors/{id}/invoke`, `GET /v1/invocations` |
| Canonical provider contract | `VAULT_ADDR` (rides on the above) | `POST /v1/providers/payments/authorize`, `POST /v1/providers/tax/calculate`, `POST /v1/providers/provisioning/subscribers/lookup`, `POST /v1/providers/provisioning/devices/lookup` |
| Credential submission + activation | `VAULT_ADDR` + `VAULT_TOKEN` | `/v1/connectors/{id}/credentials`, `/v1/activations/*` |
| Outbound webhooks | `WEBHOOK_SECRET_ENC_KEY` | `/v1/hub*`, `/v1/webhooks/*`, `/v1/events/publish` |

Nothing here changes existing behaviour. The order below matters: **schema before
configuration**, because configuring a subsystem whose tables do not exist turns a
clean `503` into a `500`.

---

## 1. Database change control (ED-2026-08 §12)

Four migrations are pending: `000005` … `000008`.

### 1.1 Safety classification

All four are **`ONLINE_SAFE`**. They are EXPAND-phase only (§12.1): new tables,
new nullable or defaulted columns, and `CHECK` constraints that are **widened, not
narrowed**. Code running before them continues to operate, so there is no
deploy-ordering dependency in the risky direction.

Analysis behind that classification:

| Change | Lock | Duration |
|---|---|---|
| `CREATE TABLE` (5 new tables) | none on existing tables | instant |
| `ADD COLUMN` nullable / with constant default | `ACCESS EXCLUSIVE`, no rewrite on PG 11+ | milliseconds |
| `CREATE INDEX` on the new tables | tables are empty | instant |
| `CREATE INDEX` on `connectors` | blocks writes to `connectors` | milliseconds at current row count |
| `DROP`/`ADD CONSTRAINT … CHECK` on `connectors`, `webhook_deliveries` | `ACCESS EXCLUSIVE` + full scan to validate | milliseconds at current row count |

> **If `integration.connectors` has grown large by the time you run this**, the
> `CHECK` constraint validation scan is the only part that would become slow.
> Add it as `NOT VALID` then `VALIDATE CONSTRAINT` in a second statement, which
> takes only a `SHARE UPDATE EXCLUSIVE` lock. Re-check row counts before
> assuming the timings above still hold.

### 1.2 Sequence

Per §12.2. Do not skip step 7 — a migration runner exit code of 0 is not
evidence that the schema is correct.

```bash
# 1 · Reproduce in development first
psql "$DEV_DSN" -v ON_ERROR_STOP=1 \
  -f migrations/000005_connector_operations_invocations.up.sql \
  -f migrations/000006_webhook_subscriptions_deliveries.up.sql \
  -f migrations/000007_ed_2026_08_compliance.up.sql \
  -f migrations/000008_connector_credentials.up.sql

# 2 · Confirm the service starts and its existing tests pass against it
go build ./... && go test ./...

# 3 · Apply to STAGING through the controlled deployment identity
psql "$STAGING_DSN" -v ON_ERROR_STOP=1 -f migrations/000005_....up.sql   # etc.

# 4 · Regression: API, domain, tenant isolation, and the exact GoLite path
bash scripts/smoke_test.sh
```

**5 · Exercise recovery.** §12.2(5) is explicit that a destructive
down-migration is **not** a rollback strategy — `000007.down.sql` and
`000008.down.sql` discard DeliveryAttempt history and the credential audit
trail, both of which are evidence. Rehearse **forward-fix** on staging: leave the
schema in place, redeploy the previous application image, and confirm it still
serves the registry and DLQ. It will, because every change is additive.

**6 · Apply to production** through the controlled deployment identity, before
enabling any dependent configuration.

**7 · Verify the actual schema state**, not the runner's exit status:

```sql
-- Expect 5 rows
SELECT table_name FROM information_schema.tables
WHERE table_schema = 'integration'
  AND table_name IN ('connector_operations','connector_invocations',
                     'webhook_subscriptions','webhook_deliveries',
                     'webhook_delivery_attempts');

-- Expect 5 rows: the two credential/activation tables and their key columns
SELECT table_name, column_name FROM information_schema.columns
WHERE table_schema='integration'
  AND (table_name,column_name) IN
      (('connector_credentials','vault_path'),
       ('connector_credentials','fingerprint'),
       ('connector_activations','maker_identity'),
       ('connector_activations','checker_identity'),
       ('connectors','tenancy_mode'));

-- The §10 hard rule must be present as a DB constraint, not only in code
SELECT conname FROM pg_constraint WHERE conname = 'chk_maker_is_not_checker';
```

**8 · Deploy the application release**, run smoke tests, monitor.

**9 · No backfill or contract phase applies.** Every column is additive and
optional; nothing needs migrating and nothing is being removed yet.

**10 · Record** migration id and checksum, release id, executor identity,
start/end, verification output, and the evidence reference.

---

### 1.3 Moving the database to another server (#174)

Copying the `integration` schema is not enough on its own: two settings must move
with it, **unchanged**, or data already stored stops working. Neither may be
regenerated for the new server.

| Setting | What it protects in the database | If it changes |
|---|---|---|
| `SUBSCRIBER_HASH_KEY` | Registered UAT test subscribers (`connector_test_subscribers`), and the keyed hashes of MSISDNs and ICCIDs in stored callbacks and per-subscriber rate limits | No test SIM matches any more: every UAT call is refused as "not a test subscriber" until each SIM is registered again |
| `WEBHOOK_SECRET_ENC_KEY` (+ `WEBHOOK_SECRET_KEY_ID`) | Sealed signing secrets of outbound webhook subscriptions and of the generic inbound webhook endpoints (`/v1/webhooks/inbound/...`) | Those secrets cannot be opened: outbound deliveries fail as `SECURITY` (7.3) and inbound endpoints refuse every call until their secrets are rotated |

Not affected by either key: provider callback URLs (`/v1/callbacks/{provider}/...`,
Nexus and Transatel). Their token is stored as a plain SHA-256 and keeps working
after the move. Provider credentials are not in the database at all: they stay in
Vault, which must be the same Vault (or migrated with its paths unchanged).

Steps:
1. Confirm both settings are backed up somewhere other than the VM (a secrets
   manager), and read them from there for the new server.
2. Copy the `integration` schema (dump and restore), then run the migrations to
   the release's version (1.2).
3. Start the service with the same two settings and the same Vault.
4. Check: one test-SIM read on each UAT connector succeeds (proves
   `SUBSCRIBER_HASH_KEY`), and, where outbound webhooks exist, one delivery
   succeeds (proves `WEBHOOK_SECRET_ENC_KEY`).
5. Certifications, test records and evidence are copied with the schema: never
   recreate them, because they record calls that really happened.

No key value is ever written in this repository, an issue or a log.

## 2. Provision the secrets

### 2.1 Webhook signing-secret sealing key

```bash
openssl rand -hex 32
```

Set as `WEBHOOK_SECRET_ENC_KEY`. In production this should be delivered from
KMS/HSM, not pasted into a file.

Why it must be recoverable rather than hashed: webhook signatures are HMAC, which
is symmetric, so the dispatcher has to reproduce the secret to sign with it. A
one-way hash would make signing impossible. The key lives outside the database so
a stolen dump alone cannot forge a signature.

Leave `WEBHOOK_SECRET_KEY_ID=k1` and bump it only when the key is actually
rotated — sealed values carry the id, so old values remain openable.

### 2.2 Vault

The service needs read **and** write on the credential mount. Write is required
because ED-2026-08 §4.4 mandates that credentials arrive through an audited API
and forbids storing them anywhere else — there is deliberately no Postgres
fallback.

```hcl
# Least privilege: the service manages only its own derived paths.
path "zoikonex/data/tenants/*" {
  capabilities = ["create", "update", "read"]
}
path "zoikonex/metadata/tenants/*" {
  capabilities = ["read", "delete"]   # delete = revocation removes all versions
}
```

Use AppRole in production, not a root token. Set `VAULT_ADDR`, `VAULT_TOKEN`, and
leave `VAULT_MOUNT=zoikonex` unless the mount differs.

### 2.3 Egress policy

`EGRESS_BLOCKED_CIDRS` must list your internal service and DNS ranges. Loopback,
private, link-local, CGNAT, multicast, reserved and cloud-metadata ranges
(including `169.254.169.254`) are blocked in code and cannot be re-enabled.

§9.1 requires the network egress firewall to deny the same destinations
independently — application validation must not be the only barrier. Confirm with
Platform/SRE that the firewall rule exists before enabling webhooks.

Never set `EGRESS_ALLOW_PRIVATE_ADDRESSES=true` outside tests.

### 2.4 Confirm on startup

```
grep -E "sealer ready|resolver ready|onboarding ready|DISABLED" <service logs>
```

Three "ready" lines mean all subsystems are on. A `DISABLED` warning names the
variable that is missing.

---

## 3. Grant the scopes — to different people

§10's hard rule is that the identity which creates or materially changes a
production connection cannot be its checker. That is enforced in three places
(the usecase, the aggregate, and a DB `CHECK`), but it only produces the intended
*control* if the scopes are held by different humans.

| Scope | Held by | Purpose |
|---|---|---|
| `integration:connector:write` | Integration Engineer | register connections and operations, open activation requests (maker) |
| `integration:credential:write` | Integration Engineer | submit and revoke credentials |
| `integration:connector:certify` | Integration Engineer / QA | walk the sandbox certification gate |
| `integration:connector:qualify` | CI service account | record the automated qualification result |
| `integration:connector:approve` | QA/SRE, Product, and the conditional domain owners | stage 3–5 approvals |
| `integration:connector:activate` | Production Release Authority | stage 6, the checker |
| `integration:provider:invoke` | ZoikoNex domain service accounts | call a capability through the canonical contract, without naming a supplier |
| `integration:connector:invoke` | ZoikoNex domain service accounts | the low-level passthrough — names a connector, carries a provider-shaped payload |
| `integration:events:publish` | ZoikoNex domain service accounts | fan an event out to tenant webhooks |

> **Do not grant `approve` and `activate` to the same person.** The code will
> refuse them at the final step, and it will look like a bug rather than the
> control working.

`role_platform_admin` satisfies every scope, so it must not be the identity that
performs day-to-day onboarding.

---

## 4. Smoke verification

```bash
BASE=https://integration.api.zoikonex.com
TOKEN=<tenant admin JWT>

# Registry still works (must be unaffected by everything above)
curl -s "$BASE/v1/connectors" -H "Authorization: Bearer $TOKEN" | head -c 200

# Subsystem availability. Before configuration these return 503 with a message
# naming the missing variable; after it, 200/404 as appropriate.
curl -s -o /dev/null -w '%{http_code}\n' "$BASE/v1/hub"          -H "Authorization: Bearer $TOKEN"
curl -s -o /dev/null -w '%{http_code}\n' "$BASE/v1/invocations"  -H "Authorization: Bearer $TOKEN"
```

Webhook round trip, end to end:

```bash
# 1 · Register an endpoint. The signing secret is returned ONCE.
curl -s -X POST "$BASE/v1/hub" -H "Authorization: Bearer $TOKEN" \
  -d '{"callback_url":"https://your-test-endpoint.example.com/hooks"}'

# 2 · Publish a test event (needs integration:events:publish).
#     The body IS the canonical envelope and is forwarded byte for byte.
curl -s -X POST "$BASE/v1/events/publish" -H "Authorization: Bearer $SVC_TOKEN" \
  -d '{"event_id":"evt_smoke_1","event_type":"integration.smoke.v1","tenant_id":"'"$TENANT"'","payload":{}}'

# 3 · Confirm delivery and inspect the attempt record.
curl -s "$BASE/v1/webhooks/deliveries?limit=5" -H "Authorization: Bearer $TOKEN"
curl -s "$BASE/v1/webhooks/deliveries/$DELIVERY_ID/attempts" -H "Authorization: Bearer $TOKEN"
```

Expect `outcome_class=SUCCESS`, `breaker_state=CLOSED`, a populated `latency_ms`,
and a `response_fingerprint` — never a response body.

**Adversarial checks (§9.1, gate 9).** Each must be refused:

```bash
for url in \
  "http://tenant.example.com/hooks" \
  "https://user:pw@tenant.example.com/hooks" \
  "https://169.254.169.254/latest/meta-data/" \
  "https://127.0.0.1/hooks" \
  "https://2130706433/hooks" \
  "https://[::ffff:169.254.169.254]/hooks"
do
  printf '%s → ' "$url"
  curl -s -o /dev/null -w '%{http_code}\n' -X POST "$BASE/v1/hub" \
    -H "Authorization: Bearer $TOKEN" -d "{\"callback_url\":\"$url\"}"
done
```

All should be `400`. A `201` for any of them is a **Critical** finding — stop and
escalate to Security before proceeding.

**Maker–checker negative test (gate 10).** With one identity holding both
`approve` and `activate`, attempt to approve and then activate your own request.
The activate call must return `409 MAKER_CANNOT_CHECK`. Record the output; gate 10
requires this evidence.

---

## 5. Connect a provider (worked example: Stripe)

Via the UI at **`/admin/integration` → Provider connections**, or the API below.
Four steps, in this order — each is a gate, not a formality.

```bash
# 1 · Register the connection and declare the §4.1 topology.
#     Payments default to TENANT_MANAGED: the tenant is merchant of record and
#     funds settle to their account. Zoiko-managed card acquiring would make Zoiko
#     a payment facilitator and needs written Legal/Compliance classification.
curl -s -X POST "$BASE/v1/connectors" -H "Authorization: Bearer $TOKEN" -d '{
  "connector_name":"Stripe — card acquiring",
  "provider_name":"stripe",
  "connector_type":"PAYMENT_GATEWAY",
  "auth_type":"API_KEY",
  "base_url":"https://api.stripe.com",
  "timeout_ms":8000,
  "rate_limit_per_minute":100,
  "tenancy_mode":"TENANT_MANAGED",
  "contracting_entity":"GoLite Mobile Inc",
  "credential_scope":"TENANT",
  "funds_flow_mode":"direct-to-tenant",
  "merchant_or_payee_role":"TENANT",
  "regulated_role":"none — tenant is merchant of record",
  "data_processing_role":"PROCESSOR",
  "revenue_presentation":"N-A",
  "arrangement_version":"ARR-2026-014"
}'
# → {"connector_id":"..."}   status DRAFT

# 2 · Submit the credential. Goes straight to Vault; the response contains a
#     fingerprint and a last-four hint, never the key.
curl -s -X POST "$BASE/v1/connectors/$CID/credentials" -H "Authorization: Bearer $TOKEN" -d '{
  "environment":"PRODUCTION",
  "credential_type":"API_KEY",
  "value":"sk_live_REDACTED"
}'

# 3 · Register the operations Stripe may perform, then certify.
#     is_retryable MUST be false for a charge: retrying after an ambiguous
#     timeout would charge the customer twice.
curl -s -X POST "$BASE/v1/connectors/$CID/operations" -H "Authorization: Bearer $TOKEN" -d '{
  "operation_name":"charge_card",
  "http_method":"POST",
  "path_template":"/v1/payment_intents",
  "is_retryable":false,
  "description":"Create and confirm a payment intent"
}'
curl -s -X POST "$BASE/v1/operations/$OID/certify" -H "Authorization: Bearer $TOKEN" \
  -d '{"status":"SANDBOX_PASSED"}'
curl -s -X POST "$BASE/v1/operations/$OID/certify" -H "Authorization: Bearer $TOKEN" \
  -d '{"status":"CERTIFIED"}'

# 4 · Maker–checker. Three DIFFERENT identities.
curl -s -X POST "$BASE/v1/connectors/$CID/activation-requests" \
  -H "Authorization: Bearer $MAKER_TOKEN" -d '{"environment":"PRODUCTION"}'
# → returns required_approvals, computed from the topology. For a payment
#   connector: OPERATIONAL, BUSINESS, SECURITY, COMPLIANCE, LEGAL, FINANCE.

curl -s -X POST "$BASE/v1/activations/$AID/qualification" \
  -H "Authorization: Bearer $CI_TOKEN" -d '{"suite":"connector-qual-v1","digest":"...","passed":true}'

# one call per required role, each by that role's owner
curl -s -X POST "$BASE/v1/activations/$AID/approvals" \
  -H "Authorization: Bearer $APPROVER_TOKEN" -d '{"role":"SECURITY","decision":"APPROVED"}'

curl -s -X POST "$BASE/v1/activations/$AID/activate" \
  -H "Authorization: Bearer $CHECKER_TOKEN"
# → connector becomes ACTIVE
```

Then a ZoikoNex domain calls the capability — not Stripe:

```bash
curl -s -X POST "$BASE/v1/providers/payments/authorize" \
  -H "Authorization: Bearer $SVC_TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"idempotency_key":"'"$(uuidgen)"'",
       "amount":{"amount_minor_units":4999,"currency_code":"GBP"},
       "payment_method_token":"pm_...","capture":false,"reference":"ord_7c1f"}'
```

Nothing in that request names Stripe. The gateway resolves the tenant's active
`PAYMENT_GATEWAY` connector, translates through that provider's adapter, resolves
the credential from Vault, and translates the reply back into canonical types —
`{status, provider_reference, amount, ...}` with `status` one of `AUTHORIZED`,
`CAPTURED`, `PENDING`, `REQUIRES_ACTION`. **A `200` is not proof of payment; read
`status`.** Failures carry a canonical `code` and a `retryable` derived from it
(see API.INTEGRATION.md).

The older passthrough still exists and still works:

```bash
curl -s -X POST "$BASE/v1/connectors/$CID/invoke" \
  -H "Authorization: Bearer $SVC_TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"operation":"charge_card","payload":{"amount":4999,"currency":"usd"}}'
```

> Its `payload` is provider-shaped, so a caller using it writes Stripe's field
> names and **changing gateway later will break that caller**. §6.2 treats it as
> the stopgap for capabilities with no canonical operation yet. Point new callers
> at `/v1/providers/...`; only promise a tenant provider portability on that route.

### Adding a provider adapter

1. Create `internal/adapter/<provider>/` implementing `providercontract.Adapter`.
   `Build` returns a description of the call; `Parse` reads the response. **No HTTP
   client** — the invocation layer performs the request so the credential, timeout,
   rate limit, certification gate and ledger all still apply. An adapter with its
   own transport would bypass every one of them.
2. Pin the provider's API version as a constant and send it however the provider
   expects (§6.1). A provider-side default change must not alter behaviour silently.
3. Map every provider error onto the canonical `ErrorCode` set. Anything you cannot
   classify goes to `UNMAPPED_PROVIDER_ERROR` — non-retryable and logged as a work
   item. Do not coerce an unknown failure into a retryable class.
4. Keep every provider-shaped Go type **unexported**. `TestNoStripeTypeIsReachableFromACanonicalResponse`
   is the pattern: copy it, and it will catch a leak a review would not.
5. Capture real response fixtures under `testdata/` and write contract tests against
   them — §6.1 requires this, not merely recommends it. Include a decline, an auth
   failure, a rate limit, a 5xx, and a status your mapping does not know.
6. Register it in `cmd/server/main.go`. Duplicate registration for the same
   `(capability, provider)` fails at startup on purpose.
7. Register the operations the adapter names in the connector's capability matrix
   and certify them. The matrix, not the adapter, is what authorises a real call.

> **A second provider for the same capability is not yet supported.** The gateway
> refuses rather than picking by list order — which provider takes a payment is a
> commercial decision. §6.2 makes that second provider the trigger for building
> routing and failover.

---

## 6. Monitoring

| Signal | Where | Act when |
|---|---|---|
| Backlog age | oldest `PENDING`/`FAILED` `next_attempt_at` | rising steadily — a tenant endpoint or the dispatcher is stuck |
| Park/DLQ rate | `webhook_deliveries` by `status`, split by `outcome_class` | `CONTRACT` climbing means tenants are rejecting our payload shape |
| Breaker state | `webhook_delivery_attempts.breaker_state` | sustained `OPEN` per endpoint |
| `SECURITY` outcomes | `outcome_class='SECURITY'` | **any** — an egress refusal or TLS failure needs a human |
| Invocation failures | `connector_invocations` by `outcome` | `RATE_LIMITED` means our own limiter is throttling; `TIMEOUT` means the provider |
| Credential store | `credential_store` in `GET /health`; log lines with `alert=CREDENTIAL_STORE_UNAVAILABLE` (P1, every 5 minutes while it lasts) | **any** — see §7.5 |
| Credential expiry | `connector_credentials.expires_at` where `status='ACTIVE'` | within 14 days |
| Uncertified invocation attempts | `403 NOT_CERTIFIED` in logs | someone is trying to use an ungated operation |

SLI definitions are in ED-2026-08 §7.3. **Numeric SLO targets are not set here** —
they come from the v3.0 NFR register, and §7.3 forbids publishing a contractual
webhook SLA from the directive alone.

---

## 7. Incidents

### 7.1 Suspected credential exposure (§13.3 — presume compromise)

```bash
curl -s -X DELETE "$BASE/v1/credentials/$CREDENTIAL_ID?compromised=true" \
  -H "Authorization: Bearer $TOKEN" -d '{"note":"found in a CI log"}'
```

This removes all Vault versions and records `COMPROMISED`, which is a distinct
state from an orderly revoke so the incident is tracked rather than implicit.
Then work the §13.3 list: rotate at the provider, rotate every environment where
reuse is suspected, search repositories / CI variables / config history / tickets
/ logs / developer machines for copies, review the provider's own audit log for
anomalous use during the exposure window, and close through the standing
security-incident process with evidence linked.

### 7.2 A tenant reports missing webhooks

1. `GET /v1/hub` — is the subscription `PAUSED`? Check `last_failure_reason`.
2. `GET /v1/webhooks/deliveries?subscription_id=…` — were deliveries queued?
3. `GET /v1/webhooks/deliveries/{id}/attempts` — what did their endpoint return?
   `outcome_class` names whose problem it is: `CONTRACT` and `CONFIGURATION` are
   theirs, `TRANSIENT` and `SECURITY` are ours to investigate.
4. Three consecutive `410`s suspend an endpoint by design — it needs tenant
   reconfirmation, then `PATCH /v1/hub/{id}` with `{"status":"ACTIVE"}`, which
   also releases the held backlog.
5. Past 24 hours a delivery is `DEAD_LETTERED`; recover it with
   `POST /v1/dlq/{id}/reprocess`.
6. Past the retention window the payload is erased and replay is refused with
   `PAYLOAD_UNAVAILABLE_ERASURE`. This is correct — the platform must not
   fabricate an empty business event. Explain rather than work around it.

### 7.3 Sealing-key problems

`failed to open webhook signing secret` in the logs means
`WEBHOOK_SECRET_ENC_KEY` has changed or been lost. Deliveries fail as `SECURITY`
and are **not** discarded — they hold their 24-hour recovery window. Restore the
correct key and they drain. If the key is genuinely lost, existing subscription
secrets are unrecoverable: tenants must rotate via
`POST /v1/hub/{id}/rotate-secret`, and the 24-hour overlap window means they can
migrate without dropping deliveries.

### 7.4 Rollback

Forward-fix is the default. Every migration is additive, so the previous
application image runs unchanged against the new schema — redeploy it and the new
routes simply return `503`. Do **not** run the down migrations to "roll back":
they discard DeliveryAttempt history and the credential audit trail, which §14
requires as evidence.

---

### 7.5 Credential store (Vault) sealed or unreachable

**Symptom:** every connector call fails at once while Postgres and Kafka are up.
Invocations answer `502` with "credential resolution failed ... returned status
503", the SFTP routes answer `503 CREDENTIAL_STORE_UNAVAILABLE`, and `GET /health`
says `degraded` with `credential_store` down.

**Cause:** Vault starts sealed after every restart (its container, Docker or the
VM) and serves nothing until someone unseals it. The stored logins are not lost:
do not submit them again.

**Quick check:** `vault status` in the Vault container; `Sealed: true` confirms it.

**Fix:** the holder of the unseal key runs `vault operator unseal` in the Vault
container, once per key share required. Never send the key over chat. No service
restart is needed: the next call reads the login.

**Lesson (2026-12-27):** connector logins could not be read (Vault answered 503)
on the day the database on the same VM had restarted. Health still said `healthy`
and the SFTP routes said "no SFTP login is stored", which pointed at the wrong
problem. Both are corrected (#220).

⛔ **Still open:** nothing forwards these log alerts to a person yet (as §8.6),
and Vault has no auto-unseal, so every restart needs a manual unseal (DevOps).

---

## 8. Nexus / MVNOC (ZN-INT-IDD-001)

The MVNE behind subscriber activation, number portability, eSIM and usage. When
this connector is broken, customers have no phone service — which is a different
severity from a payment connector being broken, and the escalation should reflect
that.

**Status: not activatable.** Every certification gate has an open blocker. Ask
the service rather than a person:

```
GET /v1/connectors/{id}/certification-readiness
```

It is computed from the state of the code and the connector's records, not
maintained by hand, and it cannot report a gate as passed — the strongest thing
it says is `READY_TO_ASSESS`.

Lesson (28 Dec 2026): two blockers were fixed text and stayed after they were
untrue ("no plan codes registered", "egress address not confirmed") while live
lines had already been activated. Plan and billing codes are now counted from the
registered mappings, and the address is proven by the newest successful call in
the invocation ledger. Never add a blocker as fixed text when a record can answer
it. Quick check: `GET /v1/connectors/{id}/mappings` and
`GET /v1/invocations?connector_id={id}` must agree with G4 and G2.

### 8.1 Before anything else: the credentials are compromised

Both partner passwords (Zoiko Mobile, DriverX Mobile) were shared in plaintext
over chat during testing on 27 Aug 2026. INT-LCM-005 gives a confirmed or
suspected credential compromise a **1-hour absolute** window for revocation and
connection suspension.

Nothing should be written to Vault until MVNOC has issued new ones. Submit them
through `POST /v1/connectors/{id}/credentials` — never by pasting them anywhere
else, which is how this happened.

### 8.2 Diagnosing a failure

Nexus answers business failures with **HTTP 200** carrying a result code. A 200 in
a log line is not evidence a call worked.

| Symptom | Likely cause | Action |
|---|---|---|
| `nexus: login rejected` (4xx) | wrong, expired or disabled credential | Not retryable. Check with MVNOC; do not retry — some providers lock an account |
| `nexus: login endpoint unavailable` | provider-side or transport | Retryable. Check provider status before escalating |
| `nexus: login response carried no recognisable token` | the login response shape changed, or was never what we assumed | Capture the body (redact the token) and pin the field — see `testdata/README.md` §3 |
| `UNMAPPED_PROVIDER_ERROR` with a result code | the code is not in the connector's result-code registry | Add it with its documented meaning via `POST /v1/connectors/{id}/result-codes/import`; do not guess |
| `OUTCOME_UNKNOWN` on a write | the effect is genuinely unknown | **Do not retry.** See 8.3 |
| Connection reset with no HTTP response | egress is not presenting as `136.114.16.250` | Check NAT/gateway; T-Mobile refuses at the network edge regardless of the token |
| `AUTHENTICATION_FAILED` on a business call after working | token revoked before expiry | The provider invalidates the cache on 401 and re-logs in once. Repeated occurrences mean the account changed |

### 8.3 OUTCOME_UNKNOWN — the one that needs a human

This means a state-changing request was transmitted and we do not know whether it
took effect. It is **not** a synonym for failure, and treating it as one is how an
integration double-activates a SIM or double-submits a port.

INT-API-016: query provider state, then decide.

1. Identify the operation and the subscriber from the `IntegrationExecution`
   record and its `correlation_id`.
2. Read the provider's actual state with a **read** operation — `POST
   /subscriber/information` or `POST /port/status`. These have no side effect and
   are safe to repeat.
3. Compare against what was intended.
   - Effect applied → record it; do not repeat the call.
   - Effect not applied → re-issue the call with a **new** idempotency key. The
     original key is spent: the gateway answers it with the recorded result
     (migration 000026), or with "in progress" if its claim was never settled.
   - Still ambiguous → escalate to MVNOC. Do not guess.

Never resolve this by retrying and seeing what happens.

**Unsettled claim** (reconciliation exception, subject `claim:<connector>:<key>`):
the process stopped while the call was in flight, so there may be no
`IntegrationExecution` row at all. Find the subscriber from the caller's own
records for that idempotency key, then follow steps 2–3. The claim stays
`IN_FLIGHT`; it is kept as the record that the call was attempted.

When settled, record it on the exception (scope `integration:reconciliation:resolve`):
`PATCH /v1/reconciliation/exceptions/{id}` with `{"status":"INVESTIGATING"}` when
you take it, then `{"status":"RESOLVED","resolution_note":"<what Nexus showed and
what was done>"}`.

**Overdue PENDING write** (reconciliation exception on a `ConnectorInvocation`
whose description says "accepted for later completion … past its completion
deadline"): Nexus answered `100 INPROGRESS` and the final callback never came.
Before following steps 1–3 above, check why:

- `GET /v1/connectors/{id}/callbacks` — were notifications refused (source
  allowlist, URL secret) or stored `UNMATCHED`? An allowlist refusal means
  **every** async write is affected, not this one: fix the endpoint first.
- If a hold arrived ("held" in the description), the port is waiting on a
  resolution at the other carrier — follow it up with MVNOC, do not re-submit.

Completion deadlines are per operation and must be MVNOC's stated times:
`PUT /v1/operations/{id}/completion-deadline` with `{"completion_deadline_seconds": N}`
(`null` clears it). An operation without one is never reported; the readiness
report lists those under G6. Do not set one to quieten a noisy operation — clear
it and record why instead.

### 8.4 Emergency disablement (INT-ARC-004, 15 minutes absolute)

```
POST /v1/connections/{id}/kill-switch
```

Stops all traffic on that connection without redeploying anything. Per-tenant:
killing Zoiko Mobile's connection leaves DriverX Mobile running, because they are
separate connections on a shared connector with separate credentials.

To stop one operation rather than all of them, revoke its capability-matrix
entry — `DELETE /v1/operations/{id}` — which is the narrower instrument and the
right one when a single provider endpoint is misbehaving.

### 8.5 What must not be done

- **Do not certify an operation to make a call work.** Certification means a gate
  was exercised. `POST /v1/operations/{id}/certify` records a claim about
  evidence; using it to unblock a caller makes that claim false. `SANDBOX_PASSED`
  attaches the newest successful call by itself; a written `evidence_note` is only
  for operations that cannot be called before go-live.
- **Do not add a result code to the result-code registry by inference.** A guessed
  classification turns a decline into a retry, and a retry into a duplicate
  activation. Capture the provider's own taxonomy.
- **Do not edit a fixture to make a test pass.** If Nexus changed, bump
  `apiVersion`, capture a new fixture, and reason about the mapping.
- **Do not set `is_retryable` true on a mutating operation** until MVNOC confirms
  `partnerTransactionId` deduplicates. Until then INT-API-015 permits nothing
  else.

### 8.6 Alerting

Every 5 minutes the service reads the invocation ledger (and refused callbacks) and opens an incident in
`integration.incidents` for each connector that showed one of these signals. Any
occurrence counts: each names a specific condition with a specific owner, and a
count threshold would be a number nobody chose from evidence. One incident stays
open per connector and signal until someone closes it, so a sustained condition
does not produce one incident every 5 minutes.

| Signal | Severity | Counted from | What to do |
|---|---|---|---|
| Provider refused credentials | P1 | login before the call failed, result class `AUTH_FAILURE`, or HTTP 401 | §8.1 — check credential state and rotation first |
| Provider throttled calls our rate policies allowed | P1 | result class `RATE_LIMITED` or HTTP 429 from the provider | The rate-policy data (`reference-data/nexus/rate-policies.json`) is below MVNOC's real limit. Correct the data and confirm the limit with MVNOC |
| Traffic reached the provider's rate limit | P3 | outcome `RATE_LIMITED` (our policies refused before dispatch) | Expected protection. Sustained, it means demand exceeds 4 TPS bulk or 20 provisioning calls per subscriber per hour |
| Provider answers not in the result-code registry | P3 | result class `UNMAPPED` | Register the codes (IDD §8) |
| Provider failing: calls suspended by the circuit breaker | P1 | outcome `REJECTED`, breaker `OPEN` / `HALF_OPEN` | At least half of the connector's last 20 calls failed or timed out (5xx, 408/425/429, transport, or a result class `TRANSIENT` / `PROVIDER_FAULT` / `RATE_LIMITED` such as T-Mobile's GENS-0403). Callers get `503 PROVIDER_SUSPENDED`; nothing is sent. Check the provider's status with MVNOC, then look for `OUTCOME_UNKNOWN` writes from just before it opened (§8.3). It recovers by itself: one probe after 60 s, three good probes close it; a failed probe doubles the wait up to 15 min. Do **not** restart replicas to "reset" it — that only lets every replica hit a failing provider again |
| Provider calls reached the concurrency limit | P3 | outcome `REJECTED`, breaker `CLOSED` | The connector had `CONNECTOR_PER_CONNECTOR_CONCURRENCY` calls in flight on one replica. Nothing was sent. Sustained: the provider is slow (check latency) or demand exceeds the limit |
| Provider callbacks refused: source address not allowlisted | P1 | `provider_callback_refusals` (migration 000030): a callback with the endpoint's correct secret from an address not on its allowlist | Every result MVNOC sends from that address is lost and async writes stay `PENDING` (§8.3). List the addresses: `GET /v1/connectors/{id}/callback-refusals`. Send them to MVNOC and ask whether they are theirs. **Do not allowlist an address because it appears here** — a leaked secret looks the same. If MVNOC confirms it, add it (`PATCH` the endpoint's `allowed_source_cidrs`); if not, rotate the endpoint secret (`POST /v1/connectors/{id}/callback-endpoints` with `rotate`) and give MVNOC the new URL. A wrong secret is never recorded here (only logged), so this table is not a list of probes |

`OUTCOME_UNKNOWN` writes and idempotency claims left in flight by a stopped
process are raised by reconciliation as P1 exceptions (IDD §11), where they are
resolved — see §8.3.

List them with `GET /v1/incidents?status=OPEN`, and the reconciliation P1s with
`GET /v1/reconciliation/exceptions?status=OPEN&materiality=P1`.

Work them with `PATCH /v1/incidents/{id}` (scope `integration:incident:write`):
`INVESTIGATING` when taken, `RESOLVED` with a note saying what was found and done,
then `CLOSED`. A signal raises no new incident while its last one is `OPEN` or
`INVESTIGATING`, so **resolve an incident once handled** — otherwise a recurrence
goes unreported. Reconciliation escalations follow the same rule.

Every incident opened or moved also publishes `integration.incident.opened.v1`
/ `integration.incident.status_changed.v1` through the outbox (API.INTEGRATION.md).

The person on duty is told by text and email once the tenant has switched
on-call alerts on (§8.12). While they are off, someone must watch the list.

⛔ **Still open:** ports in flight beyond the agreed SLA need the SLA (IDD §13).

### 8.7 Canonical provisioning reads

`POST /v1/providers/provisioning/subscribers/lookup` (`provisioning.subscriber.get`)
and `POST /v1/providers/provisioning/devices/lookup` (`provisioning.device.get`).
Read-only. No provisioning write is routed through the canonical gateway.

**Prerequisites per tenant connection** (all existing, governed APIs — no
migration):

1. Seed the catalogue: `POST /v1/connectors/{id}/operations/seed`. This registers
   `nexus_subscriber_information` and `nexus_device_info` (UNCERTIFIED; UAT does not
   require certification, production does).
2. Load the result-code registry and rate policies:
   `POST /v1/connectors/{id}/reference-data/apply` (console: Carrier rules →
   **Load Nexus defaults**). It applies the shipped
   `reference-data/nexus/result-codes.json` and `rate-policies.json`. It resets
   those rows to the shipped values, so re-apply after a hand correction only if
   you mean to undo it (and fix the JSON instead). Without the
   codes every answer is `UNMAPPED_PROVIDER_ERROR` — the hard-coded Nexus table
   has been removed.
3. Statuses: the adapter translates the three values Nexus has been seen to
   return (`ACTIVE`, `SUSPEND`, `DEACTIVATED`, on the live test lines
   2026-12-15/16) itself (#173), so a new Nexus brand needs no STATUS mapping.
   The swagger gives the field no enum: if Nexus ever returns another value it
   reads `UNKNOWN` until a STATUS mapping for it is registered (an unverified
   mapping to `ACTIVE` is the failure this prevents).
4. UAT only: register the test SIMs with `POST /v1/connectors/{id}/test-subscribers`.

**UAT behaviour.** A SANDBOX connector with `uat_mode=PRODUCTION_TEST_SUBSCRIBERS`
serves subscriber lookups for registered test subscribers only; anything else is
refused before dispatch (`400 INVALID_REQUEST`, ledger `REJECTED`). Device
lookups are refused in UAT (`501`) because an IMEI/TAC cannot be checked against
the allowlist. The same refusal applies on the raw passthrough
(`POST /v1/connectors/{id}/invoke` → `403 UAT_OPERATION_NOT_ALLOWED`), matched by
catalogue name and by the `/device/device_info` path under any operation name;
nothing is sent and the ledger row is `REJECTED`.

**Bare HTTP 4xx (e.g. 404 with no result code).** The provider contract does not
say what this means — it may be a missing subscriber or a wrong `path_template`.
The canonical read reports it as `502 UNMAPPED_PROVIDER_ERROR` (not retryable),
never `DECLINED` or `RESOURCE_NOT_FOUND`. The ledger still records it as the
shared interpreter classifies it (`PROVIDER_REJECTED` / `BUSINESS_REJECTION`).
First check the operation's `path_template`; if it is right, raise with MVNOC.
Open item in ZN-INT-IDD-001 §13. A tenant with both an ACTIVE and a UAT Nexus connector is refused
as ambiguous.

| Symptom | Cause | Action |
|---|---|---|
| `state` is `UNKNOWN` | Nexus returned a status other than ACTIVE, SUSPEND or DEACTIVATED | Capture the value, find out its meaning from MVNOC, add it to `knownStates` in the adapter (or register a STATUS mapping for it) |
| `UNMAPPED_PROVIDER_ERROR` on every lookup | Result-code registry not imported for this connector | Step 2 above |
| `501` "not registered in the capability matrix" | Catalogue not seeded | Step 1 above |
| `501` "not invocable on this connection" | Production call to an UNCERTIFIED operation | Certify through the governed flow — not to unblock a caller (8.5) |
| `400` "does not target a registered test subscriber" | UAT and the MSISDN/ICCID is not registered | Register the test SIM, or use one that is |
| `422 DECLINED` with provider code 105 | Nexus: subscriber is not valid | Business answer, not a fault. Do not retry |

**Rollback**, cheapest first — none needs a migration:

1. **Data, no deploy:** revoke the two operations (`DELETE /v1/operations/{id}`) or
   use the connection kill switch (8.4). Lookups then answer `501`.
2. **One-line revert:** remove the `nexusadapter.NewRegistered(...)` registration in
   `cmd/server/main.go`. The routes answer `501` ("no adapter implements").
3. **Full revert** of the change. No schema to unwind.

### 8.8 Line protection: port-out validation and SIM-change lock (D08, backend #196)

customer-account holds each line's protection (transfer PIN as a hash, port-out
lock, SIM-change lock) and answers two questions from this service:

- **Port-out validation.** Nexus sends `PortoutValidation` to our callback URL and
  waits for a code. We ask `POST /v1/port-out-validations`: `7A` releases; `6H`
  holds (unknown number, no PIN yet, or 5 refused checks in 24 h) and opens an agent
  request; `6P`, `6D`, `8A`, `8C`, `8D` refuse.
- **SIM-change check.** Before `nexus_subscriber_sim_change` (matched by name, and by
  the `/subscriber/sim_change` path under any name) is sent, we ask
  `POST /v1/sim-change-checks` for the `msisdn` in the body. Anything but `ALLOWED`
  refuses the call before a credential is read; nothing reaches Nexus and the ledger
  row is `REJECTED`. Errors: `403 SIM_CHANGE_LOCKED` (lock on, or the line is not
  registered in customer-account), `400 SIM_CHANGE_UNVERIFIABLE` (no `msisdn` in the
  body), `503 SIM_CHANGE_CHECK_UNAVAILABLE` (customer-account not configured or not
  answering). This applies in UAT too: register a test line's protection before a
  SIM-change test.
- **Line cancellation check (47 CFR 64.6402(k)).** Before
  `nexus_subscriber_deactivate` or `nexus_subscriber_deactivate_batch` (matched by
  name and by path) is sent, we ask `POST /v1/line-cancellation-checks` for every
  `msisdn` in the body, one question per line, and recheck each one right before the
  send, as below. One refused line refuses the whole batch: take that line out and
  send the rest. Errors: `403 LINE_CANCELLATION_LOCKED`,
  `400 LINE_CANCELLATION_UNVERIFIABLE`, `503 LINE_CANCELLATION_CHECK_UNAVAILABLE`.
  `ACCOUNT_LOCKED` in the message means the whole account is locked for now: do not
  tell the caller why, refer them to the handler. `LINE_NOT_REGISTERED` means
  register the line's protection, then send it again. Unlike a SIM change, a line
  that is not registered can normally be cancelled; it is refused only while some
  account of the tenant is locked. No customer alert is sent. Transatel (UK) lines
  are outside this US rule and are not checked.
- **Recheck right before the send (D08 A4).** The check is made before the
  credential and the carrier login; a lock turned on during that time would
  otherwise not stop the change. So the check's `request_id` is confirmed with
  `POST /v1/sim-change-checks/{id}/confirm` immediately before the call, and
  again before a resend after a 401 re-login. A refusal there is
  `403 SIM_CHANGE_LOCKED` with `rechecked before sending` in the message;
  nothing reached the carrier. If the resend after a re-login is refused, the
  carrier's 401 stands (it did nothing). A SIM change that times out is sent
  once, never retried, and left `OUTCOME_UNKNOWN`: look the line up
  (`POST /subscriber/information`) before doing anything else.
  **Lesson (2026-12-24):** a check made before slow work is not a check at the
  commit. Quick check: on evidence-ledger,
  `GET /v1/evidence?aggregate_type=ProtectionRequest&aggregate_id=<request id>`
  shows the check and its recheck.

The full answer tables are in customer-account's API.INTEGRATION.md.

**Time limit (2026-12-28).** MVNO-C expects the port-out answer in 3 to 5 seconds
(Intake Forms of both brands). customer-account gets 2 seconds; after that the
answer is the fallback code, never `7A`, and the log says `no decision within 2s`.

**Lesson (2026-12-28), a limit per call is not a limit on the answer:** each HTTP
call had a 5 second limit, but one answer can take several (token, question, again
after a rejected token) and can wait for another caller's token renewal. A slow
identity-tenancy would have made the answer too late for MVNO-C. The limit is now
on the whole decision. Quick check:
`TestUnitASlowPortOutDecisionIsAnsweredInTimeWithTheFallback`.

**Setup per environment** (all four, or line protection stays off: every port-out
is held and every SIM change and Nexus cancellation refused):

1. In identity-tenancy, create a service account **in the platform tenant** with a
   client credential whose allowed scopes are exactly `platform:port-out:validate`,
   `platform:sim-change:check` (also covers cancellation checks) and
   `platform:line-alert:contact` (the last one
   reads the customer's verified email for the alert email fallback, below).
   customer-account refuses any other identity,
   including a person who is platform admin.
2. Set on integration-ecosystem: `CUSTOMER_ACCOUNT_URL`, `IDENTITY_TOKEN_URL`
   (identity's `POST /oauth/v1/token`), `LINE_PROTECTION_CLIENT_ID`,
   `LINE_PROTECTION_CLIENT_SECRET` (secret from the secret store, never committed).
3. Apply customer-account migrations through 000012.
4. Set `EVIDENCE_LEDGER_GRPC_ADDR` on customer-account (`evidence-ledger:50056`).
   Without it every answer is refused for lack of evidence, so every port-out is
   held and every SIM change and cancellation refused; customer-account logs
   `EVIDENCE_LEDGER_GRPC_ADDR not set: line protection writes are REFUSED`.
5. Check: startup must not log `line protection DISABLED`.

**Diagnosing:** a port-out answered `6H` with a log line `port-out validator
failed; answered with fallback` means customer-account could not be asked (down,
token refused, 5 s timeout). With no such line, the hold came from
customer-account: list `GET /v1/protection-requests?review_status=OPEN` there. A
SIM change refused with `SIM_CHANGE_CHECK_UNAVAILABLE` is the same cause.

**Working a held request:** verify the customer, register the line
(`POST /v1/accounts/{id}/line-protections` with the PIN the customer chooses) or
fix it (`PATCH /v1/line-protections/{id}`), then resolve the request with a note.
A held port-out is answered from the protection on the carrier's next retry; a
refused SIM change must be sent again. Never set a PIN or turn a lock off without
the customer.

**Lesson (2026-12-18):** existing ZM USA and DriverX customers are still in
BeQuick, so ZoikoNex holds almost no lines. An unknown number is held on a
port-out, not refused with `6A`: refusing would wrongly block every BeQuick
customer's lawful port. On a SIM change it is refused, because the lock cannot be
shown to be off. Until #193 brings the lines over, expect most requests in the
agent queue.
Quick check: `GET /v1/protection-requests?review_status=OPEN` on customer-account.

**Customer alerts (D08, 47 CFR 64.2010(h) and 52.37).** Every port-out
validation and every SIM-change request queues an SMS to the line when it is
received, before the carrier acts, refused and held requests included. The alert
is sent once through Nexus admin SMS (`nexus_notification_sms`, which reaches a
suspended line too) by the line alert sender, which checks every 5 s.

- A port-out is answered `7A` only if its alert is stored in the same
  transaction; otherwise the carrier gets the fallback code and asks again. A
  request that does not name the line's number and ICCID is still answered, so a
  lawful port is never held for that.
- A SIM change is not sent unless its alert is queued (`SIM change refused: the
  customer alert could not be queued`).
- An alert is never resent: the carrier does not deduplicate and a duplicate is
  visible to the customer. FAILED, UNKNOWN (timeout, or the sender stopped
  mid-call) and alerts still queued after 60 s each open an incident titled
  `Customer port-out|SIM-change alert ... (line ending NNNN)`. Contact the
  customer another way, then close the incident.
- The full number and ICCID are kept only until the alert is finished; after
  that only the last four digits remain.

**Setup, per MVNO-C connector:**
1. Register the operation `nexus_notification_sms` on the connector (it is in
   the Nexus catalogue).
2. `PUT /v1/connectors/{id}/line-alert-settings` with `service_grade` (the admin
   SMS code MVNO-C configured for the account; not in the swagger, ask MVNO-C),
   `language` (the carrier's language code) and the two messages, written and
   approved by the brand, each containing `{last4}`.
3. Check: readiness G3 no longer lists `no line alert settings`, and
   `GET /v1/line-alerts` shows new requests reaching SENT.

**Diagnosing:** `GET /v1/line-alerts?connector_id=` and the alert's `detail`.
`line alert settings` in the detail means step 2 was not done; `not sent:` means
the gateway refused before calling (operation not registered, connector not
active, UAT confinement); `carrier refused: ... GENS-...` is the Nexus result code
(an invalid service grade is a wrong `service_grade`). Startup logs `line alerts
are queued but NOT sent` when the provider gateway is off.

**Event traces (D08, Closure 04 C04-01).** The port-out answer, the SIM-change
gateway and the alert sender each have a `TestD08Trace...` test that runs the
real code with simulated edges and fails if the order is wrong (alert before
the carrier can act; no release without an alert; no resend). To write the
traces as Markdown for the evidence pack:
`D08_TRACE_DIR=<dir> go test -count=1 ./internal/usecase/callback/ ./internal/usecase/invocation/ ./internal/usecase/linealert/ -run D08`.
They are simulation, not live evidence.

**Email fallback (D08 A3.3).** When the SMS alert is FAILED or UNKNOWN, the
sender emails the customer once, before the alert is finished. The address is the
customer's verified email in customer-account (primary first; erased customers
have none), and the text is the brand's
(`PUT /v1/connectors/{id}/line-alert-email-settings`: a subject and a body per
request type, each body with `{last4}`). The email is sent even when the SMS
outcome is unknown: another channel is not a duplicate SMS. It is never resent:
`fallback_status` is claimed SENDING before the send. The incident still opens
and says whether the email went. `fallback_status` on `GET /v1/line-alerts` is
SENT, FAILED or NOT_AVAILABLE (with the reason: no text, no mail server, no
verified email). Switch-on: `SMTP_HOST` and `SMTP_FROM_ADDRESS` (an address the
brand approved; never defaulted), the scope `platform:line-alert:contact` on the
service client, customer-account with `POST /v1/line-alert-contact-lookups`, and
the brand's text. An alert whose sender stopped mid-call (abandoned) gets no
email, because its number is already cleared; its incident asks for a person.
Lesson: the SMS settings cannot be saved until MVNO-C supplies `service_grade`,
so the email text has its own settings; keep it that way, or the fallback would be
blocked exactly when the SMS is.
Quick check: `GET /v1/line-alerts?limit=20`; a row with status FAILED or UNKNOWN
has a `fallback_status`.

**Safe Connections alert holds (directive ZN-PC-004-F, 2026-12-24).** Before
every alert the sender asks customer-account `POST /v1/line-alert-hold-checks`
whether the line has an active hold. A held line gets nothing: no SMS, no email,
no incident; the alert is finished WITHHELD and its number cleared, so a line
separation is never announced to an alleged abuser. If the check itself fails,
nothing is sent either: the alert is FAILED and its incident asks a person, and
every alert incident now says to ask a Safe Connections handler before contacting
anyone about the line. Holds are placed and released in customer-account
(`/v1/line-protections/{id}/alert-holds`, scope `customer:safe-connections:manage`,
granted only to trained handlers). They are recorded in the Evidence Ledger and
never published as events. The check is asked at send time, not queue time, so a
hold placed after a request was queued still stops its alert. Switch-on: the same
service client and scope as the email fallback (`platform:line-alert:contact`);
without customer-account configured the sender logs a warning at start and sends
without the check.
Lesson: `line_alerts` has two checks that list statuses (`chk_line_alert_status`
and `chk_line_alert_identifiers`, which ties a cleared number to a finished
status). A new status must be added to both; unit tests cannot see this, the DB
test found it (migration 000040).
Quick check: `GET /v1/line-alerts?limit=20` shows WITHHELD rows only for held
lines, with no SMS invocation.

Not yet covered for Safe Connections: the confidential intake route and case
record, and the statutory exceptions to SIM and port authentication and locks
for a legitimate separation request.

**Not covered yet:** a second phone number as fallback, and DriverX data-only
lines, which may not receive SMS at all (asked of MVNO-C). Other US carriers (GoLite on BlueConnects) need their own SMS
route (Twilio, per the founder's 2026-12-20 decision).
Quick check: `GET /v1/line-alerts?limit=20`, every row SENT.

---

### 8.9 MVNOC SFTP file server (SIM inventory, #191)

MVNO-C delivers each brand's SIM inventory as files on its SFTP server
(`sftp://cdr.mvnoc.ai:10022`), not through the Nexus API. ZoikoNex reads it
through an `MFT_SFTP` connector, **read-only**: it lists folders and previews
files; it never stores, changes or deletes a file on the server.

**Setup per brand tenant:**

1. Register a connector with `provider_name: mvnoc_sftp`. The provider catalogue
   fills `connector_type: MFT_SFTP`, `auth_type: SSH_PASSWORD` and
   `base_url: sftp://cdr.mvnoc.ai:10022`.
2. Submit the brand's SFTP login as an `SSH_PASSWORD` credential (`username`,
   `password`), environment `PRODUCTION`. It is kept in Vault at the path derived
   for the tenant and connector, and gets no display hint.
3. List: `GET /v1/connectors/{id}/sftp/files?path=` (scope `integration:mft:read`).
   Preview: `GET /v1/connectors/{id}/sftp/preview?path=&rows=` gives size,
   SHA-256, line count, delimiter, header and up to 20 sample rows. A run of 8+
   digits is masked to its last 4 and a 4-7 digit run is hidden. PIN, PUK, key and
   activation code columns, and any `LPA:1$...` code, are hidden whole.
4. Import SIMs (#192), per `sim_out` file. The console screen SIM Inventory does
   these steps; by API:
   1. `GET /v1/connectors/{id}/sftp/sim-batch?path=sim_out/<file>` (scope
      `integration:mft:sim-export`: the answer holds full ICCIDs. Tenant admins have
      it; anyone else needs it granted).
   2. Check `line_report.report_date` is at most two days old, and `rows` against
      the file's line count less the header.
   3. Send its `batch` to order-management `POST /v1/sim-inventory/batches`, review
      the quarantined rows, then approve or reject. Nothing enters stock before.
5. List the account's existing lines (#193): `GET /v1/connectors/{id}/sftp/lines`
   (scope `integration:mft:line-export`: the answer holds full numbers and ICCIDs).
   It reads the newest `subscriber_report`. Check `line_report.report_date` is
   at most two days old. The report has no customer name. Keep the answer out of
   issues and chat.

**File alarms (2026-12-28).** Every hour the service checks each brand's files,
read-only, and opens an incident (`GET /v1/incidents?status=OPEN`, work it as in 8.6):

| Incident | Severity | When |
|---|---|---|
| File server presents another host key | P1 | At once |
| No daily line report on the file server | P2 | The folder has none |
| Daily line report is late | P2 | The newest is more than two days old |
| Daily line report has a future date | P2 | Named for a day after tomorrow (UTC) |
| Daily line report cannot be used | P2 | Cut short, missing columns, or another account's line |
| Daily line report repeated for a date | P2 | Same content as the report before it |
| Files cannot be read from the file server | P2 | Two checks in a row failed |
| Daily line report missing for a date | P3 | A day in the last seven has none, although days around it do |
| SIM order file delivered twice | P3 | Two orders with the same content (`.csv` and `.txt` of one order is normal) |

A missing day, a repeated report and a repeated order are reported once: the file
stays on MVNO-C's server, so resolving the incident does not open it again. A
connector without a login is not checked, and neither is any while Vault cannot be
read (7.5); both are logged. Not checked: a sudden drop in the number of lines.

**Lesson (2026-12-28), how old a normal report is:** the check said "yesterday's or
today's", but at 06:43 UTC on 28 December the newest report was for the 26th, so
that rule would refuse a normal day. Two days is what was seen, not a promise by
MVNO-C. If "is late" opens on ordinary days, ask MVNO-C for the delivery time and
change `lateAfterDays`.

**What the files are (seen 2026-12-28):**

| Folder | Content |
|---|---|
| `sim_out` | One file per SIM order MVNO-C fulfilled (`.csv`, and the same as `.txt`). No status column: it says what the brand received, not what is still free |
| `subscriber_report` | `DSR_<account>_<date>.csv`, daily: each line's number, ICCID, state, billing code and bundle. Account 47 is ZM USA, 70 is DriverX |
| `report` | Monthly service invoices (`.xlsx`) |
| `cdr`, `pr_cdr`, `pr_subscriber_report` | Not read yet. The `pr_` folders exist on DriverX only; opening a `pr_subscriber_report` file was refused ("permission denied"), asked MVNO-C |

A `sim_out` file with an activation code column holds eSIMs; one without holds
physical SIMs. Only the four column layouts seen are accepted; another answers
`422 FILE_NOT_USABLE` until its mapping is checked and added to `simLayouts`.
A SIM on the newest line report is quarantined as `ON_CARRIER_LINE`. A SIM whose
line ended before that report is not caught here: the carrier verification that
every imported SIM needs before it can be reserved decides that.

**Lesson (2026-12-28), activation codes in the preview:** the preview masked only
digit runs, so eSIM activation codes, which mix letters and digits, were shown.
Anyone holding an unused code can install that eSIM. Now hidden by column name and
by pattern, also when a file has no header line. Quick check:
`TestPreviewShowsNoActivationCodePINOrPUK`.

**Host key pin.** The catalogue pins the server's ED25519 key
`SHA256:sxBeVw23hVpFIFhnClGlwR/cDDuBtzeZHec9n5oMHP8` (first contact 2026-12-19).
A server presenting any other key is refused (`502 HOST_KEY_MISMATCH`): do not
"fix" this by changing the pin without confirming the new key with MVNO-C.

**Lesson (2026-12-19), host key type:** the server holds three host keys,
ED25519 `sxBeVw23...`, ECDSA `SHA256:1UGioERqxUte9FjNtDrllg3aiMGI1gwg/1wSiNQW7gQ`
and RSA `SHA256:w4qESClF7EaA9IuQcs0gXsHuQ0nWAZkEeJiaoJjDJcE`. A client shows
whichever type it asks for first; Go asked for another type than the pinned
ED25519 and refused the connection (`HOST_KEY_MISMATCH`) although the server was
the right one. The catalogue therefore pins the key **and its type**
(`host_key_algorithm: ssh-ed25519`), and the client asks for that type only.
Quick check without logging in:
`ssh -o BatchMode=yes -o HostKeyAlgorithms=ssh-ed25519 -o PreferredAuthentications=none -p 10022 probe@cdr.mvnoc.ai true`
then compare the key it records.

**Lesson (2026-12-21), SFTP has its own IP allowlist:** both logins were
refused ("Permission denied", in ZoikoNex `502 SFTP_FAILED` "unable to
authenticate") although the passwords were right. MVNO-C confirmed the cause:
the backend IP had been whitelisted for the Nexus API only, and SFTP access is a
separate whitelist entry. A non-allowed address is not refused at connection: it
reaches the server and fails at the password step, so "the server is reachable"
proves nothing about the allowlist. Fix: ask MVNO-C to whitelist the backend IP
for SFTP explicitly, for each account (their IT takes up to 5 days; requested
2026-12-21, working for both accounts since 2026-12-28). When a backend IP changes, request API and SFTP separately.
Quick check: `GET /v1/connectors/{id}/sftp/files` from the deployed backend; a
`502 SFTP_FAILED` with "unable to authenticate" means the login or the IP
allowlist, never ZoikoNex's pin (that is `HOST_KEY_MISMATCH`). Before
suspecting the password, confirm with MVNO-C that the calling IP is on the SFTP
allowlist.

### 8.10 Manual changes in the provider portal (business flows section 6)

A change made directly in the MVNO-C portal (suspend, plan change, SIM change,
...) is allowed only as an approved incident or operational exception. Record it
at once: `POST /v1/connectors/{id}/manual-changes` with the line, the operation,
the incident reference, the reason, who did it in the portal and when.

- From then on ZoikoNex refuses automated writes naming that line
  (`409 MANUAL_CHANGE_OPEN`): it must not act on a line state someone changed
  behind it.
- Reconcile with `POST /v1/manual-changes/{id}/reconcile`, giving the same line:
  ZoikoNex re-reads it from the provider (canonical subscriber lookup), stores the
  state and plan it reports with the lookup's invocation id, and lifts the block.
  If the provider cannot say the state (`PROVIDER_STATE_UNKNOWN`), the change stays
  open; try again later.
- The line is stored only as keyed hashes and last four digits
  (`SUBSCRIBER_HASH_KEY`), so the reconcile request gives it again.
- Quick check: `GET /v1/manual-changes?status=OPEN` lists what still blocks lines.
- Stock affected by a manual change is held through SIM custody
  (order-management `POST /v1/sim-inventory/custody`, QUARANTINED) until reconciled.

## 9. Transatel — Zoiko Mobile UK (ZN-INT-MVNO-001 §5C, #72)

The MVNA/MVNE for Zoiko Mobile UK on the EE network. Same severity as Nexus: when
it is broken, UK customers cannot be activated or looked up.

**Status (2026-12-17): ZM UK connected in test mode.** The adapter follows
Transatel's public OpenAPI spec (connectivity-management subscribers 1.43, see
`internal/adapter/transatel/README.md`). The ZM UK connector holds the API
login (Transatel issued a token), two registered test SIMs and the product to
service profile list. Still to confirm on the first live calls: which APIs the
account may use (the token's scope is `uaa-compatibility`), and the API spelling
of the service profiles.

Activation also needs the canonical gateway to route provisioning writes, which
it does not yet.

### 9.1 Onboarding prerequisites (per tenant connection)

Set the connector's `base_url` to `https://api.transatel.com` (each Transatel API
has its own path prefix on that host), `uat_mode` to `PRODUCTION_TEST_SUBSCRIBERS`
(Transatel has no separate test host), and register the test SIMs.

1. Seed the operations: `POST /v1/connectors/{id}/operations/seed` registers the
   whole Transatel catalogue (`internal/adapter/transatel/catalog.go`), every row
   UNCERTIFIED, reads retryable and writes never:

   | Operation name | Method | Path template | Canonical operation |
   |---|---|---|---|
   | `transatel_subscriber_get_by_iccid` | GET | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}` | `provisioning.subscriber.get` |
   | `transatel_subscriber_get_by_msisdn` | GET | `/connectivity-management/subscribers/api/subscribers/msisdn/{msisdn}` | `provisioning.subscriber.get` |
   | `transatel_transaction_get` | GET | `/connectivity-management/subscribers/api/transactions/{transactionId}` | (direct invoke) |
   | `transatel_sim_activate_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/activate` | `provisioning.sim.activate` |
   | `transatel_subscriber_suspend_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/suspend` | `provisioning.subscriber.suspend` |
   | `transatel_subscriber_reactivate_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/reactivate` | `provisioning.subscriber.restore` |
   | `transatel_subscriber_terminate_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/terminate` | `provisioning.subscriber.terminate` |
   | `transatel_subscriber_sim_swap_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/sim-swap` | (direct invoke) |
   | `transatel_subscriber_msisdn_swap_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/msisdn-swap` | (direct invoke) |
   | `transatel_subscriber_modify_by_iccid` | POST | `/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/modify` | (direct invoke) |
   | `transatel_uk_portability_get` | GET | `/connectivity-management/subscribers/api/portability/uk` | (direct invoke) |
   | `transatel_uk_port_in_request_by_iccid` | POST | `/connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/request` | (direct invoke) |
   | `transatel_uk_port_date_change_by_iccid` | POST | `/connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/portability-date/update` | (direct invoke) |
   | `transatel_uk_port_cancel_by_iccid` | POST | `/connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/cancel` | (direct invoke) |
   | `transatel_uk_switch_code_request_by_iccid` | POST | `/connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/{codeType}/request` | (direct invoke) |
   | `transatel_esim_get_by_iccid` | GET | `/sim-management/sims/api/esims/sim-serial/{iccid}` | (direct invoke) |
   | `transatel_esim_release_by_iccid` | PATCH | `/sim-management/sims/api/esims/sim-serial/{iccid}` | (direct invoke) |
   | `transatel_webhook_list` | GET | `/webhooks/api/webhooks` | (direct invoke) |
   | `transatel_webhook_create` | POST | `/webhooks/api/webhooks` | (direct invoke) |
   | `transatel_webhook_update` | PUT | `/webhooks/api/webhooks/{webhookId}` | (direct invoke) |
   | `transatel_webhook_send_test_event` | POST | `/webhooks/api/webhooks/{webhookId}` | (direct invoke) |

   Terminate, SIM swap and eSIM release cannot be undone: test them only on a
   spare SIM. In UAT the SIM serial or number in the path, and `newSimSerial`,
   `msisdn` or `portabilityMsisdn` in a body, must all be registered test
   subscribers; the UK portability read is refused in UAT (it is addressed by
   query). The PAC / STAC request and the eSIM release answer with a credential
   (the code, the activation code and QR): it goes back to the caller once and
   is never stored. Cancelling a PAC / STAC is not in the catalogue: the code
   would sit in the URL path. UK porting must not be used for a customer until
   UK Operations has signed off the dates, notifications and switching rules.
2. Register PLAN mappings (canonical product → its Transatel **bundle
   profile**, for example `Zoiko 10GB`) and approve them. Without one, an
   activation for that product is refused with `INVALID_REQUEST`. Register two
   BILLING_CODE settings: `transatel.activation_profile` = `Commercial Zoiko`
   (every SIM is activated on it; required) and `transatel.rate_plan` =
   `MVNA Wholesale PAYM 7` (the account's wholesale rate plan). Keep the names
   exactly as Transatel spells them. A new line is activated on Commercial
   Zoiko, then moved to its bundle with `transatel_subscriber_modify_by_iccid`
   (`{"serviceProfile": "<bundle>"}`) once the ACTIVATED event confirms it. No STATUS mapping is needed: the adapter translates Transatel's
   status list itself.

### 9.2 Diagnosing a failure

Transatel signals failure through HTTP status with an RFC 7807 body. The error
code is the body's `title`, the message its `detail`.

| Symptom | Likely cause | Action |
|---|---|---|
| Every call rejected "login to transatel failed: oauth2: token_url refused" | `token_url` is not `https`, or not on the `base_url` host | Correct the credential or `base_url`; the secret is never sent to another host |
| Every call rejected "login to transatel failed: oauth2: token request rejected: HTTP 401 (invalid_client)" | Wrong or revoked client id/secret. **Check our side first:** run `scripts/transatel-login-check.sh <file>` (see 9.7). If it says ACCEPTED, the credential is right and the fault is ours | If the script says REFUSED, ask Transatel for the API client ID and secret and re-submit through onboarding. If it says ACCEPTED, see 9.7 |
| `AUTHENTICATION_FAILED` with `INSUFFICIENT_PERMISSION` | The account is not entitled to this API | Ask the Transatel account manager to grant it |
| `UNSUPPORTED_OPERATION` with `NOT_IMPLEMENTED` (HTTP 501) | Service not available to the account | Ask the Transatel account manager |
| `501` "not registered in the capability matrix" | Operation not registered | 9.1 step 1 |
| `UNMAPPED_PROVIDER_ERROR` on a 404, 405, 406 or 415 | Wrong `path_template`, method or content type: Transatel's 404 means the URL maps to no operation | Check the registered operation against 9.1 |
| `RESOURCE_NOT_FOUND` with `SUBSCRIBER_NOT_FOUND` | The SIM or number is not on the account | Check the identifier |
| `state` is `UNKNOWN` | Line is `Available`, `Loaded`, `Pre-Activated` or `TestMode` (not in service), or Transatel sent a status outside its list | Read the raw status in the execution record |
| `plan_reference` empty on lookups | Service profile not mapped back to a product | 9.1 step 2 |
| `INVALID_REQUEST` "no registered transatel service profile" | Activation for an unmapped product | 9.1 step 2. Do not map it to "any" profile |
| `INVALID_REQUEST` "no activation profile is configured" | The `transatel.activation_profile` setting is missing | 9.1 step 2: register it as `Commercial Zoiko` |
| `INVALID_REQUEST` "addressed by ICCID" | A write carried only an MSISDN | Look the line up first and send its SIM serial |
| `DECLINED` with `CONFLICT` "Another request is still pending on this SIM card" | An earlier request on the SIM has not finished | Wait for it; do not retry blindly |
| `DECLINED` on activation | SIM not in an activatable state, or a bad request | Read the subscriber first. Do not retry the activation |
| `OUTCOME_UNKNOWN` on activation | 5xx, timeout, or an unreadable 2xx after the request was sent | **Do not retry.** See 9.3 |

### 9.3 OUTCOME_UNKNOWN on activation

Same rule as Nexus (8.3, INT-API-016): query, then decide. The activation's
`externalReference` is the idempotency key, so the Transatel transaction can be
matched to the exact ZoikoNex attempt.

1. Find the `IntegrationExecution` record and its idempotency key.
2. Read the line with `provisioning.subscriber.get` by ICCID (no side effect).
3. Line active on the intended plan → record it; do not repeat the call. Line still
   inactive → re-issue with the **same** idempotency key. Still ambiguous → escalate
   to Transatel with the `externalReference`.

An accepted activation is reported as `PENDING`, unconfirmed: Transatel answers 201
with a transaction id and `transactionStatus` PENDING or SUCCESS, which covers only
the synchronous step. Do not treat the line as live until a read shows `Active`,
the transaction's `asyncStatus` is `DONE`, or the ACTIVATED event arrives.

### 9.4 Events (callbacks)

Transatel sends events (activated, suspended, reactivated, terminated, swaps,
UK porting) to a webhook registered with its webhooks API. They arrive at
`POST /v1/callbacks/transatel/{endpoint_id}/{token}`, through the same receiver,
tables and outbox as Nexus callbacks.

1. Create the connector's callback endpoint:
   `POST /v1/connectors/{id}/callback-endpoints`. Its `url` (shown once) is
   `.../v1/callbacks/transatel/{endpoint_id}/{token}`.
2. Register the webhook with Transatel through the platform, so the client
   secret never leaves Vault: invoke `transatel_webhook_create`
   (`POST https://api.transatel.com/webhooks/api/webhooks`). It is an
   account-level call, allowed in test mode without a test SIM. Body:
   `targetUrl` = that URL, **`secret` = the `{token}` segment of it**,
   `status` = `active`, `mvnoRef` = our account, `email` = the ops contact,
   `events` = the subscriber and UK portability types we use.
   The secret is required: an event without a valid `X-TSL-Signature-256`
   (`sha256=` + hex HMAC-SHA256 of the raw body, keyed by the token) is
   refused with `401`.
3. Rotating the endpoint changes the token, so update the webhook's
   `targetUrl` and `secret` at Transatel in the same change.

What is stored: the event header and an allowlist of body fields, with MSISDN
and SIM serial kept only as last four digits and a keyed hash. PAC / STAC codes,
IMSI and metadata are never stored. Each stored event is published as
`integration.transatel.<event>.received.v1` (for example
`integration.transatel.subscriber_activated.received.v1`). A redelivery (same
body) is acknowledged again but not stored or published twice. France and
Belgium portability events, and any type we do not know, are stored as
`UNKNOWN_TYPE` and logged for attention.

Matching: a write's 201 carries Transatel's `transactionId`, which the
invocation ledger records. The event that reports the write done (ACTIVATED,
SUSPENDED, REACTIVATED, TERMINATED, MODIFIED, SIMCARD/SWAPPED, MSISDN/SWAPPED)
carries the same id and completes that invocation as SUCCESS, whichever arrives
first. A failed transaction raises no event: read it with
`transatel_transaction_get` (`asyncStatus` ERROR).

### 9.5 Emergency disablement and rollback

Kill switch and operation revocation work exactly as for Nexus (8.4). Rollback,
cheapest first, none needs a migration:

1. **Data, no deploy:** revoke the operations (`DELETE /v1/operations/{id}`) or use
   the connection kill switch.
2. **One-line revert:** remove the `transateladapter.New(...)` registration in
   `cmd/server/main.go`. The routes answer `501`.
3. **Full revert** of the change. No schema to unwind.

### 9.6 Alerting

⛔ **Not configured.** Transatel rate limits, quota and SLAs are account-specific
and not yet known. Signals to alert on once thresholds exist: token-fetch failures,
`OUTCOME_UNKNOWN` count on activation, `UNKNOWN` state rate on lookups, activations
`PENDING` beyond the agreed SLA.


### 9.7 Lessons from connecting ZM UK (2026-12-17)

Written down so the next connection does not repeat them.

1. **The login is the API login.** For account `MVNA_UK_EEL_ZOIKOTELECOM` the
   "username" and "password" Transatel gave are the API **client ID** and
   **client secret**. They are typed into the Connect screen as such.
2. **Transatel wants the client ID and secret exactly as typed.** The token
   source form-encodes them before HTTP Basic, as RFC 6749 §2.3.1 says
   (`!` → `%21`, `%` → `%25`). Transatel does not undo that, so a secret with
   symbols was refused as `invalid_client` although it was correct. Since
   backend #187 the token source retries once with the values as typed after
   `401 invalid_client`, only when the encoding changed them. If a login is
   refused again, prove which side is wrong before asking anyone:
   `scripts/transatel-login-check.sh <file>` sends the values exactly as typed
   and prints only ACCEPTED or REFUSED with Transatel's error code. Write the
   file with an editor (two lines, `CLIENT_ID=` and `CLIENT_SECRET=`), and
   `shred -u` it afterwards: the platform keeps the credential in Vault.
3. **No carrier rules for Transatel.** Transatel ships no result codes or rate
   limits (the adapter reads its answers itself), so the console's setup must
   not wait for them. Fixed in frontend #162; the provider catalogue's
   `ships_reference_data` says which providers have them.
4. **Activation profile versus bundle.** Every SIM is activated on the profile
   "Commercial Zoiko"; the data bundle profile (Zoiko 1GB … Unlimited) is
   applied afterwards with modify (9.1 step 2).
5. **Profile names are display names** in the documents we were given; confirm
   the API spelling on the first live lookup before activating anything.
6. **A working login is not permission.** The token can be issued while an API
   still answers `403 INSUFFICIENT_PERMISSION` ("not allowed with current
   scope"); the token's `scope` shows what the account may do. On 2026-12-17 the
   ZM UK login had only `uaa-compatibility`: SIM management (eSIM reads) worked,
   subscribers and webhooks were refused. Only Transatel can grant scopes. Check
   each API with one read before planning tests on it.

## 10. BT Wholesale — Zoiko Broadband (issue #69)

The fixed-broadband supplier: address lookup, line availability, appointments and
orders. Adapter: `internal/adapter/btwholesale`, `provider_name` `bt-wholesale`,
capability `FIXED_BROADBAND`. Source: the April 2026 BT handover DOCX (the HTML flow
document is supplementary). Behaviour, headers, mappings and error classes are in
`API.INTEGRATION.md`, "Fixed broadband".

**Status: reads only.**

- Address search (API 2), line availability (API 3) and appointment search (API 6)
  are dispatched by the canonical gateway. Only the first two have a northbound
  HTTP route, both read-only and both requiring the `integration:provider:invoke`
  scope (no `Idempotency-Key`):
  - `POST /v1/providers/broadband/addresses/search`
  - `POST /v1/providers/broadband/lines/availability`
- Appointment search, qualification and the writes (address registration,
  appointment booking, order submission) have **no HTTP route**. Appointment
  search waits for BT to confirm it holds no slot.
- Address registration, appointment booking and order submission (APIs 4, 7, 9) are
  implemented but **not enabled**. `cmd/server` does not build the gateway
  `WithBroadbandWrites`, and no `SiteContactResolver` exists to supply an order's
  site contact. `WithBroadbandWrites(nil)` enables nothing and logs an error.
- Writes and qualification are refused on `POST /v1/connectors/{id}/invoke`
  (`403 CANONICAL_GATEWAY_ONLY`) whatever their certification, so certifying them
  does not open a direct path around the gateway. This applies to every
  `FIXED_BROADBAND` connector, whatever its `provider_name`. The reads stay callable there.
- Credential views show no hint for an OAuth2 credential on a `FIXED_BROADBAND`
  connector, so a hint stored before the hint correction (taken from
  `apigw-client-id`) is never shown. No resubmission is needed.
- Qualification (API 5) is refused in every configuration until BT confirms
  whether it holds anything.
- The API 8 notification parser exists but **no inbound route** is exposed.

Enabling writes is a code change plus a review, not a configuration toggle. It needs:
a resolver implementation owned with the customer-account domain, a decision on
evidence and compensation for each write, and BT's answers to the open questions in
`API.INTEGRATION.md` §9.

### 10.1 Onboarding a connection

1. Register the connector: `connector_type` `FIXED_BROADBAND`, `provider_name`
   `bt-wholesale`, `auth_type` `OAUTH2_CLIENT_CREDENTIALS`, `base_url` = BT's API
   host over `https`.
2. Submit the credential through onboarding: `client_id`, `client_secret`,
   `token_url` (BT's `/oauth/accesstoken` on the same host). For orders, also `value`
   = the apigw-client-id and `header_name` = `apigw-client-id`. Take the values from
   BT's credential issue through the secrets process. **Never** copy them from the
   handover documents, which contain sample credentials that must be treated as
   exposed.
3. Seed the matrix: `POST /v1/connectors/{id}/operations/seed`. Seven operations,
   all `UNCERTIFIED`. Certify the two reads first. Do not set `is_retryable` on
   anything else. The BT interpreter ignores it for every other operation anyway.
4. Register the connector's mappings and have a **second identity** register them
   (INT-ARC-012). The minimum for reads is none. Appointment search needs
   `bt.appointment_product_family` and `bt.appointment_product_specification`
   (`BILLING_CODE`). The full table is in `API.INTEGRATION.md`. An unmapped value
   is refused with `501` naming the missing mapping, and is never sent with a default.

### 10.2 Diagnosing a failure

The ledger never holds BT's error text, only `<code> BT Wholesale answered HTTP
<status>`. That is deliberate: BT error bodies may echo customer contact details.
To see the body, reproduce against BT's sandbox, and give BT the request's
`APIGW-Tracking-Header`. Note it is not stored in the ledger. Correlate by time,
operation and `X-Correlation-ID` (sent whenever the call carries a correlation id).

| Symptom | Likely cause | Action |
|---|---|---|
| Every call rejected "… oauth2: token_url refused" | `token_url` not `https`, or not on the `base_url` host | Correct the credential or `base_url` |
| Every call rejected "… token request rejected: HTTP 401" | Wrong or revoked client id/secret | Re-submit the credential through onboarding |
| Every call rejected "… token response is not a usable bearer token" | BT answered the token request in a non-RFC shape (the HTML shows camelCase) | Capture the response shape (without the token) and raise it with BT. Do not patch the generic OAuth2 source |
| `501` "lacks configuration this operation requires" on orders | Credential has no `value` (apigw-client-id), or `header_name` is not `apigw-client-id` | 10.1 step 2 |
| `501` "… is not configured: register a … mapping" | Missing mapping | 10.1 step 4 |
| `501` "not registered in the capability matrix" | Matrix not seeded | 10.1 step 3 |
| `501` "broadband writes are not enabled" | Expected in this deployment | None. See Status |
| `501` "no site contact resolver is configured" | Expected in this deployment | None. See Status |
| `AUTHENTICATION_FAILED` on calls, token fine | Token not accepted for that API, or apigw-client-id wrong | Check the BT account's API entitlements |
| `UNMAPPED_PROVIDER_ERROR` on a bare `404` | Probably a wrong path | Compare the registered path with the catalogue |
| `UNMAPPED_PROVIDER_ERROR` on a 2xx read | Response shape differs from the DOCX sample | Capture the shape from the sandbox and raise it |
| Address search returns candidates without `district_code` | Matches the DOCX sample, which has none | Line availability needs it. Confirm with BT where it comes from |
| `OUTCOME_UNKNOWN` | 5xx, timeout or unreadable 2xx on a write, appointment search or qualification | **Do not retry.** See 10.3 |

### 10.3 OUTCOME_UNKNOWN on a write

INT-API-016 applies: establish what happened, then decide. There is **no documented
order-status or appointment-status API**, so this cannot be done from ZoikoNex.

1. Find the ledger row (`bt_product_order_create`, `bt_appointment_create` or
   `bt_geographic_address_create`) and its idempotency key.
2. Ask BT, giving the time, the `order_reference` (sent as `externalId`) and the
   operation. For an order, an API 8 notification for that `externalId` (once
   notifications are routed) also settles it.
3. Effect applied → record it and do not resubmit. Not applied → resubmit with a
   **new** idempotency key only after confirming. The old key replays the recorded
   answer and never reaches BT again.

### 10.4 Emergency disablement and rollback

Kill switch and operation revocation work as for Nexus (8.4). Rollback, cheapest
first, none needs a migration:

1. **Data, no deploy:** revoke the operations (`DELETE /v1/operations/{id}`) or use
   the connection kill switch.
2. **One-line revert:** remove the `btadapter.New(...)` registration in
   `cmd/server/main.go`. Broadband calls answer `501`.
3. **Full revert** of the change. No schema to unwind. The invocation gateway's
   `Decorators` option is unused without the BT registration.

### 10.5 Alerting

⛔ **Not configured.** BT's rate limits and SLAs are not documented. Signals to
alert on once thresholds exist: token-fetch failures; `AUTHENTICATION_FAILED` rate;
`OUTCOME_UNKNOWN` on any BT operation (every one needs a human); `501`
"lacks configuration" (a connection missing its apigw-client-id).

### 8.11 Line changes asked for on the customer page (closure item 15)

Suspend, resume, new SIM, new plan and turn off. Order: the console asks
customer-account (identity check and permission), which asks
order-management-provisioning (`ordering.line_actions`), which sends it here once
under the action's own id. This service asks for the line's locks right before
sending. The action becomes `DONE` only when a subscriber read shows it; billing
then follows from the event `ordering.line_action.completed.v1`.

Before it can work for a brand, the operations `provisioning.subscriber.suspend`,
`.restore`, `.terminate`, `.change_sim` and `.change_plan` must be registered and
certified on its connector. Otherwise each change ends as refused with
`UNSUPPORTED_OPERATION`, and nothing is sent.

| Seen | Cause | Do |
|---|---|---|
| Alert `LINE_ACTION_UNCLEAR` (ordering) | No proof from the carrier for 30 minutes, or our record of the send is gone | Look at the line in the carrier's portal. If it did change, the action finishes by itself within 30 minutes. If not, close it on the customer page with "It did not happen". Never send it again by hand first |
| Alert `LINE_ACTION_NOT_APPLIED` (billing) | The carrier did it, but the plan in billing could not follow, for example its price was withdrawn meanwhile | Correct the plan in Billing by hand |
| Refused, "nothing was sent" | A lock on the line, or an open manual change | Clear that first, then ask again |

Lesson: a refusal before sending releases the idempotency claim, so the status
then reads `NOT_SENT`. The reason is only in the answer to the change itself;
ordering keeps it in the action's note.

### 8.12 On-call alerts (closure item 32, test T19)

Every 10 seconds the service looks for `OPEN` incidents of the severities the
tenant chose (P1 always) and tells the person on duty at level 1 by text and
email. If nobody takes the incident within the tenant's `ack_minutes`, level 2
is told, then level 3, then everybody on the list three times, then everybody
once an hour. A level with nobody on duty, or nobody who can be reached, is
skipped. If every message of a step failed, the next level is told at once.

Taking the incident (`PATCH /v1/incidents/{id}` to `INVESTIGATING`, or "Take it"
in the console) stops the messages. There is no separate acknowledgement.

**Switching it on, per tenant** (console, Incidents & On-call, On call tab):

1. Add people. Each confirms their phone and email by reading back a code.
2. Give them shifts so level 1 is covered day and night. Levels 2 and 3 are advised.
3. Choose the minutes, the severities and who decides on a rollback or on
   stopping sales (the recovery authority, named in each email). Switch on.

Incidents opened before the switch are not sent. When level 1 has a gap in the
next 24 hours, the hourly check opens a P1 incident, "Nobody is on call".

**Texts go through the tenant's own carrier** (Nexus admin SMS, as in §8.8), so:

- The connector needs `nexus_notification_sms` registered and its line alert
  settings (`service_grade` and `language`, from MVNO-C). Until then the screen
  says texts cannot be sent.
- A person's phone must be a line on that brand's carrier account. No other
  number can be texted: `subscriber/information` gives us the SIM number the
  carrier requires, read at each send so a SIM change does not matter.
- While the connector is in UAT, the line must be a registered test subscriber.
- **When the carrier itself is down, texts fail too.** Email is then the only
  way, so everybody on the rota needs a confirmed email.

**Server settings**

| Setting | Without it |
|---|---|
| `SMTP_HOST`, `SMTP_FROM_ADDRESS` (and the mail login) | no emails |
| `APP_BASE_URL` | messages have no link |
| `ONCALL_HEARTBEAT_URL` | nobody is told when this server itself stops |

`ONCALL_HEARTBEAT_URL` belongs to a monitor outside our server. It is called
once a minute after a run without errors; the monitor alerts when the calls
stop. This is the only alarm for a full outage, because a stopped server cannot
send its own.

**When an alert did not arrive.** Open the incident: "Who was told" shows each
message. `SENT` means the carrier or the mail server took it. Neither tells us
whether it arrived; an answer to that is the person taking the incident.

| What you see | Do |
|---|---|
| "Nobody was told" | On-call was off, or the severity is not chosen |
| "Nobody could be reached" | No confirmed phone or email, or no channel is set up on the server |
| Text failed, "the carrier gave no line for this number" | The phone is not a line of this brand, or the carrier did not answer the lookup |
| Text failed, "carrier refused" | The carrier's result code follows; see §8.8 |
| "The part that sends alerts is not running" | The checker has had no run without errors for a minute. Look for `on-call:` in this service's log |

**Test after each deployment and each change of the rota** (T19): have somebody
on duty, cause a P1 on a test connector (a wrong credential), do not take it,
and check that level 1 and then level 2 are told. Take it, and check that it
stops. Keep the incident's "Who was told" as evidence.

Not covered: push messages to a phone app, phone calls, and incidents for
services other than this one. Only this service opens incidents.
