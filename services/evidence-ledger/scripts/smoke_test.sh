#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# evidence-ledger — API smoke test
#
# Tests every endpoint and validates the cryptographic chain integrity.
# Exits non-zero if any check fails.
#
# Usage:
#   ./scripts/smoke_test.sh                   # http://localhost:8093
#   BASE_URL=http://localhost:8093 ./scripts/smoke_test.sh
#
# Requirements: bash, curl.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8093}"

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; DIM=""; RST=""
fi

PASS=0; FAIL=0
RESULTS=()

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
req() {
  local method="$1" path="$2" data="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$data" ]; then
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" \
      -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}

# ── 0. Health ─────────────────────────────────────────────────────────────────
echo "${YEL}▶ health check (unauthenticated)${RST}"
HEALTH_OUT=$(req GET /health)
check "GET /health" "200" "${HEALTH_OUT##*$'\n'}"

# ── 1. Dev token ──────────────────────────────────────────────────────────────
echo "${YEL}▶ obtain dev JWT${RST}"
TOKEN_OUT=$(req GET /v1/dev/token)
TOKEN_STATUS="${TOKEN_OUT##*$'\n'}"
TOKEN_BODY="${TOKEN_OUT%$'\n'*}"
check "GET /v1/dev/token" "200" "$TOKEN_STATUS"

TOKEN=$(echo "$TOKEN_BODY" | grep -o '"token":"[^"]*"' | head -1 | sed 's/"token":"//;s/"//')
if [ -z "$TOKEN" ]; then
  echo "${RED}ERROR: could not extract JWT — is the service running?${RST}"
  exit 1
fi
echo "${DIM}token: ${TOKEN:0:40}…${RST}"
AUTH=(-H "Authorization: Bearer $TOKEN")

# ── 2. Append evidence records ────────────────────────────────────────────────
echo ""
echo "${YEL}▶ appending 3 evidence records to build chain${RST}"

APP1_OUT=$(req POST /v1/evidence \
  '{"aggregate_type":"Invoice","aggregate_id":"20000000-0000-0000-0001-000000000099","producer_service":"billing-invoice","jurisdiction_code":"GBR","data_residency_region":"eu-west-2","policy_version_id":"policy/v1","payload":{"invoice_id":"INV-SMOKE-001","amount":5000,"currency":"GBP"}}' \
  "${AUTH[@]}")
APP1_STATUS="${APP1_OUT##*$'\n'}"
APP1_BODY="${APP1_OUT%$'\n'*}"
check "POST /v1/evidence [seq 1 or N]" "201" "$APP1_STATUS" "first smoke record"

EV1_ID=$(echo "$APP1_BODY" | grep -o '"EvidenceID":"[^"]*"' | head -1 | sed 's/"EvidenceID":"//;s/"//')
EV1_SEQ=$(echo "$APP1_BODY" | grep -o '"ChainSequence":[0-9]*' | head -1 | sed 's/"ChainSequence"://')
echo "${DIM}evidence_id: $EV1_ID  seq: $EV1_SEQ${RST}"

APP2_OUT=$(req POST /v1/evidence \
  '{"aggregate_type":"Payment","aggregate_id":"20000000-0000-0000-0002-000000000099","producer_service":"payment-processing","jurisdiction_code":"GBR","data_residency_region":"eu-west-2","payload":{"payment_id":"PAY-SMOKE-001","amount":5000,"currency":"GBP"}}' \
  "${AUTH[@]}")
check "POST /v1/evidence [seq N+1]" "201" "${APP2_OUT##*$'\n'}" "second smoke record"
EV2_ID=$(echo "${APP2_OUT%$'\n'*}" | grep -o '"EvidenceID":"[^"]*"' | head -1 | sed 's/"EvidenceID":"//;s/"//')

APP3_OUT=$(req POST /v1/evidence \
  '{"aggregate_type":"RatedCharge","aggregate_id":"20000000-0000-0000-0003-000000000099","producer_service":"billing-rating","jurisdiction_code":"ZAF","data_residency_region":"af-south-1","payload":{"charge_id":"CHG-SMOKE-001","units":10}}' \
  "${AUTH[@]}")
check "POST /v1/evidence [seq N+2]" "201" "${APP3_OUT##*$'\n'}" "third smoke record"
EV3_ID=$(echo "${APP3_OUT%$'\n'*}" | grep -o '"EvidenceID":"[^"]*"' | head -1 | sed 's/"EvidenceID":"//;s/"//')
EV3_SEQ=$(echo "${APP3_OUT%$'\n'*}" | grep -o '"ChainSequence":[0-9]*' | head -1 | sed 's/"ChainSequence"://')

# ── 3. Get by ID ──────────────────────────────────────────────────────────────
echo ""
echo "${YEL}▶ retrieve evidence records${RST}"
if [ -n "$EV1_ID" ]; then
  GET_OUT=$(req GET "/v1/evidence/$EV1_ID" "" "${AUTH[@]}")
  check "GET /v1/evidence/:id" "200" "${GET_OUT##*$'\n'}" "retrieve by id"
fi

GET_404=$(req GET "/v1/evidence/00000000-0000-0000-0000-000000000000" "" "${AUTH[@]}")
check "GET /v1/evidence/:id (missing)" "404" "${GET_404##*$'\n'}" "not found"

# ── 4. Get by aggregate ───────────────────────────────────────────────────────
AGG_OUT=$(req GET "/v1/evidence?aggregate_type=Invoice&aggregate_id=20000000-0000-0000-0001-000000000099" "" "${AUTH[@]}")
check "GET /v1/evidence?aggregate_type&aggregate_id" "200" "${AGG_OUT##*$'\n'}" "aggregate query"

AGG_MISSING=$(req GET "/v1/evidence?aggregate_type=Invoice" "" "${AUTH[@]}")
check "GET /v1/evidence (missing aggregate_id)" "400" "${AGG_MISSING##*$'\n'}" "validation"

# ── 5. Single record verification ─────────────────────────────────────────────
echo ""
echo "${YEL}▶ cryptographic verification${RST}"
if [ -n "$EV1_ID" ]; then
  VERIFY_OUT=$(req GET "/v1/evidence/$EV1_ID/verify" "" "${AUTH[@]}")
  VERIFY_STATUS="${VERIFY_OUT##*$'\n'}"
  VERIFY_BODY="${VERIFY_OUT%$'\n'*}"
  check "GET /v1/evidence/:id/verify" "200" "$VERIFY_STATUS" "single record verify"

  # Must be Valid=true
  VALID=$(echo "$VERIFY_BODY" | grep -o '"Valid":true')
  if [ -n "$VALID" ]; then
    PASS=$((PASS+1))
    RESULTS+=("${GREEN}PASS${RST}|verify result Valid=true|true|expected true|cryptographic integrity")
  else
    FAIL=$((FAIL+1))
    RESULTS+=("${RED}FAIL${RST}|verify result Valid=true|false|expected true|cryptographic integrity: $VERIFY_BODY")
  fi
fi

# ── 6. Chain range verification ───────────────────────────────────────────────
if [ -n "$EV1_SEQ" ] && [ -n "$EV3_SEQ" ]; then
  RANGE_OUT=$(req GET "/v1/evidence/verify-range?from=$EV1_SEQ&to=$EV3_SEQ" "" "${AUTH[@]}")
  RANGE_STATUS="${RANGE_OUT##*$'\n'}"
  RANGE_BODY="${RANGE_OUT%$'\n'*}"
  check "GET /v1/evidence/verify-range?from=$EV1_SEQ&to=$EV3_SEQ" "200" "$RANGE_STATUS" "chain range"

  RANGE_VALID=$(echo "$RANGE_BODY" | grep -o '"Valid":true')
  if [ -n "$RANGE_VALID" ]; then
    PASS=$((PASS+1))
    RESULTS+=("${GREEN}PASS${RST}|verify-range Valid=true|true|expected true|chain integrity seq ${EV1_SEQ}-${EV3_SEQ}")
  else
    FAIL=$((FAIL+1))
    RESULTS+=("${RED}FAIL${RST}|verify-range Valid=true|false|expected true|$RANGE_BODY")
  fi
fi

# Invalid range
RANGE_ERR=$(req GET "/v1/evidence/verify-range?from=abc&to=5" "" "${AUTH[@]}")
check "GET /v1/evidence/verify-range (invalid from)" "400" "${RANGE_ERR##*$'\n'}" "validation"

# ── 6b. Verify non-existent record returns 404 (not 500) ─────────────────────
VERIFY_404=$(req GET "/v1/evidence/00000000-0000-0000-0000-000000000000/verify" "" "${AUTH[@]}")
check "GET /v1/evidence/:id/verify (missing)" "404" "${VERIFY_404##*$'\n'}" "verify not-found → 404"

# ── 6c. GetByAggregate response contains 'items' key ─────────────────────────
AGG_ITEMS=$(req GET "/v1/evidence?aggregate_type=Invoice&aggregate_id=20000000-0000-0000-0001-000000000099" "" "${AUTH[@]}")
AGG_BODY="${AGG_ITEMS%$'\n'*}"
ITEMS_KEY=$(echo "$AGG_BODY" | grep -o '"items"')
if [ -n "$ITEMS_KEY" ]; then
  PASS=$((PASS+1))
  RESULTS+=("${GREEN}PASS${RST}|GetByAggregate response has 'items' key|true|expected true|API contract")
else
  FAIL=$((FAIL+1))
  RESULTS+=("${RED}FAIL${RST}|GetByAggregate response has 'items' key|false|expected true|response: $AGG_BODY")
fi

# ── 7. Auth checks ────────────────────────────────────────────────────────────
echo ""
echo "${YEL}▶ auth enforcement${RST}"
NO_AUTH=$(req POST /v1/evidence \
  '{"aggregate_type":"Invoice","aggregate_id":"00000000-0000-0000-0000-000000000001","producer_service":"test","payload":{}}')
check "POST /v1/evidence (no auth)" "401" "${NO_AUTH##*$'\n'}" "missing Bearer"

BAD_TOKEN=$(req GET /v1/evidence/00000000-0000-0000-0000-000000000001 "" \
  -H "Authorization: Bearer bad.token.value")
check "GET /v1/evidence/:id (bad token)" "401" "${BAD_TOKEN##*$'\n'}" "invalid JWT"

# ── 8. Validation checks ──────────────────────────────────────────────────────
echo ""
echo "${YEL}▶ input validation${RST}"
MISSING_TYPE=$(req POST /v1/evidence \
  '{"aggregate_id":"00000000-0000-0000-0000-000000000001","producer_service":"test","payload":{"k":"v"}}' \
  "${AUTH[@]}")
check "POST /v1/evidence (missing aggregate_type)" "400" "${MISSING_TYPE##*$'\n'}" "domain validation"

MISSING_PAYLOAD=$(req POST /v1/evidence \
  '{"aggregate_type":"Invoice","aggregate_id":"00000000-0000-0000-0000-000000000001","producer_service":"test"}' \
  "${AUTH[@]}")
check "POST /v1/evidence (missing payload)" "400" "${MISSING_PAYLOAD##*$'\n'}" "domain validation"

# ── results table ─────────────────────────────────────────────────────────────
echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
printf "%-6s %-55s %-6s %-16s %s\n" "STATUS" "TEST" "CODE" "EXPECTED" "NOTE"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
for r in "${RESULTS[@]}"; do
  IFS='|' read -r status name code expected note <<< "$r"
  printf "${status} %-55s %-6s %-16s %s${RST}\n" "$name" "$code" "$expected" "$note"
done
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "PASS: $PASS   FAIL: $FAIL"
echo ""

[ "$FAIL" -eq 0 ]
