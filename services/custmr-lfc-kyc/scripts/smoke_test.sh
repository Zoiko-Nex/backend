#!/usr/bin/env bash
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
