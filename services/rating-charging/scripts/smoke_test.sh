#!/usr/bin/env bash
# rating-charging — API smoke test
# Tests every endpoint. Exits non-zero if any check fails.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8085 ./scripts/smoke_test.sh
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8085}"
TENANT="10000000-0000-0000-0000-000000000001"

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; RST=""
fi

PASS=0; FAIL=0; RESULTS=()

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

req() {
  local method="$1" path="$2" data="${3:-}"; shift 3
  if [ -n "$data" ]; then
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" \
      -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}

echo "${YEL}▶ health${RST}"
OUT=$(req GET /health)
check "GET /health" "200" "${OUT##*$'\n'}"

echo "${YEL}▶ balance account${RST}"
BA_OUT=$(req POST /v1/balance-accounts \
  '{"brand_id":"20000000-0000-0000-0000-000000000001","subscriber_id":"30000000-0000-0000-0001-000000000001","account_id":"40000000-0000-0000-0001-000000000001","customer_id":"50000000-0000-0000-0000-000000000001","currency_code":"USD","initial_balance":50000}' \
  -H "X-Tenant-ID: $TENANT")
check "POST /v1/balance-accounts" "201" "${BA_OUT##*$'\n'}" "create balance account"

BA_BODY="${BA_OUT%$'\n'*}"
BA_ID=$(echo "$BA_BODY" | grep -o '"balance_account_id":"[^"]*"' | head -1 | sed 's/"balance_account_id":"//;s/"//')

echo "${YEL}▶ prepaid reserve${RST}"
IKEY="smoke-$(date +%s)"
RES_OUT=$(req POST /v1/prepaid/reserve \
  "{\"subscriber_id\":\"30000000-0000-0000-0001-000000000001\",\"idempotency_key\":\"$IKEY\",\"currency_code\":\"USD\",\"amount_minor_units\":1000}" \
  -H "X-Tenant-ID: $TENANT")
check "POST /v1/prepaid/reserve" "201|422" "${RES_OUT##*$'\n'}" "reserve prepaid"

RES_BODY="${RES_OUT%$'\n'*}"
RES_ID=$(echo "$RES_BODY" | grep -o '"reservation_id":"[^"]*"' | head -1 | sed 's/"reservation_id":"//;s/"//')

echo "${YEL}▶ postpaid rate${RST}"
RATE_OUT=$(req POST /v1/postpaid/rate \
  '{"normalised_usage_id":"60000000-0000-0000-0099-000000000001","subscriber_id":"30000000-0000-0000-0001-000000000001","account_id":"40000000-0000-0000-0001-000000000001","customer_id":"50000000-0000-0000-0000-000000000001","product_id":"70000000-0000-0000-0000-000000000001","catalog_version_id":"v1.0","amount_minor_units":2500,"currency_code":"USD","usage_type":"DATA","quantity":10485760,"quantity_unit":"BYTES","usage_occurred_at":"2026-06-19T00:00:00Z"}' \
  -H "X-Tenant-ID: $TENANT")
check "POST /v1/postpaid/rate" "201" "${RATE_OUT##*$'\n'}" "rate postpaid charge"

echo "${YEL}▶ auth checks${RST}"
NO_TENANT=$(req POST /v1/balance-accounts \
  '{"subscriber_id":"x","account_id":"y","customer_id":"z","currency_code":"USD","initial_balance":0}')
check "POST /v1/balance-accounts (no tenant header)" "400" "${NO_TENANT##*$'\n'}" "missing X-Tenant-ID"

echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
printf "%-6s %-52s %-6s %-16s %s\n" "STATUS" "TEST" "CODE" "EXPECTED" "NOTE"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
for r in "${RESULTS[@]}"; do
  IFS='|' read -r status name code expected note <<< "$r"
  printf "${status} %-52s %-6s %-16s %s${RST}\n" "$name" "$code" "$expected" "$note"
done
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "PASS: $PASS   FAIL: $FAIL"
[ "$FAIL" -eq 0 ]
