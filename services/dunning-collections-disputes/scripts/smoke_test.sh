#!/usr/bin/env bash
# Smoke test for dunning-collections-disputes service (port 8087)
# Full spec: Dunning, Collections & Disputes per ZoikoNex Domain 15
set -euo pipefail

BASE="http://localhost:8087"
TENANT="11111111-1111-1111-1111-111111111111"
BRAND="22222222-2222-2222-2222-222222222222"
INVOICE="33333333-3333-3333-3333-333333333333"
CUSTOMER="44444444-4444-4444-4444-444444444444"
ACCOUNT="55555555-5555-5555-5555-555555555555"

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
echo "=== Dunning, Collections & Disputes — Full Spec Smoke Test ==="
echo ""

# ── Health ────────────────────────────────────────────────────────────────────
echo "── Health ──"
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")
check "GET /health → 200" 200 "$STATUS"

# ── Dunning Cases: validation ─────────────────────────────────────────────────
echo ""
echo "── Dunning Cases: validation ──"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" \
  -d '{"invoice_id":"'$INVOICE'","currency_code":"USD","overdue_amount_minor_units":10000}')
check "POST /v1/dunning-cases (no X-Tenant-ID) → 400" 400 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
  -d '{"currency_code":"USD","overdue_amount_minor_units":10000}')
check "POST /v1/dunning-cases (missing invoice_id) → 400" 400 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
  -d '{"invoice_id":"'$INVOICE'","currency_code":"USD","overdue_amount_minor_units":-100}')
check "POST /v1/dunning-cases (negative amount) → 400" 400 "$STATUS"

# ── Dunning Cases: full state machine (US-CA jurisdiction) ────────────────────
echo ""
echo "── Dunning Cases: full state machine (PENDING→GRACE_PERIOD→WARNING→FINAL_NOTICE→RESTRICTED→SUSPENDED→COLLECTIONS→RESOLVED) ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","customer_id":"'$CUSTOMER'","account_id":"'$ACCOUNT'",
       "jurisdiction_code":"US-CA","currency_code":"USD",
       "overdue_amount_minor_units":150000,"created_by":"smoke-test"}')
BODY=$(echo "$RESP" | sed '$d')
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/dunning-cases (US-CA, valid) → 201" 201 "$STATUS"
CASE_ID=$(echo "$BODY" | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
echo "    case_id=$CASE_ID"
# Verify jurisdiction policy is returned
echo "$BODY" | grep -q '"jurisdiction_policy"' && echo "  PASS jurisdiction_policy present" && PASS=$((PASS+1)) || { echo "  FAIL jurisdiction_policy missing"; FAIL=$((FAIL+1)); }
echo "$BODY" | grep -q '"grace_period_days":30' && echo "  PASS grace_period_days=30 (US-CA)" && PASS=$((PASS+1)) || { echo "  FAIL grace_period_days not 30"; FAIL=$((FAIL+1)); }

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/dunning-cases" -H "X-Tenant-ID: $TENANT")
check "GET /v1/dunning-cases → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/dunning-cases/$CASE_ID" -H "X-Tenant-ID: $TENANT")
check "GET /v1/dunning-cases/{id} (found) → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/dunning-cases/00000000-0000-0000-0000-000000000000" -H "X-Tenant-ID: $TENANT")
check "GET /v1/dunning-cases/{id} (not found) → 404" 404 "$STATUS"

if [ -n "$CASE_ID" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/grace-period" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/grace-period (PENDING→GRACE_PERIOD) → 200" 200 "$STATUS"

  # retry payment during grace period
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/retry-payment" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/retry-payment (during GRACE_PERIOD) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/warning" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/warning (GRACE_PERIOD→WARNING) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/final-notice" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/final-notice (WARNING→FINAL_NOTICE) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/restrict" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/restrict (FINAL_NOTICE→RESTRICTED) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/suspend" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/suspend (RESTRICTED→SUSPENDED) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/collections" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"collections_ref":"COLL-001","updated_by":"smoke-test"}')
  check "POST /{id}/collections (SUSPENDED→COLLECTIONS) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/resolve" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"reason":"Payment received","updated_by":"smoke-test"}')
  check "POST /{id}/resolve (COLLECTIONS→RESOLVED) → 200" 200 "$STATUS"

  # Invalid transition from terminal state
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE_ID/warning" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/warning (from RESOLVED) → 422" 422 "$STATUS"
fi

# ── Dunning Cases: write-off path ─────────────────────────────────────────────
echo ""
echo "── Dunning Cases: write-off path ──"

RESP2=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","customer_id":"'$CUSTOMER'","currency_code":"USD",
       "jurisdiction_code":"FR","overdue_amount_minor_units":5000,"created_by":"smoke-test"}')
CASE2=$(echo "$RESP2" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
# Verify France policy: requires_court_order = true
echo "$RESP2" | sed '$d' | grep -q '"requires_court_order":true' && \
  echo "  PASS requires_court_order=true (France)" && PASS=$((PASS+1)) || \
  { echo "  FAIL requires_court_order missing for France"; FAIL=$((FAIL+1)); }

if [ -n "$CASE2" ]; then
  for ep in grace-period warning final-notice restrict suspend; do
    curl -s -o /dev/null -X POST "$BASE/v1/dunning-cases/$CASE2/$ep" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{"updated_by":"smoke-test","collections_ref":"X"}' >/dev/null
  done
  curl -s -o /dev/null -X POST "$BASE/v1/dunning-cases/$CASE2/collections" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"collections_ref":"COLL-002","updated_by":"smoke-test"}' >/dev/null
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE2/write-off" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"write_off_journal_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","updated_by":"smoke-test"}')
  check "POST /{id}/write-off (COLLECTIONS→WRITTEN_OFF) → 200" 200 "$STATUS"
fi

# ── Dunning Cases: early resolve from any state ───────────────────────────────
echo ""
echo "── Dunning Cases: early resolve (customer pays during grace period) ──"

RESP3=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/dunning-cases" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","currency_code":"USD","overdue_amount_minor_units":2500,"created_by":"smoke-test"}')
CASE3=$(echo "$RESP3" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$CASE3" ]; then
  curl -s -o /dev/null -X POST "$BASE/v1/dunning-cases/$CASE3/grace-period" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}' >/dev/null
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/dunning-cases/$CASE3/resolve" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"reason":"Customer paid during grace period","updated_by":"smoke-test"}')
  check "POST /{id}/resolve (GRACE_PERIOD→RESOLVED, early) → 200" 200 "$STATUS"
fi

# ── Disputes: validation ──────────────────────────────────────────────────────
echo ""
echo "── Disputes: validation ──"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"OTHER","currency_code":"USD","disputed_amount_minor_units":5000}')
check "POST /v1/disputes (no X-Tenant-ID) → 400" 400 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"INVALID","currency_code":"USD","disputed_amount_minor_units":5000}')
check "POST /v1/disputes (invalid reason) → 400" 400 "$STATUS"

# ── Disputes: investigate → partially adjust → close ─────────────────────────
echo ""
echo "── Disputes: investigate → partially adjust → close ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","customer_id":"'$CUSTOMER'",
       "dispute_reason":"INCORRECT_AMOUNT","description":"Charged twice",
       "currency_code":"USD","disputed_amount_minor_units":7500,"created_by":"smoke-test"}')
DBODY=$(echo "$RESP" | sed '$d')
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/disputes (valid) → 201" 201 "$STATUS"
D1=$(echo "$DBODY" | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
echo "    dispute_id=$D1"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/disputes" -H "X-Tenant-ID: $TENANT")
check "GET /v1/disputes → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/disputes/$D1" -H "X-Tenant-ID: $TENANT")
check "GET /v1/disputes/{id} (found) → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/disputes/00000000-0000-0000-0000-000000000000" -H "X-Tenant-ID: $TENANT")
check "GET /v1/disputes/{id} (not found) → 404" 404 "$STATUS"

if [ -n "$D1" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D1/investigate" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"assigned_to":"agent@example.com","updated_by":"smoke-test"}')
  check "POST /{id}/investigate (OPEN→INVESTIGATING) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D1/partially-adjust" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"adjusted_amount_minor_units":3000,"resolution_notes":"Partial credit","updated_by":"smoke-test"}')
  check "POST /{id}/partially-adjust (→PARTIALLY_ADJUSTED) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D1/close" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/close (→CLOSED) → 200" 200 "$STATUS"

  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D1/investigate" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -d '{"updated_by":"smoke-test"}')
  check "POST /{id}/investigate (from CLOSED) → 422" 422 "$STATUS"
fi

# ── Disputes: resolve in favour → credit_note_required flag ──────────────────
echo ""
echo "── Disputes: resolve in favour (credit_note_required) ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"ALREADY_PAID","currency_code":"USD",
       "disputed_amount_minor_units":9900,"created_by":"smoke-test"}')
D2=$(echo "$RESP" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$D2" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D2/resolve-in-favour" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"resolution_notes":"Payment confirmed","evidence_id":"ev-001","updated_by":"smoke-test"}')
  check "POST /{id}/resolve-in-favour → 200" 200 "$STATUS"
fi

# ── Disputes: resolve against ─────────────────────────────────────────────────
echo ""
echo "── Disputes: resolve against ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"OTHER","currency_code":"USD",
       "disputed_amount_minor_units":2000,"created_by":"smoke-test"}')
D3=$(echo "$RESP" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$D3" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D3/resolve-against" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"resolution_notes":"Charge was valid","updated_by":"smoke-test"}')
  check "POST /{id}/resolve-against → 200" 200 "$STATUS"
fi

# ── Disputes: write-off (bad debt on dispute) ─────────────────────────────────
echo ""
echo "── Disputes: write-off ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"SERVICE_NOT_RECEIVED","currency_code":"USD",
       "disputed_amount_minor_units":4500,"created_by":"smoke-test"}')
D4=$(echo "$RESP" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$D4" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D4/investigate" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"assigned_to":"senior-agent","updated_by":"smoke-test"}')
  check "POST /{id}/investigate → 200" 200 "$STATUS"
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$D4/write-off" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"resolution_notes":"Unrecoverable bad debt","updated_by":"smoke-test"}')
  check "POST /{id}/write-off (INVESTIGATING→WRITTEN_OFF) → 200" 200 "$STATUS"
fi

# ── Evidence Pack ─────────────────────────────────────────────────────────────
echo ""
echo "── Evidence Pack ──"

RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/disputes" \
  -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d '{"invoice_id":"'$INVOICE'","dispute_reason":"UNAUTHORIZED_CHARGE","currency_code":"USD",
       "disputed_amount_minor_units":3300,"created_by":"smoke-test"}')
DEVID=$(echo "$RESP" | sed '$d' | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)

if [ -n "$DEVID" ]; then
  # Invalid evidence type
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$DEVID/evidence" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"evidence_type":"INVALID","description":"test","added_by":"smoke-test"}')
  check "POST /{id}/evidence (invalid type) → 400" 400 "$STATUS"

  # Add document
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$DEVID/evidence" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"evidence_type":"DOCUMENT","description":"Original invoice copy","file_ref":"s3://bucket/invoice.pdf","added_by":"smoke-test"}')
  check "POST /{id}/evidence (DOCUMENT) → 201" 201 "$STATUS"

  # Add screenshot
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$DEVID/evidence" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"evidence_type":"SCREENSHOT","description":"Payment confirmation screen","added_by":"smoke-test"}')
  check "POST /{id}/evidence (SCREENSHOT) → 201" 201 "$STATUS"

  # Add email
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/disputes/$DEVID/evidence" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"evidence_type":"EMAIL","description":"Customer complaint email","added_by":"smoke-test"}')
  check "POST /{id}/evidence (EMAIL) → 201" 201 "$STATUS"

  # List evidence pack
  ERESP=$(curl -s -w "\n%{http_code}" "$BASE/v1/disputes/$DEVID/evidence" -H "X-Tenant-ID: $TENANT")
  STATUS=$(echo "$ERESP" | tail -n1)
  check "GET /{id}/evidence → 200" 200 "$STATUS"
  COUNT=$(echo "$ERESP" | sed '$d' | grep -o '"count":[0-9]*' | cut -d: -f2)
  [ "$COUNT" = "3" ] && echo "  PASS evidence pack has 3 items" && PASS=$((PASS+1)) || \
    { echo "  FAIL evidence pack has $COUNT items (want 3)"; FAIL=$((FAIL+1)); }
fi

echo ""
echo "══════════════════════════════════════════════════════════"
TOTAL=$((PASS+FAIL))
echo "  PASSED: $PASS / $TOTAL"
[ "$FAIL" -gt 0 ] && echo "  FAILED: $FAIL / $TOTAL" && exit 1
echo "  ALL CHECKS PASSED"
echo "══════════════════════════════════════════════════════════"
