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

# Token: a real JWT from identity-tenancy, passed in as TOKEN
if [ -z "${TOKEN:-}" ]; then
  echo "ERROR: set TOKEN to a JWT from identity-tenancy (POST /oauth/v1/token); this service no longer mints tokens." >&2
  exit 1
fi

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
