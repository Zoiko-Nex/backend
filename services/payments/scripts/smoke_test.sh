#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# payments — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8096 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH: verifies RS256 JWTs from identity-tenancy via JWKS. Start with
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8096}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_CAPTURED='pay00001-0000-4000-8000-000000000001'   # CAPTURED card
SEED_AUTHORISED='pay00002-0000-4000-8000-000000000002' # AUTHORISED card
SEED_MOMO='pay00003-0000-4000-8000-000000000003'       # CREATED mobile money
SEED_MOMO_PROVIDER_ID='sim_pay000030000'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }
field()  { printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -n1 | sed 's/.*:"//;s/"$//'; }

echo "${DIM}── payments smoke test ─────────────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

# ── Health (public) ──────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/payments && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi
check "GET /health" "200" "$(status "$(req GET '/health')")"
check "GET /swagger (public docs)" "200" "$(status "$(req GET '/swagger')")"

# ── Token from identity-tenancy ───────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL.${RST}"; exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
[ -n "$ACCESS_TOKEN" ] \
  && check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired" \
  || check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN${RST}"
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── Auth guards ────────────────────────────────────────────────────────────────
check "GET /v1/payment-intents (no token => 401)" "401" "$(status "$(req GET '/v1/payment-intents')")"
check "POST /v1/payment-intents (no token => 401)" "401" "$(status "$(req POST '/v1/payment-intents' '{}')")"

# ── Read seeded data ─────────────────────────────────────────────────────────────
check "GET /v1/payment-intents (list)" "200" \
  "$(status "$(req GET '/v1/payment-intents' '' "${AUTH[@]}")")"
check "GET /v1/payment-intents/{id} (seeded CAPTURED)" "200" \
  "$(status "$(req GET "/v1/payment-intents/$SEED_CAPTURED" '' "${AUTH[@]}")")"
check "GET /v1/payment-intents/{id} (404)" "404" \
  "$(status "$(req GET '/v1/payment-intents/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/payment-intents/dashboard" "200" \
  "$(status "$(req GET '/v1/payment-intents/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/payment-intents/{id}/events (seeded)" "200" \
  "$(status "$(req GET "/v1/payment-intents/$SEED_CAPTURED/events" '' "${AUTH[@]}")")"

# ── Create → authorise → capture lifecycle (idempotent) ──────────────────────────
NEW_RAW="$(req POST '/v1/payment-intents' \
  '{"account_id":"acc00001-0000-4000-8000-000000000001","customer_id":"c0570001-0000-4000-8000-000000000001","payment_rail":"CARD","provider_name":"STRIPE","amount_minor_units":1599,"currency_code":"USD","payment_method_token":"pm_test_visa"}' \
  "${AUTH[@]}" -H 'Idempotency-Key: smoke-create-1')"
check "POST /v1/payment-intents (create CARD)" "200|201" "$(status "$NEW_RAW")"
NEW_ID="$(field "$(body "$NEW_RAW")" payment_intent_id)"
[ -n "$NEW_ID" ] || NEW_ID="$SEED_AUTHORISED"

check "POST /v1/payment-intents (create — idempotent replay)" "200|201" \
  "$(status "$(req POST '/v1/payment-intents' \
    '{"account_id":"acc00001-0000-4000-8000-000000000001","customer_id":"c0570001-0000-4000-8000-000000000001","payment_rail":"CARD","provider_name":"STRIPE","amount_minor_units":1599,"currency_code":"USD","payment_method_token":"pm_test_visa"}' \
    "${AUTH[@]}" -H 'Idempotency-Key: smoke-create-1')")"

check "POST .../authorise (CREATED => AUTHORISED)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/authorise" '{}' "${AUTH[@]}")")"
check "POST .../authorise (idempotent replay)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/authorise" '{}' "${AUTH[@]}")")"
check "POST .../capture (AUTHORISED => CAPTURED)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/capture" '{}' "${AUTH[@]}")")"
check "POST .../capture (idempotent replay)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/capture" '{}' "${AUTH[@]}")")"

# ── Decline path ──────────────────────────────────────────────────────────────────
DECLINE_RAW="$(req POST '/v1/payment-intents' \
  '{"account_id":"acc00001-0000-4000-8000-000000000001","customer_id":"c0570001-0000-4000-8000-000000000001","payment_rail":"CARD","provider_name":"STRIPE","amount_minor_units":500,"currency_code":"USD","payment_method_token":"tok_decline_card"}' \
  "${AUTH[@]}" -H 'Idempotency-Key: smoke-decline-1')"
DECLINE_ID="$(field "$(body "$DECLINE_RAW")" payment_intent_id)"
check "POST .../authorise (declined token => FAILED, 200)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$DECLINE_ID/authorise" '{}' "${AUTH[@]}")")"

# ── Void path ───────────────────────────────────────────────────────────────────────
VOID_RAW="$(req POST '/v1/payment-intents' \
  '{"account_id":"acc00001-0000-4000-8000-000000000001","customer_id":"c0570001-0000-4000-8000-000000000001","payment_rail":"CARD","provider_name":"STRIPE","amount_minor_units":700,"currency_code":"USD","payment_method_token":"pm_test_void"}' \
  "${AUTH[@]}" -H 'Idempotency-Key: smoke-void-1')"
VOID_ID="$(field "$(body "$VOID_RAW")" payment_intent_id)"
check "POST .../void (CREATED => VOIDED)" "200" \
  "$(status "$(req POST "/v1/payment-intents/$VOID_ID/void" '{"reason":"smoke void"}' "${AUTH[@]}")")"

# ── Refund the seeded captured payment (partial) ──────────────────────────────────
check "POST .../refunds (partial refund)" "200|201" \
  "$(status "$(req POST "/v1/payment-intents/$SEED_CAPTURED/refunds" \
    '{"refund_amount_minor_units":2500,"currency_code":"USD","reason_code":"CUSTOMER_REQUEST","idempotency_key":"smoke-refund-1"}' \
    "${AUTH[@]}")")"
check "POST .../refunds (over-refund => 422)" "422" \
  "$(status "$(req POST "/v1/payment-intents/$SEED_CAPTURED/refunds" \
    '{"refund_amount_minor_units":999999,"currency_code":"USD","reason_code":"CUSTOMER_REQUEST","idempotency_key":"smoke-refund-over"}' \
    "${AUTH[@]}")")"
check "GET .../refunds (list)" "200" \
  "$(status "$(req GET "/v1/payment-intents/$SEED_CAPTURED/refunds" '' "${AUTH[@]}")")"

# ── Settlement on the seeded captured payment ─────────────────────────────────────
check "POST .../settlements (CAPTURED => SETTLED)" "200|201|409" \
  "$(status "$(req POST "/v1/payment-intents/$SEED_CAPTURED/settlements" \
    '{"provider_name":"STRIPE","settlement_batch_id":"batch-smoke-1","gross_amount_minor_units":10000,"fee_amount_minor_units":290,"currency_code":"USD"}' \
    "${AUTH[@]}")")"
check "GET .../settlements (list)" "200" \
  "$(status "$(req GET "/v1/payment-intents/$SEED_CAPTURED/settlements" '' "${AUTH[@]}")")"

# ── Cross-currency settlement (FX) on the captured lifecycle intent ───────────────
# Settling in a currency != the intent currency requires an FX snapshot.
check "POST .../settlements (cross-currency, no FX => 422)" "422|409" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/settlements" \
    '{"provider_name":"STRIPE","gross_amount_minor_units":1500,"fee_amount_minor_units":50,"currency_code":"EUR"}' \
    "${AUTH[@]}")")"
check "POST .../settlements (cross-currency, with FX => SETTLED)" "200|201|409" \
  "$(status "$(req POST "/v1/payment-intents/$NEW_ID/settlements" \
    '{"provider_name":"STRIPE","gross_amount_minor_units":1500,"fee_amount_minor_units":50,"currency_code":"EUR","fx_rate_id":"fx-smoke-1","fx_rate_source":"ECB","fx_rate_value":"0.9210"}' \
    "${AUTH[@]}")")"

# ── Webhook reconciliation (public, HMAC skipped in dev) ──────────────────────────
WEBHOOK_BODY='{"tenant_id":"1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d","provider_event_id":"evt-smoke-momo-1","kind":"AUTHORISED","provider_payment_id":"'"$SEED_MOMO_PROVIDER_ID"'","amount_minor_units":25000,"currency_code":"USD"}'
check "POST /v1/webhooks/mtn_momo (confirm async auth)" "200" \
  "$(status "$(req POST '/v1/webhooks/mtn_momo' "$WEBHOOK_BODY")")"
check "POST /v1/webhooks/mtn_momo (duplicate => 200 dedup)" "200" \
  "$(status "$(req POST '/v1/webhooks/mtn_momo' "$WEBHOOK_BODY")")"
check "POST /v1/webhooks/mtn_momo (missing tenant => 400)" "400" \
  "$(status "$(req POST '/v1/webhooks/mtn_momo' '{"provider_event_id":"x","kind":"AUTHORISED","provider_payment_id":"y"}')")"

# ── Chargeback webhook (recorded + emits payment.chargeback.recorded.v1) ──────────
CHARGEBACK_BODY='{"tenant_id":"1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d","provider_event_id":"evt-smoke-cb-1","kind":"CHARGEBACK","provider_payment_id":"sim_pay000010000","amount_minor_units":10000,"currency_code":"USD"}'
check "POST /v1/webhooks/stripe (chargeback => 200 recorded)" "200" \
  "$(status "$(req POST '/v1/webhooks/stripe' "$CHARGEBACK_BODY")")"
check "POST /v1/webhooks/stripe (chargeback duplicate => 200 dedup)" "200" \
  "$(status "$(req POST '/v1/webhooks/stripe' "$CHARGEBACK_BODY")")"

# ── Negative ──────────────────────────────────────────────────────────────────────
check "POST /v1/payment-intents (bad json => 400)" "400" \
  "$(status "$(req POST '/v1/payment-intents' '{not-json' "${AUTH[@]}" -H 'Idempotency-Key: smoke-bad')")"
check "POST /v1/payment-intents (bad rail => 400)" "400" \
  "$(status "$(req POST '/v1/payment-intents' \
    '{"account_id":"acc00001-0000-4000-8000-000000000001","customer_id":"c0570001-0000-4000-8000-000000000001","payment_rail":"CRYPTO","provider_name":"STRIPE","amount_minor_units":100,"currency_code":"USD"}' \
    "${AUTH[@]}" -H 'Idempotency-Key: smoke-badrail')")"

# ── Summary ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-60s %-8s %-12s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..112})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r r n a e note <<< "$row"
  printf '%-15s %-60s %-8s %-12s %s\n' "$r" "$n" "$a" "$e" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else
  echo "${RED}✗ $FAIL of $TOTAL failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1
fi
