#!/usr/bin/env bash
# Smoke test for usage-ingestion-mediation service (port 8088)
# Covers: ingestion, deduplication, mediation, suspense, rating
set -euo pipefail

BASE="http://localhost:8089"
TENANT="11111111-1111-1111-1111-111111111111"
BRAND="22222222-2222-2222-2222-222222222222"
SUB="aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
ACC="bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
CUS="cccccccc-cccc-cccc-cccc-cccccccccccc"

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
echo "=== Usage Ingestion, Mediation & Rating — Smoke Test ==="
echo ""

# ── Health ────────────────────────────────────────────────────────────────────
echo "── Health ──"
check "GET /health → 200" 200 "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")"

# ── Validation ────────────────────────────────────────────────────────────────
echo ""
echo "── Validation ──"
check "POST /v1/usage/ingest (no X-Tenant-ID) → 400" 400 \
  "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/ingest" \
    -H "Content-Type: application/json" -d '{}')"

check "POST /v1/usage/ingest (missing source_type) → 400" 400 \
  "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/ingest" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"source_system":"TEST","usage_start_at":"2026-06-17T00:00:00Z","raw_payload":{"b":1}}')"

check "POST /v1/usage/ingest (invalid source_type) → 400" 400 \
  "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/ingest" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"source_type":"UNKNOWN","source_system":"TEST","usage_start_at":"2026-06-17T00:00:00Z","raw_payload":{"b":1}}')"

# ── Ingest: CDR_DATA → NORMALISED ────────────────────────────────────────────
echo ""
echo "── Ingest: CDR_DATA → NORMALISED ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"CDR_DATA\",
    \"source_system\":\"MNO-FEED-1\",
    \"external_record_id\":\"EXT-DATA-001\",
    \"msisdn\":\"+14155550100\",
    \"subscriber_id\":\"$SUB\",
    \"account_id\":\"$ACC\",
    \"customer_id\":\"$CUS\",
    \"usage_start_at\":\"2026-06-17T10:00:00Z\",
    \"usage_end_at\":\"2026-06-17T10:05:00Z\",
    \"quantity\":104857600,
    \"quantity_unit\":\"BYTES\",
    \"raw_payload\":{\"bytes\":104857600,\"apn\":\"internet\"},
    \"created_by\":\"smoke-test\"
  }")
BODY=$(echo "$RESP" | sed '$d')
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/usage/ingest (CDR_DATA) → 201" 201 "$STATUS"
NORM_ID=$(echo "$BODY" | grep -o '"normalised_id":"[^"]*"' | cut -d'"' -f4)
echo "    normalised_id=$NORM_ID"
echo "$BODY" | grep -q '"status":"NORMALISED"' && \
  echo "  PASS status=NORMALISED" && PASS=$((PASS+1)) || \
  { echo "  FAIL status not NORMALISED"; FAIL=$((FAIL+1)); }

# ── Ingest: CDR_VOICE → NORMALISED ───────────────────────────────────────────
echo ""
echo "── Ingest: CDR_VOICE ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"CDR_VOICE\",
    \"source_system\":\"MNO-FEED-1\",
    \"external_record_id\":\"EXT-VOICE-001\",
    \"subscriber_id\":\"$SUB\",
    \"account_id\":\"$ACC\",
    \"customer_id\":\"$CUS\",
    \"usage_start_at\":\"2026-06-17T09:00:00Z\",
    \"quantity\":120,
    \"quantity_unit\":\"SECONDS\",
    \"raw_payload\":{\"duration_sec\":120,\"destination\":\"+442071234567\"},
    \"created_by\":\"smoke-test\"
  }")
STATUS=$(echo "$RESP" | tail -n1)
VOICE_NORM=$(echo "$RESP" | sed '$d' | grep -o '"normalised_id":"[^"]*"' | cut -d'"' -f4)
check "POST /v1/usage/ingest (CDR_VOICE) → 201" 201 "$STATUS"

# ── Ingest: ROAMING → NORMALISED ─────────────────────────────────────────────
echo ""
echo "── Ingest: ROAMING ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"ROAMING\",
    \"source_system\":\"CLEARING-PARTNER-EU\",
    \"external_record_id\":\"EXT-ROAM-001\",
    \"subscriber_id\":\"$SUB\",
    \"account_id\":\"$ACC\",
    \"customer_id\":\"$CUS\",
    \"usage_start_at\":\"2026-06-17T08:00:00Z\",
    \"quantity\":52428800,
    \"quantity_unit\":\"BYTES\",
    \"raw_payload\":{\"bytes\":52428800,\"country\":\"DE\",\"usage_type\":\"DATA\"},
    \"created_by\":\"smoke-test\"
  }")
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/usage/ingest (ROAMING) → 201" 201 "$STATUS"

# ── Ingest: ILD ───────────────────────────────────────────────────────────────
echo ""
echo "── Ingest: ILD_VOICE ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"ILD\",
    \"source_system\":\"ILD-CARRIER-X\",
    \"external_record_id\":\"EXT-ILD-001\",
    \"subscriber_id\":\"$SUB\",
    \"account_id\":\"$ACC\",
    \"customer_id\":\"$CUS\",
    \"usage_start_at\":\"2026-06-17T07:00:00Z\",
    \"quantity\":240,
    \"quantity_unit\":\"SECONDS\",
    \"raw_payload\":{\"duration_sec\":240,\"destination_country\":\"IN\"},
    \"created_by\":\"smoke-test\"
  }")
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/usage/ingest (ILD) → 201" 201 "$STATUS"

# ── Deduplication ─────────────────────────────────────────────────────────────
echo ""
echo "── Deduplication ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"CDR_DATA\",
    \"source_system\":\"MNO-FEED-1\",
    \"external_record_id\":\"EXT-DATA-001\",
    \"subscriber_id\":\"$SUB\",
    \"account_id\":\"$ACC\",
    \"customer_id\":\"$CUS\",
    \"usage_start_at\":\"2026-06-17T10:00:00Z\",
    \"quantity\":104857600,
    \"quantity_unit\":\"BYTES\",
    \"raw_payload\":{\"bytes\":104857600},
    \"created_by\":\"smoke-test\"
  }")
BODY=$(echo "$RESP" | sed '$d')
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/usage/ingest (duplicate EXT-DATA-001) → 200" 200 "$STATUS"
echo "$BODY" | grep -q '"status":"DUPLICATE"' && \
  echo "  PASS status=DUPLICATE" && PASS=$((PASS+1)) || \
  { echo "  FAIL status not DUPLICATE"; FAIL=$((FAIL+1)); }

# ── Suspense: missing subscriber ──────────────────────────────────────────────
echo ""
echo "── Suspense: missing subscriber context ──"
RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/usage/ingest" \
  -H "Content-Type: application/json" \
  -H "X-Tenant-ID: $TENANT" -H "X-Brand-ID: $BRAND" \
  -d "{
    \"source_type\":\"CDR_SMS\",
    \"source_system\":\"MNO-FEED-1\",
    \"external_record_id\":\"EXT-SMS-BAD-001\",
    \"usage_start_at\":\"2026-06-17T06:00:00Z\",
    \"quantity\":1,
    \"quantity_unit\":\"MESSAGES\",
    \"raw_payload\":{\"msg_count\":1},
    \"created_by\":\"smoke-test\"
  }")
BODY=$(echo "$RESP" | sed '$d')
STATUS=$(echo "$RESP" | tail -n1)
check "POST /v1/usage/ingest (missing subscriber → SUSPENDED) → 201" 201 "$STATUS"
echo "$BODY" | grep -q '"status":"SUSPENDED"' && \
  echo "  PASS status=SUSPENDED" && PASS=$((PASS+1)) || \
  { echo "  FAIL status not SUSPENDED"; FAIL=$((FAIL+1)); }
SUSP_ID=$(echo "$BODY" | grep -o '"suspense_id":"[^"]*"' | cut -d'"' -f4)
echo "    suspense_id=$SUSP_ID"

# ── Suspense management ───────────────────────────────────────────────────────
echo ""
echo "── Suspense management ──"
check "GET /v1/usage/suspense → 200" 200 \
  "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/suspense" -H "X-Tenant-ID: $TENANT")"

if [ -n "$SUSP_ID" ]; then
  check "GET /v1/usage/suspense/{id} → 200" 200 \
    "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/suspense/$SUSP_ID" -H "X-Tenant-ID: $TENANT")"

  check "GET /v1/usage/suspense/bad-id → 404" 404 \
    "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/suspense/00000000-0000-0000-0000-000000000000" -H "X-Tenant-ID: $TENANT")"

  check "POST /suspense/{id}/review → 200" 200 \
    "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/suspense/$SUSP_ID/review" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{"assigned_to":"ops-agent@example.com"}')"

  check "POST /suspense/{id}/write-off → 200" 200 \
    "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/suspense/$SUSP_ID/write-off" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{"resolution_notes":"Unresolvable subscriber — writing off"}')"

  # Cannot write-off a WRITTEN_OFF entry
  check "POST /suspense/{id}/write-off (already WRITTEN_OFF) → 422" 422 \
    "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/usage/suspense/$SUSP_ID/write-off" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{"resolution_notes":"double write-off attempt"}')"
fi

# ── Rating ────────────────────────────────────────────────────────────────────
echo ""
echo "── Rating ──"
if [ -n "$NORM_ID" ]; then
  # Missing currency → 400 or 422
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST \
    "$BASE/v1/usage/normalised/$NORM_ID/rate" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d '{"rate_per_unit":500,"is_billable":true}')
  check "POST /normalised/{id}/rate (missing currency) → 500" 500 "$STATUS"

  RESP=$(curl -s -w "\n%{http_code}" -X POST \
    "$BASE/v1/usage/normalised/$NORM_ID/rate" \
    -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
    -d "{
      \"product_id\":\"dddddddd-dddd-dddd-dddd-dddddddddddd\",
      \"catalog_version_id\":\"v2.1\",
      \"charge_code\":\"DATA-BASIC\",
      \"rate_per_unit\":10,
      \"currency_code\":\"USD\",
      \"tax_category\":\"TELECOM_DATA\",
      \"tax_rate_bps\":800,
      \"is_billable\":true,
      \"partner_cost_minor_units\":5,
      \"partner_currency_code\":\"USD\",
      \"evidence_id\":\"ev-usage-001\",
      \"rated_by\":\"smoke-test\"
    }")
  RBODY=$(echo "$RESP" | sed '$d')
  STATUS=$(echo "$RESP" | tail -n1)
  check "POST /normalised/{id}/rate → 201" 201 "$STATUS"
  RATED_ID=$(echo "$RBODY" | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
  echo "    rated_id=$RATED_ID"
  # Verify charge_amount = quantity × rate = 104857600 × 10 = 1048576000
  echo "$RBODY" | grep -q '"charge_amount_minor_units":1048576000' && \
    echo "  PASS charge_amount=1048576000 (104857600 bytes × 10)" && PASS=$((PASS+1)) || \
    { echo "  FAIL charge_amount wrong"; FAIL=$((FAIL+1)); }
  # Verify tax = 1048576000 × 800/10000 = 83886080
  echo "$RBODY" | grep -q '"tax_amount_minor_units":83886080' && \
    echo "  PASS tax_amount=83886080 (8%)" && PASS=$((PASS+1)) || \
    { echo "  FAIL tax_amount wrong"; FAIL=$((FAIL+1)); }

  # Rate same record again → ALREADY_RATED (422)
  check "POST /normalised/{id}/rate (already rated) → 422" 422 \
    "$(curl -s -o /dev/null -w "%{http_code}" -X POST \
      "$BASE/v1/usage/normalised/$NORM_ID/rate" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{"rate_per_unit":10,"currency_code":"USD","is_billable":true}')"

  if [ -n "$RATED_ID" ]; then
    check "GET /v1/usage/rated/{id} → 200" 200 \
      "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/rated/$RATED_ID" -H "X-Tenant-ID: $TENANT")"
    check "GET /v1/usage/rated/{id} (not found) → 404" 404 \
      "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/rated/00000000-0000-0000-0000-000000000000" -H "X-Tenant-ID: $TENANT")"
  fi
fi

check "GET /v1/usage/rated → 200" 200 \
  "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/rated" -H "X-Tenant-ID: $TENANT")"

check "GET /v1/usage/rated?is_billable=true → 200" 200 \
  "$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/usage/rated?is_billable=true" -H "X-Tenant-ID: $TENANT")"

# ── Rate voice record ─────────────────────────────────────────────────────────
echo ""
echo "── Rate voice record ──"
if [ -n "$VOICE_NORM" ]; then
  check "POST /normalised/{id}/rate (CDR_VOICE, non-billable) → 201" 201 \
    "$(curl -s -o /dev/null -w "%{http_code}" -X POST \
      "$BASE/v1/usage/normalised/$VOICE_NORM/rate" \
      -H "Content-Type: application/json" -H "X-Tenant-ID: $TENANT" \
      -d '{
        "rate_per_unit":0,
        "currency_code":"USD",
        "tax_rate_bps":0,
        "is_billable":false,
        "non_billable_reason":"Bundle allowance consumed — no charge",
        "allowance_id":"eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
        "allowance_consumed":120,
        "allowance_unit":"SECONDS",
        "rated_by":"smoke-test"
      }')"
fi

echo ""
echo "══════════════════════════════════════════════════════════"
TOTAL=$((PASS+FAIL))
echo "  PASSED: $PASS / $TOTAL"
[ "$FAIL" -gt 0 ] && echo "  FAILED: $FAIL / $TOTAL" && exit 1
echo "  ALL CHECKS PASSED"
echo "══════════════════════════════════════════════════════════"
