#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# customer-account — API smoke test
#
# Hits EVERY HTTP endpoint exposed by the REST gateway once and prints a
# PASS/FAIL table. Exits non-zero if any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8081 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# Requirements: bash, curl. (No jq required — uses grep/sed for token extraction.)
#
# AUTH MODEL (federation):
#   customer-account does NOT mint its own tokens. It verifies RS256 JWTs issued
#   by identity-tenancy against that service's JWKS. So this script:
#     1. Mints an admin JWT from identity-tenancy POST /oauth/v1/token
#        (grant_type=authorization_code — no DB dependency, role_tenant_admin).
#     2. Sends it as the Bearer token to customer-account.
#   For this to work, customer-account MUST be started with:
#     IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
#   The token's tenant_id (ten_1a2b3c4d-…) is normalized server-side to the bare
#   UUID the seed rows use (1a2b3c4d-…).
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8081}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

# Seeded UUIDs (see seed/SEED.md). These match the identity-tenancy token's tenant.
TENANT_ID="${TENANT_ID:-1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d}"
BRAND_ID="${BRAND_ID:-9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c}"

SEED_PARTY_ID='aa000001-0000-4000-8000-000000000001'
SEED_PII_TOKEN='f1110001-0000-4000-8000-000000000001'
SEED_RETAIL_CUSTOMER='cc000001-0000-4000-8000-000000000001'
SEED_ENTERPRISE_CUSTOMER='cc000002-0000-4000-8000-000000000002'
SEED_RETAIL_ACCOUNT='ac000001-0000-4000-8000-000000000001'

# ── colors (disabled if not a TTY) ───────────────────────────────────────────
if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; DIM=""; RST=""
fi

PASS=0
FAIL=0
RESULTS=()

# check <name> <expected-status-regex> <actual-status> [note]
check() {
  local name="$1" expect="$2" actual="$3" note="${4:-}"
  if [[ "$actual" =~ ^($expect)$ ]]; then
    PASS=$((PASS+1))
    RESULTS+=("${GREEN}PASS${RST}|$name|$actual|expected $expect|$note")
  else
    FAIL=$((FAIL+1))
    RESULTS+=("${RED}FAIL${RST}|$name|$actual|expected $expect|$note")
  fi
}

# req METHOD PATH [data] [extra curl args...]
# Prints the HTTP status code on the FIRST line, then the response body.
req() {
  local method="$1" path="$2" data="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$data" ]; then
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" \
      -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}

status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── customer-account smoke test ───────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL  Tenant: $TENANT_ID${RST}"
echo

# ── 0. Liveness ───────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server is not reachable at $BASE_URL.${RST}"
  echo "Start it first:  cd services/customer-account && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Docs / health (public) ──────────────────────────────────────────────────
check "GET /health"               "200" "$(status "$(req GET '/health')")"
check "GET /swagger"              "200" "$(status "$(req GET '/swagger')")"
check "GET /swagger/openapi.yaml" "200" "$(status "$(req GET '/swagger/openapi.yaml')")"

# ── 2. Mint an admin JWT from identity-tenancy (no DB; role_tenant_admin) ──────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy is not reachable at $IDENTITY_URL.${RST}"
  echo "customer-account verifies tokens against its JWKS — start it first:"
  echo "  cd services/identity-tenancy && go run ./cmd/server"
  exit 2
fi

TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
if [ -n "$ACCESS_TOKEN" ]; then
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired"
else
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN — protected tests will fail${RST}"
fi

AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── 3. Auth guards: protected routes must reject a missing token ───────────────
check "GET /v1/customers/{id} (no token => 401)" "401" \
  "$(status "$(req GET "/v1/customers/$SEED_RETAIL_CUSTOMER")")"
check "POST /v1/parties (no token => 401)"       "401" \
  "$(status "$(req POST '/v1/parties' '{}')")"

# ── 4. Party APIs ──────────────────────────────────────────────────────────────
check "POST /v1/parties (create)"        "201" \
  "$(status "$(req POST '/v1/parties' '{"party_type":"INDIVIDUAL","pii_token":"f2220099-0000-4000-8000-000000000099","data_residency_region":"us-east-1","jurisdiction_code":"US-CA"}' "${AUTH[@]}")")"
check "POST /v1/parties (missing pii_token => 400)" "400" \
  "$(status "$(req POST '/v1/parties' '{"party_type":"INDIVIDUAL"}' "${AUTH[@]}")")"
check "GET /v1/parties/{id} (seeded)"    "200" \
  "$(status "$(req GET "/v1/parties/$SEED_PARTY_ID" '' "${AUTH[@]}")")"
check "GET /v1/parties/{id} (404)"       "404" \
  "$(status "$(req GET '/v1/parties/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "PATCH /v1/parties/{id} (rotate pii_token)" "200" \
  "$(status "$(req PATCH "/v1/parties/$SEED_PARTY_ID" '{"pii_token":"f1110001-0000-4000-8000-000000000001"}' "${AUTH[@]}")")"

# ── 5. Customer APIs ───────────────────────────────────────────────────────────
check "GET /v1/customers/{id} (seeded retail)" "200" \
  "$(status "$(req GET "/v1/customers/$SEED_RETAIL_CUSTOMER" '' "${AUTH[@]}")")"
check "GET /v1/customers/{id} (404)"           "404" \
  "$(status "$(req GET '/v1/customers/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/customers/{id}/accounts (list)" "200" \
  "$(status "$(req GET "/v1/customers/$SEED_ENTERPRISE_CUSTOMER/accounts" '' "${AUTH[@]}")")"
# Lifecycle action on the DRAFT enterprise customer: SUBMIT_KYC is valid from DRAFT.
check "PATCH /v1/customers/{id} (SUBMIT_KYC)"  "200|422" \
  "$(status "$(req PATCH "/v1/customers/$SEED_ENTERPRISE_CUSTOMER" '{"action":"SUBMIT_KYC"}' "${AUTH[@]}")")"
check "PATCH /v1/customers/{id} (bad action => 400)" "400" \
  "$(status "$(req PATCH "/v1/customers/$SEED_RETAIL_CUSTOMER" '{"action":"FLY"}' "${AUTH[@]}")")"

# ── 6. Account APIs ────────────────────────────────────────────────────────────
SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"
check "POST /v1/accounts (create)"       "201" \
  "$(status "$(req POST '/v1/accounts' '{"customer_id":"'"$SEED_RETAIL_CUSTOMER"'","account_number":"ACC-SMOKE-'"$SFX"'","account_type":"RETAIL","currency_code":"USD","credit_limit_minor_units":25000,"credit_limit_currency_code":"USD"}' "${AUTH[@]}")")"
check "GET /v1/accounts/{id} (seeded)"   "200" \
  "$(status "$(req GET "/v1/accounts/$SEED_RETAIL_ACCOUNT" '' "${AUTH[@]}")")"
check "GET /v1/accounts/{id} (404)"      "404" \
  "$(status "$(req GET '/v1/accounts/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "PATCH /v1/accounts/{id} (SUSPEND)" "200|422" \
  "$(status "$(req PATCH "/v1/accounts/$SEED_RETAIL_ACCOUNT" '{"action":"SUSPEND","reason":"smoke test"}' "${AUTH[@]}")")"
check "PATCH /v1/accounts/{id} (ACTIVATE back)" "200|422" \
  "$(status "$(req PATCH "/v1/accounts/$SEED_RETAIL_ACCOUNT" '{"action":"ACTIVATE"}' "${AUTH[@]}")")"
check "PATCH /v1/accounts/{id} (bad action => 400)" "400" \
  "$(status "$(req PATCH "/v1/accounts/$SEED_RETAIL_ACCOUNT" '{"action":"TELEPORT"}' "${AUTH[@]}")")"

# ── 7. Negative: malformed JSON => 400 ─────────────────────────────────────────
check "POST /v1/parties (bad json => 400)" "400" \
  "$(status "$(req POST '/v1/parties' '{not-json' "${AUTH[@]}")")"

# ── Report ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-44s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..104})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-44s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done

echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"
  exit 0
else
  echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"
  exit 1
fi
