#!/usr/bin/env bash
# Smoke test for rating-charging (port 8085)
set -euo pipefail

BASE="${1:-http://localhost:8085}"
TENANT="00000000-0000-0000-0000-000000000001"
BRAND="00000000-0000-0000-0000-000000000001"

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

echo "=== Rating-Charging Smoke Test ==="

# Health
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")
check "GET /health → 200" 200 "$STATUS"

# Dev Token
TOKEN_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_rating_ocs\"]}")
TOKEN_STATUS=$(echo "$TOKEN_RESP" | tail -n1)
check "POST /dev/token → 200" 200 "$TOKEN_STATUS"
TOKEN=$(echo "$TOKEN_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# Create Balance Account (admin)
if [ -n "$TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/balance-accounts" \
    -H "Authorization: Bearer $TOKEN" \
    -H "Content-Type: application/json" \
    -d '{
      "subscriber_id":"e79870de-a9a6-4eba-884c-6f24b2ca19ed",
      "account_id":"ad077cf8-7da7-4f59-aa04-60c416edf3f4",
      "customer_id":"582d0529-d3bb-4a4e-ab7d-83c9730268d0",
      "currency_code":"USD"
    }')
  echo "    Balance account logic check... Status: $STATUS"
fi

echo "Summary: $PASS Passed, $FAIL Failed"
[ "$FAIL" -gt 0 ] && exit 1 || exit 0
