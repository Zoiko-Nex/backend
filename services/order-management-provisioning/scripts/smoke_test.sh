#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# order-management-provisioning — API smoke test
#
# Hits every HTTP endpoint once and prints a PASS/FAIL table.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8083 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH MODEL (federation): verifies RS256 JWTs issued by identity-tenancy against
# its JWKS. Start this service with IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks.
# The script mints an admin token from identity-tenancy POST /oauth/v1/token.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8083}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

# Seeded UUIDs (see seed/SEED.md).
SEED_ACTIVE_ORDER='d0000001-0000-4000-8000-000000000001'
SEED_PENDING_ORDER='d0000002-0000-4000-8000-000000000002'
SEED_CUSTOMER='cc000001-0000-4000-8000-000000000001'
SEED_ACCOUNT='ac000001-0000-4000-8000-000000000001'
SEED_PRODUCT='b0000001-0000-4000-8000-000000000001'
SEED_PENDING_PROV='b9000002-0000-4000-8000-000000000002'
SEED_ESIM='5111d002-0000-4000-8000-000000000002'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()

check() {
  local name="$1" expect="$2" actual="$3" note="${4:-}"
  if [[ "$actual" =~ ^($expect)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$name|$actual|expected $expect|$note")
  else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$name|$actual|expected $expect|$note"); fi
}
req() {
  local method="$1" path="$2" data="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$data" ]; then curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" -H 'Content-Type: application/json' "$@" -d "$data"
  else curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"; fi
}
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── order-management-provisioning smoke test ──────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

# ── 0. Liveness ────────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/order-management-provisioning && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── 1. Token from identity-tenancy ──────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL.${RST}"; exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
[ -n "$ACCESS_TOKEN" ] && check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired" \
  || check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN${RST}"
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── 2. Auth guards ───────────────────────────────────────────────────────────────
check "GET /v1/orders/{id} (no token => 401)" "401" "$(status "$(req GET "/v1/orders/$SEED_ACTIVE_ORDER")")"
check "POST /v1/orders (no token => 401)"      "401" "$(status "$(req POST '/v1/orders' '{}')")"

# ── 3. Orders ────────────────────────────────────────────────────────────────────
check "POST /v1/orders (create)" "201" \
  "$(status "$(req POST '/v1/orders' '{"customer_id":"'"$SEED_CUSTOMER"'","account_id":"'"$SEED_ACCOUNT"'","order_type":"NEW_SERVICE","catalog_version_id":"CATALOG-2026-Q2","currency_code":"USD","country_code":"US","jurisdiction_code":"US-CA"}' "${AUTH[@]}")")"
check "POST /v1/orders (missing customer => 422)" "422" \
  "$(status "$(req POST '/v1/orders' '{"account_id":"'"$SEED_ACCOUNT"'","order_type":"NEW_SERVICE","catalog_version_id":"X","currency_code":"USD"}' "${AUTH[@]}")")"
check "GET /v1/orders/{id} (seeded)" "200" "$(status "$(req GET "/v1/orders/$SEED_ACTIVE_ORDER" '' "${AUTH[@]}")")"
check "GET /v1/orders/{id} (404)"    "404" "$(status "$(req GET '/v1/orders/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/accounts/{id}/orders"  "200" "$(status "$(req GET "/v1/accounts/$SEED_ACCOUNT/orders" '' "${AUTH[@]}")")"
check "GET /v1/customers/{id}/orders" "200" "$(status "$(req GET "/v1/customers/$SEED_CUSTOMER/orders" '' "${AUTH[@]}")")"
check "POST /v1/orders/{id}/items (add)" "201" \
  "$(status "$(req POST "/v1/orders/$SEED_PENDING_ORDER/items" '{"product_id":"'"$SEED_PRODUCT"'","catalog_version_id":"CATALOG-2026-Q2","quantity":1,"amount_minor_units":2000,"currency_code":"USD"}' "${AUTH[@]}")")"
check "GET /v1/orders/{id}/items (list)" "200" "$(status "$(req GET "/v1/orders/$SEED_PENDING_ORDER/items" '' "${AUTH[@]}")")"

# Order lifecycle on the PENDING order: VALIDATE → CONFIRM → START_PROVISIONING → ACTIVATE.
# Each is valid only once; re-runs hit an illegal transition (422). 200|422 tolerates both.
check "PATCH /v1/orders/{id} (VALIDATE)"           "200|422" "$(status "$(req PATCH "/v1/orders/$SEED_PENDING_ORDER" '{"action":"VALIDATE"}' "${AUTH[@]}")")"
check "PATCH /v1/orders/{id} (CONFIRM)"            "200|422" "$(status "$(req PATCH "/v1/orders/$SEED_PENDING_ORDER" '{"action":"CONFIRM"}' "${AUTH[@]}")")"
check "PATCH /v1/orders/{id} (START_PROVISIONING)" "200|422" "$(status "$(req PATCH "/v1/orders/$SEED_PENDING_ORDER" '{"action":"START_PROVISIONING"}' "${AUTH[@]}")")"
check "PATCH /v1/orders/{id} (ACTIVATE)"           "200|422" "$(status "$(req PATCH "/v1/orders/$SEED_PENDING_ORDER" '{"action":"ACTIVATE"}' "${AUTH[@]}")")"
check "PATCH /v1/orders/{id} (bad action => 400)"  "400"     "$(status "$(req PATCH "/v1/orders/$SEED_ACTIVE_ORDER" '{"action":"FLY"}' "${AUTH[@]}")")"

# ── 4. Provisioning ──────────────────────────────────────────────────────────────
check "POST /v1/provisioning (create)" "201" \
  "$(status "$(req POST '/v1/provisioning' '{"order_id":"'"$SEED_ACTIVE_ORDER"'","customer_id":"'"$SEED_CUSTOMER"'","account_id":"'"$SEED_ACCOUNT"'","product_id":"'"$SEED_PRODUCT"'","service_type":"MOBILE_DATA","jurisdiction_code":"US-CA"}' "${AUTH[@]}")")"
check "GET /v1/provisioning/{id} (404)" "404" "$(status "$(req GET '/v1/provisioning/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/provisioning/{id} (seeded)" "200" "$(status "$(req GET "/v1/provisioning/$SEED_PENDING_PROV" '' "${AUTH[@]}")")"
check "PATCH /v1/provisioning/{id} (START)"    "200|422" "$(status "$(req PATCH "/v1/provisioning/$SEED_PENDING_PROV" '{"action":"START"}' "${AUTH[@]}")")"
check "PATCH /v1/provisioning/{id} (ACTIVATE)" "200|422" "$(status "$(req PATCH "/v1/provisioning/$SEED_PENDING_PROV" '{"action":"ACTIVATE","provider_ref":"RSP-SMOKE","network_identity":"310150999"}' "${AUTH[@]}")")"

# ── 5. SIMs ──────────────────────────────────────────────────────────────────────
SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"
check "POST /v1/sims (add to inventory)" "201" \
  "$(status "$(req POST '/v1/sims' '{"iccid":"8901260SMOKE'"$SFX"'","sim_type":"PHYSICAL","jurisdiction_code":"US-CA"}' "${AUTH[@]}")")"
check "GET /v1/sims/{id} (seeded eSIM)" "200" "$(status "$(req GET "/v1/sims/$SEED_ESIM" '' "${AUTH[@]}")")"
check "GET /v1/sims/{id} (404)" "404" "$(status "$(req GET '/v1/sims/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/customers/{id}/sims (list)" "200" "$(status "$(req GET "/v1/customers/$SEED_CUSTOMER/sims" '' "${AUTH[@]}")")"
# eSIM lifecycle: ASSIGN (from INVENTORY) → ACTIVATE.
check "PATCH /v1/sims/{id} (ASSIGN)" "200|422" \
  "$(status "$(req PATCH "/v1/sims/$SEED_ESIM" '{"action":"ASSIGN","customer_id":"'"$SEED_CUSTOMER"'","account_id":"'"$SEED_ACCOUNT"'","order_id":"'"$SEED_ACTIVE_ORDER"'"}' "${AUTH[@]}")")"
check "PATCH /v1/sims/{id} (ACTIVATE)" "200|422" \
  "$(status "$(req PATCH "/v1/sims/$SEED_ESIM" '{"action":"ACTIVATE","msisdn":"+14155550200"}' "${AUTH[@]}")")"
check "PATCH /v1/sims/{id} (bad action => 400)" "400" "$(status "$(req PATCH "/v1/sims/$SEED_ESIM" '{"action":"TELEPORT"}' "${AUTH[@]}")")"

# ── 6. Negative: malformed JSON => 400 ───────────────────────────────────────────
check "POST /v1/orders (bad json => 400)" "400" "$(status "$(req POST '/v1/orders' '{not-json' "${AUTH[@]}")")"

# ── Report ───────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-48s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..108})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-48s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1; fi
