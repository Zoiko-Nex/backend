#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# product-catalogue-commercial — API smoke test
#
# Hits every HTTP endpoint once and prints a PASS/FAIL table. Exits non-zero if
# any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8082 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH MODEL (federation): this service verifies RS256 JWTs issued by
# identity-tenancy against its JWKS. The script mints an admin token from
# identity-tenancy POST /oauth/v1/token (no DB dependency), then calls this
# service with it. Start this service with:
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# The token's tenant_id (ten_1a2b3c4d-…) is normalized server-side to the bare
# UUID the seed rows use (1a2b3c4d-…).
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8082}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

# Seeded UUIDs (see seed/SEED.md).
SEED_PREPAID_PRODUCT='b0000001-0000-4000-8000-000000000001'
SEED_ENTERPRISE_PRODUCT='b0000003-0000-4000-8000-000000000003'
SEED_OFFER='0ffe0001-0000-4000-8000-000000000001'
SEED_PRICE_RULE='a0000001-0000-4000-8000-000000000001'

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; DIM=""; RST=""
fi

PASS=0; FAIL=0; RESULTS=()

check() {
  local name="$1" expect="$2" actual="$3" note="${4:-}"
  if [[ "$actual" =~ ^($expect)$ ]]; then
    PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$name|$actual|expected $expect|$note")
  else
    FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$name|$actual|expected $expect|$note")
  fi
}

req() {
  local method="$1" path="$2" data="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$data" ]; then
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── product-catalogue-commercial smoke test ───────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"
echo

# ── 0. Liveness ────────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/product-catalogue-commercial && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Public ──────────────────────────────────────────────────────────────────
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── 2. Token from identity-tenancy ──────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL.${RST}"
  echo "Start it:  cd services/identity-tenancy && go run ./cmd/server"
  exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
if [ -n "$ACCESS_TOKEN" ]; then
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired"
else
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN${RST}"
fi
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── 3. Auth guards ───────────────────────────────────────────────────────────────
check "GET /v1/products (no token => 401)" "401" "$(status "$(req GET '/v1/products')")"
check "POST /v1/products (no token => 401)" "401" "$(status "$(req POST '/v1/products' '{}')")"

# ── 4. Products ──────────────────────────────────────────────────────────────────
SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"
check "POST /v1/products (create)" "201" \
  "$(status "$(req POST '/v1/products' '{"product_name":"Smoke Plan '"$SFX"'","product_type":"PREPAID","charging_model":"ONLINE","charge_structure":"ONE_TIME","currency_code":"USD","tax_category":"TELECOM_DATA","country_code":"US","jurisdiction_code":"US-CA","catalog_version_id":"CATALOG-2026-Q2"}' "${AUTH[@]}")")"
check "POST /v1/products (missing fields => 400)" "400" \
  "$(status "$(req POST '/v1/products' '{"product_type":"PREPAID"}' "${AUTH[@]}")")"
check "GET /v1/products (list)" "200" "$(status "$(req GET '/v1/products' '' "${AUTH[@]}")")"
check "GET /v1/products/{id} (seeded)" "200" "$(status "$(req GET "/v1/products/$SEED_PREPAID_PRODUCT" '' "${AUTH[@]}")")"
check "GET /v1/products/{id} (404)" "404" "$(status "$(req GET '/v1/products/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
# Enterprise product is DRAFT → SUBMIT_FOR_REVIEW valid (200), re-run idempotent (422).
check "PATCH /v1/products/{id} (SUBMIT_FOR_REVIEW)" "200|422" \
  "$(status "$(req PATCH "/v1/products/$SEED_ENTERPRISE_PRODUCT" '{"action":"SUBMIT_FOR_REVIEW"}' "${AUTH[@]}")")"
check "PATCH /v1/products/{id} (bad action => 400)" "400" \
  "$(status "$(req PATCH "/v1/products/$SEED_PREPAID_PRODUCT" '{"action":"FLY"}' "${AUTH[@]}")")"

# ── 5. Offers ────────────────────────────────────────────────────────────────────
check "POST /v1/offers (create)" "201" \
  "$(status "$(req POST '/v1/offers' '{"product_id":"'"$SEED_PREPAID_PRODUCT"'","offer_name":"Smoke Offer '"$SFX"'","validity_days":14,"country_code":"US","catalog_version_id":"CATALOG-2026-Q2"}' "${AUTH[@]}")")"
check "GET /v1/offers/{id} (seeded)" "200" "$(status "$(req GET "/v1/offers/$SEED_OFFER" '' "${AUTH[@]}")")"
check "GET /v1/offers/{id} (404)" "404" "$(status "$(req GET '/v1/offers/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/products/{id}/offers (list)" "200" "$(status "$(req GET "/v1/products/$SEED_PREPAID_PRODUCT/offers" '' "${AUTH[@]}")")"
check "PATCH /v1/offers/{id} (ACTIVATE)" "200|422" \
  "$(status "$(req PATCH "/v1/offers/$SEED_OFFER" '{"action":"ACTIVATE"}' "${AUTH[@]}")")"

# ── 6. Price Rules (exact money) ─────────────────────────────────────────────────
check "POST /v1/price-rules (create)" "201" \
  "$(status "$(req POST '/v1/price-rules' '{"product_id":"'"$SEED_PREPAID_PRODUCT"'","amount_minor_units":1500,"currency_code":"USD","rounding_policy_id":"ROUND-HALF-UP-2DP","charge_structure":"ONE_TIME","billing_period":"ONE_TIME","catalog_version_id":"CATALOG-2026-Q2"}' "${AUTH[@]}")")"
check "POST /v1/price-rules (missing fields => 400)" "400" \
  "$(status "$(req POST '/v1/price-rules' '{"amount_minor_units":100}' "${AUTH[@]}")")"
check "GET /v1/price-rules/{id} (seeded)" "200" "$(status "$(req GET "/v1/price-rules/$SEED_PRICE_RULE" '' "${AUTH[@]}")")"
check "GET /v1/price-rules/{id} (404)" "404" "$(status "$(req GET '/v1/price-rules/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/products/{id}/price-rules (list)" "200" "$(status "$(req GET "/v1/products/$SEED_PREPAID_PRODUCT/price-rules" '' "${AUTH[@]}")")"
check "PATCH /v1/price-rules/{id} (update amount)" "200|422" \
  "$(status "$(req PATCH "/v1/price-rules/$SEED_PRICE_RULE" '{"amount_minor_units":2200,"currency_code":"USD","rounding_policy_id":"ROUND-HALF-UP-2DP"}' "${AUTH[@]}")")"

# ── 7. Negative: malformed JSON => 400 ───────────────────────────────────────────
check "POST /v1/products (bad json => 400)" "400" "$(status "$(req POST '/v1/products' '{not-json' "${AUTH[@]}")")"

# ── 8. Compression Verification ──────────────────────────────────────────────────
# Verify that GZIP is enabled and working for list endpoints
GZIP_CHECK=$(curl -s -I -H "Accept-Encoding: gzip" "${AUTH[@]}" "$BASE_URL/v1/products" | grep -i "Content-Encoding: gzip" || true)
if [ -n "$GZIP_CHECK" ]; then
  check "GZIP Compression (GET /v1/products)" "found" "found" "payload acceleration active"
else
  check "GZIP Compression (GET /v1/products)" "found" "MISSING" "compression layer failure"
fi

# ── Report ───────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-46s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..106})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-46s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else
  echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1
fi
