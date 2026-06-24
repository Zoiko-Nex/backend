#!/usr/bin/env bash
<<<<<<< HEAD
# Smoke test for custmr-lfc-kyc (port 8091)
set -euo pipefail

BASE="${1:-http://localhost:8091}"
TENANT="00000000-0000-0000-0000-000000000001"

PASS=0
FAIL=0

check() {
  local desc="$1" expected="$2" actual="$3"
  if [ "$actual" -eq "$expected" ] 2>/dev/null; then
    echo "  PASS [$actual] $desc"
    PASS=$((PASS+1))
  else
    echo "  FAIL [got $actual, want $expected] $desc"
    FAIL=$((FAIL+1))
  fi
}

echo "=== KYC Smoke Test ==="

# Health
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")
check "GET /health → 200" 200 "$STATUS"

# Dev Token
TOKEN_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"scopes\":[\"scope_kyc_read\",\"scope_kyc_write\"]}")
TOKEN_STATUS=$(echo "$TOKEN_RESP" | tail -n1)
check "POST /dev/token → 200" 200 "$TOKEN_STATUS"
TOKEN=$(echo "$TOKEN_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# Create Case
if [ -n "$TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/kyc/cases" \
    -H "Authorization: Bearer $TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"customer_id":"582d0529-d3bb-4a4e-ab7d-83c9730268d0"}')
  check "POST /v1/kyc/cases → 201" 201 "$STATUS"
fi

echo "Summary: $PASS Passed, $FAIL Failed"
[ "$FAIL" -gt 0 ] && exit 1 || exit 0
=======
# ─────────────────────────────────────────────────────────────────────────────
# custmr-lfc-kyc — API smoke test
#
# Hits EVERY HTTP endpoint exposed by the REST gateway once and prints a
# PASS/FAIL table. Exits non-zero if any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8091 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# Requirements: bash, curl. (No jq required — uses grep/sed for extraction.)
#
# AUTH MODEL (federation):
#   custmr-lfc-kyc does NOT mint its own tokens. It verifies RS256 JWTs issued
#   by identity-tenancy against that service's JWKS. So this script:
#     1. Mints an admin JWT from identity-tenancy POST /oauth/v1/token
#        (grant_type=authorization_code — no DB dependency, role_tenant_admin).
#     2. Sends it as the Bearer token to custmr-lfc-kyc.
#   For this to work, custmr-lfc-kyc MUST be started with:
#     IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
#   The token's tenant_id (ten_1a2b3c4d-…) is normalized server-side to the bare
#   UUID the seed rows use (1a2b3c4d-…).
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8091}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

# Seeded UUIDs (see seed/SEED.md). These match the identity-tenancy token's tenant.
TENANT_ID="${TENANT_ID:-1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d}"

SEED_APPROVED_CASE='ca000001-0000-4000-8000-000000000001'
SEED_RETAIL_CUSTOMER='cc000001-0000-4000-8000-000000000001'
SEED_VERIFIED_DOC='d0000001-0000-4000-8000-000000000001'
ZERO_UUID='00000000-0000-4000-8000-000000000000'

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
field()  { printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -n1 | sed 's/.*:"//;s/"$//'; }

echo "${DIM}── custmr-lfc-kyc smoke test ─────────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL  Tenant: $TENANT_ID${RST}"
echo

# ── 0. Liveness ───────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server is not reachable at $BASE_URL.${RST}"
  echo "Start it first:  cd services/custmr-lfc-kyc && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Docs / health (public) ──────────────────────────────────────────────────
check "GET /health"               "200" "$(status "$(req GET '/health')")"
check "GET /swagger"              "200" "$(status "$(req GET '/swagger')")"
check "GET /swagger/openapi.yaml" "200" "$(status "$(req GET '/swagger/openapi.yaml')")"

# ── 2. Mint an admin JWT from identity-tenancy (no DB; role_tenant_admin) ──────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy is not reachable at $IDENTITY_URL.${RST}"
  echo "custmr-lfc-kyc verifies tokens against its JWKS — start it first:"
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
check "GET /v1/kyc/cases/{id} (no token => 401)" "401" \
  "$(status "$(req GET "/v1/kyc/cases/$SEED_APPROVED_CASE")")"
check "POST /v1/kyc/cases (no token => 401)"     "401" \
  "$(status "$(req POST '/v1/kyc/cases' '{}')")"

# ── 4. KYC case lifecycle (create a fresh case so transitions are deterministic)
TEST_CUSTOMER='cc0000aa-0000-4000-8000-0000000000aa'
CREATE_RAW="$(req POST '/v1/kyc/cases' '{"customer_id":"'"$TEST_CUSTOMER"'","verification_level":"BASIC"}' "${AUTH[@]}")"
check "POST /v1/kyc/cases (create)" "201" "$(status "$CREATE_RAW")"
NEW_CASE="$(field "$(body "$CREATE_RAW")" case_id)"
[ -n "$NEW_CASE" ] || NEW_CASE="$SEED_APPROVED_CASE"

check "GET /v1/kyc/cases (list)"          "200" "$(status "$(req GET '/v1/kyc/cases?limit=10' '' "${AUTH[@]}")")"
check "GET /v1/kyc/cases/{id} (seeded)"   "200" "$(status "$(req GET "/v1/kyc/cases/$SEED_APPROVED_CASE" '' "${AUTH[@]}")")"
check "GET /v1/kyc/cases/{id} (404)"      "404" "$(status "$(req GET "/v1/kyc/cases/$ZERO_UUID" '' "${AUTH[@]}")")"
check "GET /v1/kyc/customers/{id}/case"   "200" "$(status "$(req GET "/v1/kyc/customers/$SEED_RETAIL_CUSTOMER/case" '' "${AUTH[@]}")")"
check "PATCH /v1/kyc/cases/{id} (SUBMIT)" "200" \
  "$(status "$(req PATCH "/v1/kyc/cases/$NEW_CASE" '{"action":"SUBMIT","provider_ref":"JUMIO-SMOKE","provider_name":"Jumio"}' "${AUTH[@]}")")"
check "PATCH /v1/kyc/cases/{id} (START_REVIEW)" "200" \
  "$(status "$(req PATCH "/v1/kyc/cases/$NEW_CASE" '{"action":"START_REVIEW"}' "${AUTH[@]}")")"
check "PATCH /v1/kyc/cases/{id} (APPROVE)" "200" \
  "$(status "$(req PATCH "/v1/kyc/cases/$NEW_CASE" '{"action":"APPROVE","reviewed_by":"agent_smoke","risk_score":15,"risk_level":"LOW"}' "${AUTH[@]}")")"
check "PATCH /v1/kyc/cases/{id} (bad action => 400)" "400" \
  "$(status "$(req PATCH "/v1/kyc/cases/$NEW_CASE" '{"action":"FLY"}' "${AUTH[@]}")")"
check "PATCH /v1/kyc/cases/{id} (illegal transition => 422)" "422" \
  "$(status "$(req PATCH "/v1/kyc/cases/$NEW_CASE" '{"action":"SUBMIT"}' "${AUTH[@]}")")"

# ── 5. Documents ───────────────────────────────────────────────────────────────
DOC_RAW="$(req POST '/v1/kyc/documents' '{"case_id":"'"$NEW_CASE"'","customer_id":"'"$TEST_CUSTOMER"'","document_type":"PASSPORT","storage_ref":"s3://kyc-docs/smoke/passport.jpg","mime_type":"image/jpeg","file_size_bytes":12345}' "${AUTH[@]}")"
check "POST /v1/kyc/documents (upload)" "201" "$(status "$DOC_RAW")"
NEW_DOC="$(field "$(body "$DOC_RAW")" document_id)"
[ -n "$NEW_DOC" ] || NEW_DOC="$SEED_VERIFIED_DOC"

check "POST /v1/kyc/documents (bad type => 422)" "422" \
  "$(status "$(req POST '/v1/kyc/documents' '{"case_id":"'"$NEW_CASE"'","customer_id":"'"$TEST_CUSTOMER"'","document_type":"NONSENSE","storage_ref":"s3://x"}' "${AUTH[@]}")")"
check "GET /v1/kyc/documents/{id} (seeded)" "200" "$(status "$(req GET "/v1/kyc/documents/$SEED_VERIFIED_DOC" '' "${AUTH[@]}")")"
check "GET /v1/kyc/documents/{id} (404)"    "404" "$(status "$(req GET "/v1/kyc/documents/$ZERO_UUID" '' "${AUTH[@]}")")"
check "PATCH /v1/kyc/documents/{id} (VERIFY)" "200" \
  "$(status "$(req PATCH "/v1/kyc/documents/$NEW_DOC" '{"action":"VERIFY"}' "${AUTH[@]}")")"
check "PATCH /v1/kyc/documents/{id} (bad action => 400)" "400" \
  "$(status "$(req PATCH "/v1/kyc/documents/$NEW_DOC" '{"action":"SHRED"}' "${AUTH[@]}")")"
check "GET /v1/kyc/cases/{case_id}/documents" "200" \
  "$(status "$(req GET "/v1/kyc/cases/$NEW_CASE/documents" '' "${AUTH[@]}")")"

# ── 6. Lifecycle ───────────────────────────────────────────────────────────────
check "GET /v1/kyc/customers/{id}/lifecycle" "200" \
  "$(status "$(req GET "/v1/kyc/customers/$SEED_RETAIL_CUSTOMER/lifecycle?limit=10" '' "${AUTH[@]}")")"

# ── 7. Negative: malformed JSON => 400 ─────────────────────────────────────────
check "POST /v1/kyc/cases (bad json => 400)" "400" \
  "$(status "$(req POST '/v1/kyc/cases' '{not-json' "${AUTH[@]}")")"

# ── Report ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-48s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..108})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-48s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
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
>>>>>>> origin/main
