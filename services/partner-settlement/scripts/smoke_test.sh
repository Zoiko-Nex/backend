#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# partner-settlement — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8086 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH MODEL (federation): verifies RS256 JWTs issued by identity-tenancy against
# its JWKS. Start with IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8086}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_COST_LINE='c0571001-0000-4000-8000-000000000001'
SEED_DRAFT_RUN='5e700001-0000-4000-8000-000000000001'
SEED_DISPUTED_RUN='5e700002-0000-4000-8000-000000000002'
SEED_DISPUTE='d1570001-0000-4000-8000-000000000001'
PARTNER='a4711001-0000-4000-8000-000000000001'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body() { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── partner-settlement smoke test ─────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/partner-settlement && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi
check "GET /health" "200" "$(status "$(req GET '/health')")"

if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL.${RST}"; exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
[ -n "$ACCESS_TOKEN" ] && check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired" \
  || check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "${RED}NO TOKEN${RST}"
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# Auth guards
check "GET /v1/partner-cost-lines (no token => 401)" "401" "$(status "$(req GET '/v1/partner-cost-lines')")"
check "POST /v1/settlement-runs (no token => 401)"   "401" "$(status "$(req POST '/v1/settlement-runs' '{}')")"

# ── Cost lines ───────────────────────────────────────────────────────────────
SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"
check "POST /v1/partner-cost-lines (record)" "200|201" \
  "$(status "$(req POST '/v1/partner-cost-lines' '{"partner_id":"'"$PARTNER"'","partner_name":"GlobalConnect Carrier","settlement_type":"CARRIER_COST","cost_amount_minor_units":50000,"currency_code":"USD","settlement_period":"2026-06"}' "${AUTH[@]}")")"
check "POST /v1/partner-cost-lines (bad type => 400|422)" "400|422" \
  "$(status "$(req POST '/v1/partner-cost-lines' '{"partner_id":"'"$PARTNER"'","partner_name":"X","settlement_type":"NOPE","cost_amount_minor_units":1,"currency_code":"USD"}' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines (list)" "200" "$(status "$(req GET '/v1/partner-cost-lines' '' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines/{id} (seeded)" "200" "$(status "$(req GET "/v1/partner-cost-lines/$SEED_COST_LINE" '' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines/{id} (404)" "404" "$(status "$(req GET '/v1/partner-cost-lines/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines/sum-by-partner" "200" "$(status "$(req GET "/v1/partner-cost-lines/sum-by-partner?partner_id=$PARTNER&currency_code=USD" '' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines/sum-by-partner (missing id => 400)" "400" "$(status "$(req GET '/v1/partner-cost-lines/sum-by-partner' '' "${AUTH[@]}")")"
check "GET /v1/partner-cost-lines/sum-by-type"    "200" "$(status "$(req GET '/v1/partner-cost-lines/sum-by-type' '' "${AUTH[@]}")")"
check "POST /v1/partner-cost-lines/{id}/reverse"  "200|201|409|422" \
  "$(status "$(req POST "/v1/partner-cost-lines/$SEED_COST_LINE/reverse" '{"reason":"smoke reversal"}' "${AUTH[@]}")")"

# ── Settlement runs ──────────────────────────────────────────────────────────
check "POST /v1/settlement-runs (create)" "200|201" \
  "$(status "$(req POST '/v1/settlement-runs' '{"partner_id":"'"$PARTNER"'","partner_name":"GlobalConnect Carrier","currency_code":"USD","period_start":"2026-06-01T00:00:00Z","period_end":"2026-06-30T23:59:59Z"}' "${AUTH[@]}")")"
check "GET /v1/settlement-runs (list)" "200" "$(status "$(req GET '/v1/settlement-runs' '' "${AUTH[@]}")")"
check "GET /v1/settlement-runs/dashboard" "200" "$(status "$(req GET '/v1/settlement-runs/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/settlement-runs/{id} (seeded)" "200" "$(status "$(req GET "/v1/settlement-runs/$SEED_DRAFT_RUN" '' "${AUTH[@]}")")"
check "GET /v1/settlement-runs/{id} (404)" "404" "$(status "$(req GET '/v1/settlement-runs/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
# DRAFT → CALCULATE → SUBMIT_FOR_REVIEW → APPROVE → SETTLE (each valid once; 200|422 tolerates re-runs)
check "POST /v1/settlement-runs/{id}/calculate"         "200|409|422" "$(status "$(req POST "/v1/settlement-runs/$SEED_DRAFT_RUN/calculate" '{}' "${AUTH[@]}")")"
check "POST /v1/settlement-runs/{id}/submit-for-review" "200|409|422" "$(status "$(req POST "/v1/settlement-runs/$SEED_DRAFT_RUN/submit-for-review" '{}' "${AUTH[@]}")")"
check "POST /v1/settlement-runs/{id}/approve"           "200|409|422" "$(status "$(req POST "/v1/settlement-runs/$SEED_DRAFT_RUN/approve" '{}' "${AUTH[@]}")")"
check "POST /v1/settlement-runs/{id}/settle"            "200|409|422" "$(status "$(req POST "/v1/settlement-runs/$SEED_DRAFT_RUN/settle" '{}' "${AUTH[@]}")")"
check "GET /v1/settlement-runs/{id}/disputes" "200" "$(status "$(req GET "/v1/settlement-runs/$SEED_DISPUTED_RUN/disputes" '' "${AUTH[@]}")")"

# ── Disputes ─────────────────────────────────────────────────────────────────
check "POST /v1/settlement-disputes (open)" "200|201|409|422" \
  "$(status "$(req POST '/v1/settlement-disputes' '{"run_id":"'"$SEED_DISPUTED_RUN"'","partner_id":"'"$PARTNER"'","reason":"smoke dispute"}' "${AUTH[@]}")")"
check "GET /v1/settlement-disputes (list)" "200" "$(status "$(req GET '/v1/settlement-disputes' '' "${AUTH[@]}")")"
check "GET /v1/settlement-disputes/dashboard" "200" "$(status "$(req GET '/v1/settlement-disputes/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/settlement-disputes/{id} (seeded)" "200" "$(status "$(req GET "/v1/settlement-disputes/$SEED_DISPUTE" '' "${AUTH[@]}")")"
check "POST /v1/settlement-disputes/{id}/investigate" "200|409|422" \
  "$(status "$(req POST "/v1/settlement-disputes/$SEED_DISPUTE/investigate" '{"assigned_to":"ops@acme.com"}' "${AUTH[@]}")")"

# Negative
check "POST /v1/settlement-runs (bad json => 400)" "400" "$(status "$(req POST '/v1/settlement-runs' '{not-json' "${AUTH[@]}")")"

echo
printf '%-6s %-50s %-8s %-12s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..104})${RST}"
for row in "${RESULTS[@]}"; do IFS='|' read -r r n a e note <<< "$row"; printf '%-15s %-50s %-8s %-12s %s\n' "$r" "$n" "$a" "$e" "$note"; done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else echo "${RED}x $FAIL of $TOTAL failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1; fi
