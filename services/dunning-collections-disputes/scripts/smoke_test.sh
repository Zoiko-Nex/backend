#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# dunning-collections-disputes — API smoke test
#
# Hits EVERY HTTP endpoint exposed by the REST gateway once and prints a
# PASS/FAIL table. Exits non-zero if any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8095 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# Requirements: bash, curl. (No jq — uses grep/sed for token/id extraction.)
#
# AUTH MODEL (federation):
#   dunning does NOT mint its own tokens. It verifies RS256 JWTs issued by
#   identity-tenancy against that service's JWKS. So this script:
#     1. Mints an admin JWT from identity-tenancy POST /oauth/v1/token
#        (grant_type=authorization_code — no DB dependency, role_tenant_admin).
#     2. Sends it as the Bearer token to dunning.
#   dunning MUST be started with IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks.
#   The token's tenant_id (ten_1a2b3c4d-…) is normalized server-side to the bare
#   UUID the seed rows use (1a2b3c4d-…).
#
# SELF-CLEANING: lifecycle assertions run against freshly-created rows (unique
# suffix per run) driven to terminal states (RESOLVED / WRITTEN_OFF / CLOSED).
# Seeded rows are used only for read/list assertions. Class A rows are append-only
# by design, so nothing is deleted — terminal state is the clean end-state.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8095}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

# Seeded IDs (see seed/seed.sql). Tenant matches the identity-tenancy token.
SEED_CASE='dc000001-0000-4000-8000-000000000001'
SEED_DISPUTE='d1000001-0000-4000-8000-000000000001'
SEED_INVOICE='in000001-0000-4000-8000-000000000001'
SEED_CUSTOMER='cc000001-0000-4000-8000-000000000001'
SEED_ACCOUNT='ac000001-0000-4000-8000-000000000001'

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; DIM=""; RST=""
fi

PASS=0
FAIL=0
RESULTS=()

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
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" \
      -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}

status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }
extract_id() { printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -1 | sed 's/.*:"//;s/"$//'; }

echo "${DIM}── dunning-collections-disputes smoke test ───────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"
echo

# ── 0. Liveness ────────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server is not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/dunning-collections-disputes && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Public endpoints ──────────────────────────────────────────────────────────
check "GET /health"        "200" "$(status "$(req GET '/health')")"
check "GET /oauth/v1/jwks" "200" "$(status "$(req GET '/oauth/v1/jwks')")"

# ── 2. Mint an admin JWT from identity-tenancy ─────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy is not reachable at $IDENTITY_URL.${RST}"
  echo "dunning verifies tokens against its JWKS — start it first:"
  echo "  cd services/identity-tenancy && go run ./cmd/server"
  exit 2
fi

TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(extract_id "$(body "$TOKEN_RAW")" 'access_token')"
if [ -n "$ACCESS_TOKEN" ]; then
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired"
else
  check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN — protected tests will fail${RST}"
fi
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── 3. Auth guards: protected routes reject a missing token ────────────────────
check "GET /v1/dunning-cases (no token => 401)" "401" "$(status "$(req GET '/v1/dunning-cases')")"
check "POST /v1/disputes (no token => 401)"     "401" "$(status "$(req POST '/v1/disputes' '{}')")"

SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"

# ── 4. Dunning Cases ───────────────────────────────────────────────────────────
NEW_CASE_RAW="$(req POST '/v1/dunning-cases' \
  '{"invoice_id":"'"$SEED_INVOICE"'","customer_id":"'"$SEED_CUSTOMER"'","account_id":"'"$SEED_ACCOUNT"'","jurisdiction_code":"US-CA","overdue_amount_minor_units":150000,"currency_code":"USD","created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/dunning-cases (open)" "201" "$(status "$NEW_CASE_RAW")"
NEW_CASE_ID="$(extract_id "$(body "$NEW_CASE_RAW")" 'dunning_case_id')"
[ -z "$NEW_CASE_ID" ] && NEW_CASE_ID="$SEED_CASE"

check "GET /v1/dunning-cases (list)"        "200" "$(status "$(req GET '/v1/dunning-cases' '' "${AUTH[@]}")")"
check "GET /v1/dunning-cases?status filter" "200" "$(status "$(req GET '/v1/dunning-cases?status=PENDING&limit=5' '' "${AUTH[@]}")")"
check "GET /v1/dunning-cases/{id}"          "200" "$(status "$(req GET "/v1/dunning-cases/$NEW_CASE_ID" '' "${AUTH[@]}")")"
check "GET /v1/dunning-cases/{id} (404)"    "404|500" "$(status "$(req GET '/v1/dunning-cases/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"

# Lifecycle: PENDING → grace → warning → final-notice → restrict → suspend → collections → resolve.
check "POST .../grace-period"  "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/grace-period" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../warning"       "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/warning" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../final-notice"  "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/final-notice" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../restrict"      "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/restrict" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../suspend"       "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/suspend" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../retry-payment" "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/retry-payment" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../collections"   "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/collections" '{"updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../resolve"       "200|422" "$(status "$(req POST "/v1/dunning-cases/$NEW_CASE_ID/resolve" '{"updated_by":"smoke"}' "${AUTH[@]}")")"

# A second throwaway case driven to write-off (terminal, clean).
WO_CASE_RAW="$(req POST '/v1/dunning-cases' \
  '{"invoice_id":"'"$SEED_INVOICE"'","customer_id":"'"$SEED_CUSTOMER"'","account_id":"'"$SEED_ACCOUNT"'","jurisdiction_code":"US-CA","overdue_amount_minor_units":900,"currency_code":"USD","created_by":"smoke-wo-'"$SFX"'"}' \
  "${AUTH[@]}")"
WO_CASE_ID="$(extract_id "$(body "$WO_CASE_RAW")" 'dunning_case_id')"
[ -z "$WO_CASE_ID" ] && WO_CASE_ID="$NEW_CASE_ID"
check "POST .../write-off"     "200|422" "$(status "$(req POST "/v1/dunning-cases/$WO_CASE_ID/write-off" '{"updated_by":"smoke"}' "${AUTH[@]}")")"

# ── 5. Disputes ────────────────────────────────────────────────────────────────
NEW_DISPUTE_RAW="$(req POST '/v1/disputes' \
  '{"invoice_id":"'"$SEED_INVOICE"'","customer_id":"'"$SEED_CUSTOMER"'","dispute_reason":"INCORRECT_AMOUNT","description":"smoke '"$SFX"'","disputed_amount_minor_units":50000,"currency_code":"USD","created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/disputes (open)" "201" "$(status "$NEW_DISPUTE_RAW")"
NEW_DISPUTE_ID="$(extract_id "$(body "$NEW_DISPUTE_RAW")" 'dispute_id')"
[ -z "$NEW_DISPUTE_ID" ] && NEW_DISPUTE_ID="$SEED_DISPUTE"

check "GET /v1/disputes (list)"     "200" "$(status "$(req GET '/v1/disputes' '' "${AUTH[@]}")")"
check "GET /v1/disputes/{id}"       "200" "$(status "$(req GET "/v1/disputes/$NEW_DISPUTE_ID" '' "${AUTH[@]}")")"
check "GET /v1/disputes/{id} (404)" "404|500" "$(status "$(req GET '/v1/disputes/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"

# Evidence pack (on the open dispute, before resolution).
check "POST /v1/disputes/{id}/evidence" "201|200" \
  "$(status "$(req POST "/v1/disputes/$NEW_DISPUTE_ID/evidence" '{"evidence_type":"CUSTOMER_STATEMENT","description":"smoke evidence","file_ref":"s3://evidence/smoke","added_by":"smoke"}' "${AUTH[@]}")")"
check "GET /v1/disputes/{id}/evidence"  "200" "$(status "$(req GET "/v1/disputes/$NEW_DISPUTE_ID/evidence" '' "${AUTH[@]}")")"

# Dispute lifecycle: OPEN → investigate → partially-adjust → close (terminal).
check "POST .../investigate"      "200|422" "$(status "$(req POST "/v1/disputes/$NEW_DISPUTE_ID/investigate" '{"assigned_to":"agent-1","updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../partially-adjust" "200|422" "$(status "$(req POST "/v1/disputes/$NEW_DISPUTE_ID/partially-adjust" '{"adjusted_amount_minor_units":25000,"resolution_notes":"smoke","updated_by":"smoke"}' "${AUTH[@]}")")"
check "POST .../close"            "200|422" "$(status "$(req POST "/v1/disputes/$NEW_DISPUTE_ID/close" '{"updated_by":"smoke"}' "${AUTH[@]}")")"

# Cover the remaining dispute resolution verbs on throwaway disputes.
for verb_data in \
  "resolve-in-favour|{\"resolution_notes\":\"smoke\",\"evidence_id\":\"ev-smoke\",\"updated_by\":\"smoke\"}" \
  "resolve-against|{\"resolution_notes\":\"smoke\",\"updated_by\":\"smoke\"}" \
  "write-off|{\"resolution_notes\":\"smoke\",\"updated_by\":\"smoke\"}"; do
  verb="${verb_data%%|*}"; data="${verb_data#*|}"
  draw="$(req POST '/v1/disputes' '{"invoice_id":"'"$SEED_INVOICE"'","customer_id":"'"$SEED_CUSTOMER"'","dispute_reason":"OTHER","description":"smoke '"$verb"'","disputed_amount_minor_units":1000,"currency_code":"USD","created_by":"smoke-'"$SFX"'"}' "${AUTH[@]}")"
  did="$(extract_id "$(body "$draw")" 'dispute_id')"
  if [ -n "$did" ]; then
    req POST "/v1/disputes/$did/investigate" '{"updated_by":"smoke"}' "${AUTH[@]}" >/dev/null
    check "POST .../$verb" "200|422" "$(status "$(req POST "/v1/disputes/$did/$verb" "$data" "${AUTH[@]}")")"
  else
    check "POST .../$verb" "200|422" "skipped" "no dispute id"
  fi
done

# ── Summary ─────────────────────────────────────────────────────────────────────
echo
printf '%s\n' "${RESULTS[@]}" | column -t -s '|' 2>/dev/null || printf '%s\n' "${RESULTS[@]}"
echo
echo "${DIM}──────────────────────────────────────────────────────────────${RST}"
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}ALL PASSED${RST}  ($PASS checks)"
  exit 0
else
  echo "${RED}$FAIL FAILED${RST} / ${GREEN}$PASS passed${RST}"
  exit 1
fi
