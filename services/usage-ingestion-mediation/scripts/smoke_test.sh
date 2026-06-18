#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# usage-ingestion-mediation — API smoke test
#
# Hits EVERY HTTP endpoint exposed by the REST gateway once and prints a
# PASS/FAIL table. Exits non-zero if any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8088 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# Requirements: bash, curl. (No jq — uses grep/sed for token/id extraction.)
#
# AUTH MODEL (federation):
#   usage-ingestion-mediation does NOT mint its own tokens. It verifies RS256
#   JWTs issued by identity-tenancy against that service's JWKS. So this script:
#     1. Mints an admin JWT from identity-tenancy POST /oauth/v1/token
#        (grant_type=authorization_code — no DB dependency, role_tenant_admin).
#     2. Sends it as the Bearer token on every protected route.
#   The service MUST be started with IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
#   (otherwise it falls back to a self-signed dev key and these tokens won't
#   verify). The token's tenant_id (ten_1a2b3c4d-…) is normalized server-side to
#   the bare UUID (1a2b3c4d-…). Tenant/brand come from the token — NOT a header.
#
# SELF-CLEANING: every run creates fresh records (unique external_record_id
# suffix per run) and drives them through their lifecycle. Class A usage records
# are append-only by design, so nothing is deleted — terminal state is the clean
# end-state. Lifecycle verbs use permissive expected-status (200|422) since the
# applicable transition depends on current state.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8088}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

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

echo "${DIM}── usage-ingestion-mediation smoke test ──────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"
echo

# ── 0. Liveness ────────────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server is not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/usage-ingestion-mediation && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Public endpoint ───────────────────────────────────────────────────────────
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── 2. Mint an admin JWT from identity-tenancy ─────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy is not reachable at $IDENTITY_URL.${RST}"
  echo "usage-ingestion-mediation verifies tokens against its JWKS — start it first:"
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
check "POST /v1/usage/ingest (no token => 401)" "401" "$(status "$(req POST '/v1/usage/ingest' '{}')")"
check "GET /v1/usage/rated (no token => 401)"    "401" "$(status "$(req GET '/v1/usage/rated')")"
check "GET /v1/usage/suspense (no token => 401)" "401" "$(status "$(req GET '/v1/usage/suspense')")"

# Unique per-run suffix so external_record_id is fresh each run (dedup-safe).
SFX="$(date +%Y%m%d%H%M%S 2>/dev/null || echo run)$$"

# Subscriber context (any UUIDs — mediation only checks presence, not existence).
SUB='aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa'
ACC='bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb'
CUS='cccccccc-cccc-cccc-cccc-cccccccccccc'

# ── 4. Validation (authenticated, bad bodies) ──────────────────────────────────
check "POST /v1/usage/ingest (empty body => 400)" "400" \
  "$(status "$(req POST '/v1/usage/ingest' '{}' "${AUTH[@]}")")"
check "POST /v1/usage/ingest (missing source_type => 400)" "400" \
  "$(status "$(req POST '/v1/usage/ingest' \
    '{"source_system":"TEST","usage_start_at":"2026-06-17T00:00:00Z","raw_payload":{"b":1}}' "${AUTH[@]}")")"
check "POST /v1/usage/ingest (invalid source_type => 400)" "400" \
  "$(status "$(req POST '/v1/usage/ingest' \
    '{"source_type":"UNKNOWN","source_system":"TEST","usage_start_at":"2026-06-17T00:00:00Z","raw_payload":{"b":1}}' "${AUTH[@]}")")"

# ── 5. Ingest CDR_DATA → NORMALISED ────────────────────────────────────────────
DATA_EXT="EXT-DATA-$SFX"
ING_RAW="$(req POST '/v1/usage/ingest' \
  '{"source_type":"CDR_DATA","source_system":"MNO-FEED-1","external_record_id":"'"$DATA_EXT"'",
    "msisdn":"+14155550100","subscriber_id":"'"$SUB"'","account_id":"'"$ACC"'","customer_id":"'"$CUS"'",
    "usage_start_at":"2026-06-17T10:00:00Z","usage_end_at":"2026-06-17T10:05:00Z",
    "quantity":104857600,"quantity_unit":"BYTES",
    "raw_payload":{"bytes":104857600,"apn":"internet"},"created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/usage/ingest (CDR_DATA)" "201" "$(status "$ING_RAW")"
NORM_ID="$(extract_id "$(body "$ING_RAW")" 'normalised_id')"
if body "$ING_RAW" | grep -q '"status":"NORMALISED"'; then
  check "  ↳ status=NORMALISED" "NORMALISED" "NORMALISED"
else
  check "  ↳ status=NORMALISED" "NORMALISED" "$(extract_id "$(body "$ING_RAW")" 'status')"
fi

# ── 6. Ingest CDR_VOICE → NORMALISED (for a second rateable record) ────────────
VOICE_EXT="EXT-VOICE-$SFX"
VOICE_RAW="$(req POST '/v1/usage/ingest' \
  '{"source_type":"CDR_VOICE","source_system":"MNO-FEED-1","external_record_id":"'"$VOICE_EXT"'",
    "subscriber_id":"'"$SUB"'","account_id":"'"$ACC"'","customer_id":"'"$CUS"'",
    "usage_start_at":"2026-06-17T09:00:00Z","quantity":120,"quantity_unit":"SECONDS",
    "raw_payload":{"duration_sec":120,"destination":"+442071234567"},"created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/usage/ingest (CDR_VOICE)" "201" "$(status "$VOICE_RAW")"
VOICE_NORM="$(extract_id "$(body "$VOICE_RAW")" 'normalised_id')"

# ── 7. Deduplication — re-ingest same external_record_id → DUPLICATE/200 ────────
DUP_RAW="$(req POST '/v1/usage/ingest' \
  '{"source_type":"CDR_DATA","source_system":"MNO-FEED-1","external_record_id":"'"$DATA_EXT"'",
    "subscriber_id":"'"$SUB"'","account_id":"'"$ACC"'","customer_id":"'"$CUS"'",
    "usage_start_at":"2026-06-17T10:00:00Z","quantity":104857600,"quantity_unit":"BYTES",
    "raw_payload":{"bytes":104857600},"created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/usage/ingest (duplicate ext id => 200)" "200" "$(status "$DUP_RAW")"
if body "$DUP_RAW" | grep -q '"status":"DUPLICATE"'; then
  check "  ↳ status=DUPLICATE" "DUPLICATE" "DUPLICATE"
else
  check "  ↳ status=DUPLICATE" "DUPLICATE" "$(extract_id "$(body "$DUP_RAW")" 'status')"
fi

# ── 8. Suspense — ingest with no subscriber context → SUSPENDED ────────────────
SUSP_EXT="EXT-SMS-BAD-$SFX"
SUSP_RAW="$(req POST '/v1/usage/ingest' \
  '{"source_type":"CDR_SMS","source_system":"MNO-FEED-1","external_record_id":"'"$SUSP_EXT"'",
    "usage_start_at":"2026-06-17T06:00:00Z","quantity":1,"quantity_unit":"MESSAGES",
    "raw_payload":{"msg_count":1},"created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
check "POST /v1/usage/ingest (missing subscriber => SUSPENDED)" "201" "$(status "$SUSP_RAW")"
if body "$SUSP_RAW" | grep -q '"status":"SUSPENDED"'; then
  check "  ↳ status=SUSPENDED" "SUSPENDED" "SUSPENDED"
else
  check "  ↳ status=SUSPENDED" "SUSPENDED" "$(extract_id "$(body "$SUSP_RAW")" 'status')"
fi
SUSP_ID="$(extract_id "$(body "$SUSP_RAW")" 'suspense_id')"

# A second suspense entry to exercise the recycle path independently.
RCY_EXT="EXT-SMS-RCY-$SFX"
RCY_RAW="$(req POST '/v1/usage/ingest' \
  '{"source_type":"CDR_SMS","source_system":"MNO-FEED-1","external_record_id":"'"$RCY_EXT"'",
    "usage_start_at":"2026-06-17T05:00:00Z","quantity":1,"quantity_unit":"MESSAGES",
    "raw_payload":{"msg_count":1},"created_by":"smoke-'"$SFX"'"}' \
  "${AUTH[@]}")"
RCY_ID="$(extract_id "$(body "$RCY_RAW")" 'suspense_id')"

# ── 9. Suspense management ─────────────────────────────────────────────────────
check "GET /v1/usage/suspense (list)" "200" "$(status "$(req GET '/v1/usage/suspense' '' "${AUTH[@]}")")"
check "GET /v1/usage/suspense?status filter" "200" \
  "$(status "$(req GET '/v1/usage/suspense?status=OPEN&limit=5' '' "${AUTH[@]}")")"

if [ -n "$SUSP_ID" ]; then
  check "GET /v1/usage/suspense/{id}" "200" "$(status "$(req GET "/v1/usage/suspense/$SUSP_ID" '' "${AUTH[@]}")")"
  check "GET /v1/usage/suspense/{id} (404)" "404" \
    "$(status "$(req GET '/v1/usage/suspense/00000000-0000-0000-0000-000000000000' '' "${AUTH[@]}")")"

  check "POST /v1/usage/suspense/{id}/review" "200|422" \
    "$(status "$(req POST "/v1/usage/suspense/$SUSP_ID/review" '{"assigned_to":"ops-agent@example.com"}' "${AUTH[@]}")")"

  check "POST /v1/usage/suspense/{id}/write-off" "200|422" \
    "$(status "$(req POST "/v1/usage/suspense/$SUSP_ID/write-off" '{"resolution_notes":"Unresolvable subscriber — writing off"}' "${AUTH[@]}")")"

  # A write-off on a terminal entry must be rejected by the state machine.
  check "POST .../write-off (already terminal => 422)" "422" \
    "$(status "$(req POST "/v1/usage/suspense/$SUSP_ID/write-off" '{"resolution_notes":"double write-off"}' "${AUTH[@]}")")"
fi

# Recycle a separate, still-open suspense entry (re-attempt mediation).
if [ -n "$RCY_ID" ]; then
  check "POST /v1/usage/suspense/{id}/recycle" "200|422" \
    "$(status "$(req POST "/v1/usage/suspense/$RCY_ID/recycle" '' "${AUTH[@]}")")"
fi

# ── 10. Rating ─────────────────────────────────────────────────────────────────
if [ -n "$NORM_ID" ]; then
  # Missing currency_code → 500 (usecase returns a plain error → INTERNAL_ERROR).
  check "POST /v1/usage/normalised/{id}/rate (no currency => 500)" "500" \
    "$(status "$(req POST "/v1/usage/normalised/$NORM_ID/rate" '{"rate_per_unit":500,"is_billable":true}' "${AUTH[@]}")")"

  RATE_RAW="$(req POST "/v1/usage/normalised/$NORM_ID/rate" \
    '{"product_id":"dddddddd-dddd-dddd-dddd-dddddddddddd","catalog_version_id":"v2.1",
      "charge_code":"DATA-BASIC","rate_per_unit":10,"currency_code":"USD",
      "tax_category":"TELECOM_DATA","tax_rate_bps":800,"is_billable":true,
      "partner_cost_minor_units":5,"partner_currency_code":"USD",
      "evidence_id":"ev-usage-001","rated_by":"smoke-'"$SFX"'"}' \
    "${AUTH[@]}")"
  check "POST /v1/usage/normalised/{id}/rate" "201" "$(status "$RATE_RAW")"
  RATED_ID="$(extract_id "$(body "$RATE_RAW")" 'id')"

  # Exact-money assertions (ADR-011). charge = quantity × rate = 104857600 × 10.
  if body "$RATE_RAW" | grep -q '"charge_amount_minor_units":1048576000'; then
    check "  ↳ charge_amount = 1048576000 (104857600 × 10)" "ok" "ok"
  else
    check "  ↳ charge_amount = 1048576000 (104857600 × 10)" "ok" "wrong"
  fi
  # tax = charge × 800/10000 = 1048576000 × 0.08 = 83886080.
  if body "$RATE_RAW" | grep -q '"tax_amount_minor_units":83886080'; then
    check "  ↳ tax_amount = 83886080 (8%)" "ok" "ok"
  else
    check "  ↳ tax_amount = 83886080 (8%)" "ok" "wrong"
  fi

  # Re-rate the same record → ALREADY_RATED (422).
  check "POST .../rate (already rated => 422)" "422" \
    "$(status "$(req POST "/v1/usage/normalised/$NORM_ID/rate" '{"rate_per_unit":10,"currency_code":"USD","is_billable":true}' "${AUTH[@]}")")"

  if [ -n "$RATED_ID" ]; then
    check "GET /v1/usage/rated/{id}" "200" "$(status "$(req GET "/v1/usage/rated/$RATED_ID" '' "${AUTH[@]}")")"
    check "GET /v1/usage/rated/{id} (404)" "404" \
      "$(status "$(req GET '/v1/usage/rated/00000000-0000-0000-0000-000000000000' '' "${AUTH[@]}")")"
  fi
fi

check "GET /v1/usage/rated (list)" "200" "$(status "$(req GET '/v1/usage/rated' '' "${AUTH[@]}")")"
check "GET /v1/usage/rated?is_billable=true" "200" \
  "$(status "$(req GET '/v1/usage/rated?is_billable=true' '' "${AUTH[@]}")")"

# ── 11. Rate the voice record as non-billable (bundle allowance consumed) ───────
if [ -n "$VOICE_NORM" ]; then
  check "POST .../rate (CDR_VOICE, non-billable)" "201" \
    "$(status "$(req POST "/v1/usage/normalised/$VOICE_NORM/rate" \
      '{"rate_per_unit":0,"currency_code":"USD","tax_rate_bps":0,"is_billable":false,
        "non_billable_reason":"Bundle allowance consumed — no charge",
        "allowance_id":"eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
        "allowance_consumed":120,"allowance_unit":"SECONDS","rated_by":"smoke-'"$SFX"'"}' \
      "${AUTH[@]}")")"
fi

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
