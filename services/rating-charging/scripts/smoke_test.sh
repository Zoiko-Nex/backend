#!/usr/bin/env bash
# Smoke test for rating-charging (port 8085)
# Covers: health, swagger, JWT auth, scope enforcement, prepaid OCS, postpaid rating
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

echo ""
echo "=== Rating & Charging — Smoke Test ==="
echo ""

# ── Health & Docs ─────────────────────────────────────────────────────────────
echo "── Health & Docs ──"
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")
check "GET /health → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/swagger")
check "GET /swagger → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/swagger/openapi.yaml")
check "GET /swagger/openapi.yaml → 200" 200 "$STATUS"

# ── Dev Token ─────────────────────────────────────────────────────────────────
echo ""
echo "── Dev Token ──"
TOKEN_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_rating_admin\",\"scope_rating_ocs\",\"scope_rating_internal\"]}")
TOKEN_STATUS=$(echo "$TOKEN_RESP" | tail -n1)
check "POST /dev/token → 200" 200 "$TOKEN_STATUS"
ADMIN_TOKEN=$(echo "$TOKEN_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)
[ -n "$ADMIN_TOKEN" ] && echo "  PASS Token obtained" && PASS=$((PASS+1)) || { echo "  FAIL Token empty"; FAIL=$((FAIL+1)); }

# OCS-only token (no admin scope)
OCS_TOKEN_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_rating_ocs\"]}")
OCS_TOKEN=$(echo "$OCS_TOKEN_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# ── Auth Enforcement ──────────────────────────────────────────────────────────
echo ""
echo "── Auth Enforcement ──"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/balance-accounts" \
  -H "Content-Type: application/json" \
  -d '{"subscriber_id":"sub1","currency_code":"USD"}')
check "POST /v1/balance-accounts (no token) → 401" 401 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/balance-accounts" \
  -H "Authorization: Bearer invalidtoken.bad.sig" \
  -H "Content-Type: application/json" \
  -d '{"subscriber_id":"sub1","currency_code":"USD"}')
check "POST /v1/balance-accounts (invalid token) → 401" 401 "$STATUS"

# OCS token should NOT be able to create balance accounts (scope_rating_admin required)
if [ -n "$OCS_TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/balance-accounts" \
    -H "Authorization: Bearer $OCS_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"subscriber_id\":\"sub1\",\"currency_code\":\"USD\"}")
  check "POST /v1/balance-accounts (wrong scope) → 403" 403 "$STATUS"
fi

# ── Balance Account ───────────────────────────────────────────────────────────
echo ""
echo "── Balance Account ──"
SUB_ID="sub-smoke-$(date +%s)"
BA_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/balance-accounts" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{
    \"subscriber_id\": \"$SUB_ID\",
    \"brand_id\":      \"$BRAND\",
    \"account_id\":    \"acc-smoke-001\",
    \"customer_id\":   \"cust-smoke-001\",
    \"currency_code\": \"USD\",
    \"initial_balance\": 100000
  }")
BA_STATUS=$(echo "$BA_RESP" | tail -n1)
check "POST /v1/balance-accounts → 201" 201 "$BA_STATUS"

# ── Prepaid OCS ───────────────────────────────────────────────────────────────
echo ""
echo "── Prepaid OCS ──"

# Reserve (idempotency_key required)
IDEM_KEY="smoke-idem-$(date +%s)"
RES_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/prepaid/reserve" \
  -H "Authorization: Bearer $OCS_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{
    \"subscriber_id\":   \"$SUB_ID\",
    \"idempotency_key\": \"$IDEM_KEY\",
    \"currency_code\":   \"USD\",
    \"amount\":          5000
  }")
RES_STATUS=$(echo "$RES_RESP" | tail -n1)
check "POST /v1/prepaid/reserve → 200" 200 "$RES_STATUS"
RES_ID=$(echo "$RES_RESP" | sed '$d' | grep -o '"reservation_id":"[^"]*"' | cut -d'"' -f4)
echo "    reservation_id=$RES_ID"

# Idempotency replay
STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/prepaid/reserve" \
  -H "Authorization: Bearer $OCS_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"subscriber_id\":\"$SUB_ID\",\"idempotency_key\":\"$IDEM_KEY\",\"currency_code\":\"USD\",\"amount\":5000}")
check "POST /v1/prepaid/reserve (replay same key) → 200" 200 "$STATUS"

# Debit
if [ -n "$RES_ID" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/prepaid/debit" \
    -H "Authorization: Bearer $OCS_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"reservation_id\":\"$RES_ID\",\"amount\":5000}")
  check "POST /v1/prepaid/debit → 200" 200 "$STATUS"

  # Double-debit of same reservation — expect 422 (invalid transition DEBITED→DEBITED)
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/prepaid/debit" \
    -H "Authorization: Bearer $OCS_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"reservation_id\":\"$RES_ID\",\"amount\":5000}")
  check "POST /v1/prepaid/debit (already debited) → 422" 422 "$STATUS"
fi

# ── Insufficient balance ──────────────────────────────────────────────────────
STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/prepaid/reserve" \
  -H "Authorization: Bearer $OCS_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"subscriber_id\":\"$SUB_ID\",\"idempotency_key\":\"big-$(date +%s)\",\"currency_code\":\"USD\",\"amount\":99999999}")
check "POST /v1/prepaid/reserve (insufficient balance) → 422" 422 "$STATUS"

# ── Postpaid Rating ───────────────────────────────────────────────────────────
echo ""
echo "── Postpaid Rating ──"

# Need internal token
INT_TOKEN_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_rating_internal\"]}")
INT_TOKEN=$(echo "$INT_TOKEN_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

if [ -n "$INT_TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/postpaid/rate" \
    -H "Authorization: Bearer $INT_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{
      \"normalised_usage_id\": \"aaaaaaaa-0000-0000-0000-000000000001\",
      \"raw_record_id\":       \"bbbbbbbb-0000-0000-0000-000000000001\",
      \"subscriber_id\":       \"$SUB_ID\",
      \"account_id\":          \"acc-smoke-001\",
      \"customer_id\":         \"cust-smoke-001\",
      \"catalog_version_id\":  \"v1-2026-01\",
      \"currency_code\":       \"USD\",
      \"usage_type\":          \"DATA\",
      \"quantity\":            \"1048576\",
      \"quantity_unit\":       \"BYTES\",
      \"amount_minor_units\":  100,
      \"usage_occurred_at\":   \"2026-01-15T10:00:00Z\",
      \"bill_cycle_id\":       \"cycle-2026-01\"
    }")
  check "POST /v1/postpaid/rate → 200" 200 "$STATUS"

  # Wrong scope for postpaid
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/postpaid/rate" \
    -H "Authorization: Bearer $OCS_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"catalog_version_id\":\"v1\",\"amount_minor_units\":100}")
  check "POST /v1/postpaid/rate (ocs scope, needs internal) → 403" 403 "$STATUS"
fi

echo ""
echo "══════════════════════════════════════════════════════════"
TOTAL=$((PASS+FAIL))
echo "  PASSED: $PASS / $TOTAL"
[ "$FAIL" -gt 0 ] && echo "  FAILED: $FAIL / $TOTAL" && exit 1
echo "  ALL CHECKS PASSED"
echo "══════════════════════════════════════════════════════════"

