#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# revenue-assurance — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8087 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH: verifies RS256 JWTs from identity-tenancy via JWKS. Start with
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8087}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_COMPLETED_RUN='aa110001-0000-4000-8000-000000000001'
SEED_RUNNING_RUN='aa110002-0000-4000-8000-000000000002'
SEED_LEAKAGE='1eac0001-0000-4000-8000-000000000001'
SEED_RULE='a4110001-0000-4000-8000-000000000001'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body() { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── revenue-assurance smoke test ──────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/revenue-assurance && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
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
check "GET /v1/reconciliation-runs (no token => 401)" "401" "$(status "$(req GET '/v1/reconciliation-runs')")"
check "POST /v1/leakage-cases (no token => 401)" "401" "$(status "$(req POST '/v1/leakage-cases' '{}')")"

# ── Reconciliation runs ──────────────────────────────────────────────────────
check "POST /v1/reconciliation-runs (start)" "200|201" \
  "$(status "$(req POST '/v1/reconciliation-runs' '{"run_type":"FULL_CHAIN","period_start":"2026-06-01T00:00:00Z","period_end":"2026-06-30T23:59:59Z"}' "${AUTH[@]}")")"
check "GET /v1/reconciliation-runs (list)" "200" "$(status "$(req GET '/v1/reconciliation-runs' '' "${AUTH[@]}")")"
check "GET /v1/reconciliation-runs/dashboard" "200" "$(status "$(req GET '/v1/reconciliation-runs/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/reconciliation-runs/{id} (seeded)" "200" "$(status "$(req GET "/v1/reconciliation-runs/$SEED_COMPLETED_RUN" '' "${AUTH[@]}")")"
check "GET /v1/reconciliation-runs/{id} (404)" "404" "$(status "$(req GET '/v1/reconciliation-runs/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "GET /v1/reconciliation-runs/{id}/leakage-cases" "200" "$(status "$(req GET "/v1/reconciliation-runs/$SEED_COMPLETED_RUN/leakage-cases" '' "${AUTH[@]}")")"
check "POST /v1/reconciliation-runs/{id}/complete (RUNNING run)" "200|409|422" \
  "$(status "$(req POST "/v1/reconciliation-runs/$SEED_RUNNING_RUN/complete" '{}' "${AUTH[@]}")")"

# ── Leakage cases ────────────────────────────────────────────────────────────
check "POST /v1/leakage-cases (open)" "200|201" \
  "$(status "$(req POST '/v1/leakage-cases' '{"run_id":"'"$SEED_COMPLETED_RUN"'","leakage_type":"TAX_DISCREPANCY","severity":"MEDIUM","description":"smoke leak","leakage_amount_minor_units":1000,"currency_code":"USD"}' "${AUTH[@]}")")"
check "GET /v1/leakage-cases (list)" "200" "$(status "$(req GET '/v1/leakage-cases' '' "${AUTH[@]}")")"
check "GET /v1/leakage-cases/dashboard" "200" "$(status "$(req GET '/v1/leakage-cases/dashboard' '' "${AUTH[@]}")")"
check "GET /v1/leakage-cases/{id} (seeded)" "200" "$(status "$(req GET "/v1/leakage-cases/$SEED_LEAKAGE" '' "${AUTH[@]}")")"
check "POST /v1/leakage-cases/{id}/investigate" "200|409|422" \
  "$(status "$(req POST "/v1/leakage-cases/$SEED_LEAKAGE/investigate" '{"assigned_to":"ra@acme.com"}' "${AUTH[@]}")")"

# ── Assurance rules ──────────────────────────────────────────────────────────
check "POST /v1/assurance-rules (create)" "200|201" \
  "$(status "$(req POST '/v1/assurance-rules' '{"name":"Smoke Rule","rule_type":"THRESHOLD","config_json":"{\"max\":5}","applicable_run_type":"FULL_CHAIN"}' "${AUTH[@]}")")"
check "GET /v1/assurance-rules (list)" "200" "$(status "$(req GET '/v1/assurance-rules' '' "${AUTH[@]}")")"
check "GET /v1/assurance-rules/active" "200" "$(status "$(req GET '/v1/assurance-rules/active' '' "${AUTH[@]}")")"
check "GET /v1/assurance-rules/{id} (seeded)" "200" "$(status "$(req GET "/v1/assurance-rules/$SEED_RULE" '' "${AUTH[@]}")")"
check "POST /v1/assurance-rules/{id}/disable" "200|409|422" \
  "$(status "$(req POST "/v1/assurance-rules/$SEED_RULE/disable" '{}' "${AUTH[@]}")")"

# Negative
check "POST /v1/reconciliation-runs (bad json => 400)" "400" "$(status "$(req POST '/v1/reconciliation-runs' '{not-json' "${AUTH[@]}")")"

echo
printf '%-6s %-52s %-8s %-12s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..104})${RST}"
for row in "${RESULTS[@]}"; do IFS='|' read -r r n a e note <<< "$row"; printf '%-15s %-52s %-8s %-12s %s\n' "$r" "$n" "$a" "$e" "$note"; done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else echo "${RED}x $FAIL of $TOTAL failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1; fi
