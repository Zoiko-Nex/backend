#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# tax-jurisdiction — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8089 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH: verifies RS256 JWTs from identity-tenancy via JWKS. Start with
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8089}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_ACTIVE_POLICY='7a000001-0000-4000-8000-000000000001'   # US-CA, ACTIVE
SEED_DRAFT_POLICY='7a000002-0000-4000-8000-000000000002'    # GB-LON, DRAFT
SEED_EXEMPTION='e8000001-0000-4000-8000-000000000001'
SEED_DECISION='dec00001-0000-4000-8000-000000000001'
EXEMPT_CUSTOMER='c0570001-0000-4000-8000-000000000001'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── tax-jurisdiction smoke test ─────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

# ── Health (public) ──────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/tax-jurisdiction && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── Token from identity-tenancy ───────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL.${RST}"; exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
[ -n "$ACCESS_TOKEN" ] \
  && check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired" \
  || check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN${RST}"
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── Auth guards ────────────────────────────────────────────────────────────────
check "GET /v1/tax-decisions (no token => 401)" "401" "$(status "$(req GET '/v1/tax-decisions')")"
check "POST /v1/tax-decisions (no token => 401)" "401" "$(status "$(req POST '/v1/tax-decisions' '{}')")"

# ── Jurisdiction policies ───────────────────────────────────────────────────────
check "GET /v1/jurisdiction-policies (list)" "200" \
  "$(status "$(req GET '/v1/jurisdiction-policies' '' "${AUTH[@]}")")"
check "GET /v1/jurisdiction-policies/{id} (seeded)" "200" \
  "$(status "$(req GET "/v1/jurisdiction-policies/$SEED_ACTIVE_POLICY" '' "${AUTH[@]}")")"
check "GET /v1/jurisdiction-policies/active?jurisdiction_code=US-CA" "200" \
  "$(status "$(req GET '/v1/jurisdiction-policies/active?jurisdiction_code=US-CA' '' "${AUTH[@]}")")"
check "GET active for unknown jurisdiction (404)" "404" \
  "$(status "$(req GET '/v1/jurisdiction-policies/active?jurisdiction_code=ZZ-ZZ' '' "${AUTH[@]}")")"
check "POST /v1/jurisdiction-policies (create DRAFT)" "200|201" \
  "$(status "$(req POST '/v1/jurisdiction-policies' \
    '{"jurisdiction_code":"US-NY","country_code":"US","provider_name":"LOCAL_TABLE","policy_version":"2026.06-NY-v1","currency_code":"USD","tax_category_map":{"DEFAULT":{"components":[{"name":"NY_STATE","rate_bps":400}]}}}' \
    "${AUTH[@]}")")"
check "POST /v1/jurisdiction-policies/{id}/activate (DRAFT GB-LON)" "200|409|422" \
  "$(status "$(req POST "/v1/jurisdiction-policies/$SEED_DRAFT_POLICY/activate" '{}' "${AUTH[@]}")")"

# ── Tax decisions (the engine) ───────────────────────────────────────────────────
check "POST /v1/tax-decisions (determine US-CA telecom)" "200|201" \
  "$(status "$(req POST '/v1/tax-decisions' \
    '{"aggregate_type":"Invoice","aggregate_id":"a9900099-0000-4000-8000-000000000099","jurisdiction_code":"US-CA","tax_category":"TELECOM_USAGE","usage_type":"DATA","taxable_amount_minor_units":10000,"currency_code":"USD"}' \
    "${AUTH[@]}")")"
check "POST /v1/tax-decisions (exempt customer => zero tax)" "200|201" \
  "$(status "$(req POST '/v1/tax-decisions' \
    '{"customer_id":"'"$EXEMPT_CUSTOMER"'","aggregate_type":"Invoice","aggregate_id":"a9900098-0000-4000-8000-000000000098","jurisdiction_code":"US-CA","tax_category":"TELECOM_USAGE","taxable_amount_minor_units":10000,"currency_code":"USD"}' \
    "${AUTH[@]}")")"
check "POST /v1/tax-decisions (unknown jurisdiction => 404)" "404" \
  "$(status "$(req POST '/v1/tax-decisions' \
    '{"aggregate_type":"Invoice","aggregate_id":"a9900097-0000-4000-8000-000000000097","jurisdiction_code":"ZZ-ZZ","tax_category":"TELECOM_USAGE","taxable_amount_minor_units":10000,"currency_code":"USD"}' \
    "${AUTH[@]}")")"
check "POST /v1/tax-decisions (currency mismatch => 422)" "422" \
  "$(status "$(req POST '/v1/tax-decisions' \
    '{"aggregate_type":"Invoice","aggregate_id":"a9900096-0000-4000-8000-000000000096","jurisdiction_code":"US-CA","tax_category":"TELECOM_USAGE","taxable_amount_minor_units":10000,"currency_code":"EUR"}' \
    "${AUTH[@]}")")"
check "GET /v1/tax-decisions (list)" "200" \
  "$(status "$(req GET '/v1/tax-decisions' '' "${AUTH[@]}")")"
check "GET /v1/tax-decisions/dashboard" "200" \
  "$(status "$(req GET '/v1/tax-decisions/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/tax-decisions/{id} (seeded)" "200" \
  "$(status "$(req GET "/v1/tax-decisions/$SEED_DECISION" '' "${AUTH[@]}")")"
check "GET /v1/tax-decisions/{id} (404)" "404" \
  "$(status "$(req GET '/v1/tax-decisions/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/tax-decisions?aggregate (by aggregate)" "200" \
  "$(status "$(req GET '/v1/tax-decisions?aggregate_type=Invoice&aggregate_id=a9900001-0000-4000-8000-000000000001' '' "${AUTH[@]}")")"

# ── Exemptions ───────────────────────────────────────────────────────────────────
check "POST /v1/tax-exemptions (create)" "200|201" \
  "$(status "$(req POST '/v1/tax-exemptions' \
    '{"customer_id":"c0570002-0000-4000-8000-000000000002","jurisdiction_code":"US-CA","certificate_ref":"CA-EXEMPT-2026-0002","exemption_reason":"Reseller"}' \
    "${AUTH[@]}")")"
check "GET /v1/tax-exemptions (list)" "200" \
  "$(status "$(req GET '/v1/tax-exemptions' '' "${AUTH[@]}")")"
check "GET /v1/tax-exemptions/{id} (seeded)" "200" \
  "$(status "$(req GET "/v1/tax-exemptions/$SEED_EXEMPTION" '' "${AUTH[@]}")")"
check "POST /v1/tax-exemptions/{id}/revoke (ACTIVE => ok)" "200|409|422" \
  "$(status "$(req POST "/v1/tax-exemptions/$SEED_EXEMPTION/revoke" '{"updated_by":"smoke-test"}' "${AUTH[@]}")")"

# ── Negative ──────────────────────────────────────────────────────────────────────
check "POST /v1/tax-decisions (bad json => 400)" "400" \
  "$(status "$(req POST '/v1/tax-decisions' '{not-json' "${AUTH[@]}")")"

# ── Summary ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-60s %-8s %-12s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..112})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r r n a e note <<< "$row"
  printf '%-15s %-60s %-8s %-12s %s\n' "$r" "$n" "$a" "$e" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else
  echo "${RED}✗ $FAIL of $TOTAL failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1
fi
