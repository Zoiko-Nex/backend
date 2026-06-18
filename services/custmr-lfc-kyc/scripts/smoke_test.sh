#!/usr/bin/env bash
# Smoke test for custmr-lfc-kyc (port 8091)
# Covers: health, swagger, JWT auth, scope enforcement, full KYC case state machine,
#         document upload+verify, lifecycle events
set -euo pipefail

BASE="${1:-http://localhost:8091}"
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
echo "=== KYC & Lifecycle — Smoke Test ==="
echo ""

# ── Health & Docs ──────────────────────────────────────────────────────────────
echo "── Health & Docs ──"
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/health")
check "GET /health → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/swagger")
check "GET /swagger → 200" 200 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/swagger/openapi.yaml")
check "GET /swagger/openapi.yaml → 200" 200 "$STATUS"

# ── Dev Tokens ────────────────────────────────────────────────────────────────
echo ""
echo "── Dev Tokens ──"

RW_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_kyc_write\",\"scope_kyc_read\"]}")
RW_STATUS=$(echo "$RW_RESP" | tail -n1)
check "POST /dev/token (read+write) → 200" 200 "$RW_STATUS"
RW_TOKEN=$(echo "$RW_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)
[ -n "$RW_TOKEN" ] && echo "  PASS RW token obtained" && PASS=$((PASS+1)) || { echo "  FAIL RW token empty"; FAIL=$((FAIL+1)); }

# Read-only token — cannot create or update
RO_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/dev/token" \
  -H "Content-Type: application/json" \
  -d "{\"tenant_id\":\"$TENANT\",\"brand_id\":\"$BRAND\",\"scopes\":[\"scope_kyc_read\"]}")
RO_TOKEN=$(echo "$RO_RESP" | sed '$d' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# ── Auth Enforcement ──────────────────────────────────────────────────────────
echo ""
echo "── Auth Enforcement ──"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/kyc/cases" \
  -H "Content-Type: application/json" \
  -d '{"customer_id":"c1"}')
check "POST /v1/kyc/cases (no token) → 401" 401 "$STATUS"

STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/kyc/cases" \
  -H "Authorization: Bearer bad.token.here" \
  -H "Content-Type: application/json" \
  -d '{"customer_id":"c1"}')
check "POST /v1/kyc/cases (invalid token) → 401" 401 "$STATUS"

if [ -n "$RO_TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/kyc/cases" \
    -H "Authorization: Bearer $RO_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"customer_id":"c1"}')
  check "POST /v1/kyc/cases (read-only scope) → 403" 403 "$STATUS"
fi

# GET without token
STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/cases")
check "GET /v1/kyc/cases (no token) → 401" 401 "$STATUS"

# ── KYC Case — Full State Machine ─────────────────────────────────────────────
echo ""
echo "── KYC Case State Machine ──"

CUST_ID="cust-smoke-$(date +%s)"

# Create (DRAFT)
CREATE_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/kyc/cases" \
  -H "Authorization: Bearer $RW_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{
    \"customer_id\": \"$CUST_ID\",
    \"brand_id\":    \"$BRAND\",
    \"verification_level\": \"BASIC\"
  }")
CREATE_STATUS=$(echo "$CREATE_RESP" | tail -n1)
check "POST /v1/kyc/cases → 201" 201 "$CREATE_STATUS"
CASE_ID=$(echo "$CREATE_RESP" | sed '$d' | grep -o '"case_id":"[^"]*"' | cut -d'"' -f4)
echo "    case_id=$CASE_ID"
[ -n "$CASE_ID" ] || { echo "  FAIL Could not parse case_id"; FAIL=$((FAIL+1)); }

# Get by ID
if [ -n "$CASE_ID" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN")
  check "GET /v1/kyc/cases/:id → 200" 200 "$STATUS"

  # Get by customer
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/customers/$CUST_ID/case" \
    -H "Authorization: Bearer $RW_TOKEN")
  check "GET /v1/kyc/customers/:id/case → 200" 200 "$STATUS"

  # List cases
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/cases" \
    -H "Authorization: Bearer $RW_TOKEN")
  check "GET /v1/kyc/cases (list) → 200" 200 "$STATUS"

  # Submit (DRAFT → SUBMITTED)
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"action":"SUBMIT","provider_ref":"prov-001","provider_name":"AcmeKYC"}')
  check "PATCH /v1/kyc/cases/:id (SUBMIT) → 200" 200 "$STATUS"

  # StartReview (SUBMITTED → IN_REVIEW)
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"action":"START_REVIEW"}')
  check "PATCH /v1/kyc/cases/:id (START_REVIEW) → 200" 200 "$STATUS"

  # Approve (IN_REVIEW → APPROVED)
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"action":"APPROVE","reviewed_by":"agent-1","risk_score":10,"risk_level":"LOW"}')
  check "PATCH /v1/kyc/cases/:id (APPROVE) → 200" 200 "$STATUS"

  # Re-approve same case — expect 422 (APPROVED → APPROVED is invalid)
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"action":"APPROVE","reviewed_by":"agent-1","risk_score":5,"risk_level":"LOW"}')
  check "PATCH /v1/kyc/cases/:id (APPROVE already approved) → 422" 422 "$STATUS"

  # Invalid action
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/cases/$CASE_ID" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"action":"TELEPORT"}')
  check "PATCH /v1/kyc/cases/:id (unknown action) → 400" 400 "$STATUS"
fi

# ── Documents ─────────────────────────────────────────────────────────────────
echo ""
echo "── Documents ──"

if [ -n "$CASE_ID" ] && [ -n "$CUST_ID" ]; then
  DOC_RESP=$(curl -s -w "\n%{http_code}" -X POST "$BASE/v1/kyc/documents" \
    -H "Authorization: Bearer $RW_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{
      \"case_id\":       \"$CASE_ID\",
      \"customer_id\":   \"$CUST_ID\",
      \"document_type\": \"PASSPORT\",
      \"storage_ref\":   \"s3://zoiko-kyc-smoke/passport.jpg\",
      \"mime_type\":     \"image/jpeg\",
      \"file_size_bytes\": 102400
    }")
  DOC_STATUS=$(echo "$DOC_RESP" | tail -n1)
  check "POST /v1/kyc/documents → 201" 201 "$DOC_STATUS"
  DOC_ID=$(echo "$DOC_RESP" | sed '$d' | grep -o '"document_id":"[^"]*"' | cut -d'"' -f4)
  echo "    document_id=$DOC_ID"

  # Upload with wrong scope
  if [ -n "$RO_TOKEN" ]; then
    STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X POST "$BASE/v1/kyc/documents" \
      -H "Authorization: Bearer $RO_TOKEN" \
      -H "Content-Type: application/json" \
      -d "{\"case_id\":\"$CASE_ID\",\"document_type\":\"PASSPORT\"}")
    check "POST /v1/kyc/documents (read-only scope) → 403" 403 "$STATUS"
  fi

  if [ -n "$DOC_ID" ]; then
    STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/documents/$DOC_ID" \
      -H "Authorization: Bearer $RW_TOKEN")
    check "GET /v1/kyc/documents/:id → 200" 200 "$STATUS"

    STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/cases/$CASE_ID/documents" \
      -H "Authorization: Bearer $RW_TOKEN")
    check "GET /v1/kyc/cases/:id/documents → 200" 200 "$STATUS"

    STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$BASE/v1/kyc/documents/$DOC_ID" \
      -H "Authorization: Bearer $RW_TOKEN" \
      -H "Content-Type: application/json" \
      -d '{"action":"VERIFY"}')
    check "PATCH /v1/kyc/documents/:id (VERIFY) → 200" 200 "$STATUS"

    # Unknown doc
    STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/documents/00000000-0000-0000-0000-000000000000" \
      -H "Authorization: Bearer $RW_TOKEN")
    check "GET /v1/kyc/documents/:id (not found) → 404" 404 "$STATUS"
  fi
fi

# ── Lifecycle Events ──────────────────────────────────────────────────────────
echo ""
echo "── Lifecycle Events ──"

if [ -n "$CUST_ID" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/customers/$CUST_ID/lifecycle" \
    -H "Authorization: Bearer $RW_TOKEN")
  check "GET /v1/kyc/customers/:id/lifecycle → 200" 200 "$STATUS"

  # Pagination params
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$BASE/v1/kyc/customers/$CUST_ID/lifecycle?limit=5&offset=0" \
    -H "Authorization: Bearer $RW_TOKEN")
  check "GET /v1/kyc/customers/:id/lifecycle?limit=5 → 200" 200 "$STATUS"
fi

# ── Summary ───────────────────────────────────────────────────────────────────
echo ""
echo "══════════════════════════════════════════════════════════"
TOTAL=$((PASS+FAIL))
echo "  PASSED: $PASS / $TOTAL"
[ "$FAIL" -gt 0 ] && echo "  FAILED: $FAIL / $TOTAL" && exit 1
echo "  ALL CHECKS PASSED"
echo "══════════════════════════════════════════════════════════"

