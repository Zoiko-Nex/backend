#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# fraud-risk — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8090 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH: verifies RS256 JWTs from identity-tenancy via JWKS. Start with
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8090}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_OPEN_CASE='fc110001-0000-4000-8000-000000000001'
SEED_INVESTIGATING_CASE='fc110002-0000-4000-8000-000000000002'
SEED_RESOLVED_CASE='fc110003-0000-4000-8000-000000000003'
SEED_SIGNAL='rs110001-0000-4000-8000-000000000001'
SEED_RULE='fr110001-0000-4000-8000-000000000001'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── fraud-risk smoke test ───────────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

# ── Health (public) ──────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/fraud-risk && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── Get a token from identity-tenancy ────────────────────────────────────────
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

# ── Auth guards ───────────────────────────────────────────────────────────────
check "GET /v1/fraud-cases (no token => 401)"  "401" "$(status "$(req GET '/v1/fraud-cases')")"
check "POST /v1/risk-signals (no token => 401)" "401" "$(status "$(req POST '/v1/risk-signals' '{}')")"

# ── Fraud cases ───────────────────────────────────────────────────────────────
check "POST /v1/fraud-cases (open)" "200|201" \
  "$(status "$(req POST '/v1/fraud-cases' \
    '{"case_type":"IDENTITY_FRAUD","description":"smoke test case","risk_score":60}' \
    "${AUTH[@]}")")"

check "GET /v1/fraud-cases (list)" "200" \
  "$(status "$(req GET '/v1/fraud-cases' '' "${AUTH[@]}")")"

check "GET /v1/fraud-cases/dashboard" "200" \
  "$(status "$(req GET '/v1/fraud-cases/dashboard' '' "${AUTH[@]}")")"

check "GET /v1/fraud-cases/{id} (seeded OPEN)" "200" \
  "$(status "$(req GET "/v1/fraud-cases/$SEED_OPEN_CASE" '' "${AUTH[@]}")")"

check "GET /v1/fraud-cases/{id} (seeded RESOLVED)" "200" \
  "$(status "$(req GET "/v1/fraud-cases/$SEED_RESOLVED_CASE" '' "${AUTH[@]}")")"

check "GET /v1/fraud-cases/{id} (404)" "404" \
  "$(status "$(req GET '/v1/fraud-cases/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"

check "GET /v1/fraud-cases/{id}/signals (seeded)" "200" \
  "$(status "$(req GET "/v1/fraud-cases/$SEED_OPEN_CASE/signals" '' "${AUTH[@]}")")"

check "POST /v1/fraud-cases/{id}/investigate (OPEN→INVESTIGATING)" "200|409|422" \
  "$(status "$(req POST "/v1/fraud-cases/$SEED_OPEN_CASE/investigate" \
    '{"assigned_to":"analyst@acme.com","updated_by":"smoke-test"}' \
    "${AUTH[@]}")")"

check "POST /v1/fraud-cases/{id}/escalate (INVESTIGATING)" "200|409|422" \
  "$(status "$(req POST "/v1/fraud-cases/$SEED_INVESTIGATING_CASE/escalate" \
    '{"reason":"escalating to senior team","updated_by":"smoke-test"}' \
    "${AUTH[@]}")")"

# ── Risk signals ──────────────────────────────────────────────────────────────
check "POST /v1/risk-signals (ingest)" "200|201" \
  "$(status "$(req POST '/v1/risk-signals' \
    "{\"fraud_case_id\":\"$SEED_OPEN_CASE\",\"signal_source\":\"VELOCITY_CHECK\",\"signal_type\":\"RAPID_PORT_OUT\",\"signal_score\":80,\"raw_signal\":{\"count\":3,\"window\":60}}" \
    "${AUTH[@]}")")"

check "GET /v1/risk-signals (list)" "200" \
  "$(status "$(req GET '/v1/risk-signals' '' "${AUTH[@]}")")"

# ── Fraud rules ───────────────────────────────────────────────────────────────
check "POST /v1/fraud-rules (create)" "200|201" \
  "$(status "$(req POST '/v1/fraud-rules' \
    '{"name":"Smoke Rule","rule_type":"THRESHOLD","config_json":"{\"max\":5}","output_type":"RISK_SCORE","output_score":50}' \
    "${AUTH[@]}")")"

check "GET /v1/fraud-rules (list)" "200" \
  "$(status "$(req GET '/v1/fraud-rules' '' "${AUTH[@]}")")"

check "GET /v1/fraud-rules/active" "200" \
  "$(status "$(req GET '/v1/fraud-rules/active' '' "${AUTH[@]}")")"

check "GET /v1/fraud-rules/{id} (seeded ACTIVE)" "200" \
  "$(status "$(req GET "/v1/fraud-rules/$SEED_RULE" '' "${AUTH[@]}")")"

check "POST /v1/fraud-rules/{id}/disable (ACTIVE→DISABLED)" "200|409|422" \
  "$(status "$(req POST "/v1/fraud-rules/$SEED_RULE/disable" \
    '{"updated_by":"smoke-test"}' "${AUTH[@]}")")"

# ── Negative cases ────────────────────────────────────────────────────────────
check "POST /v1/fraud-cases (bad json => 400)" "400" \
  "$(status "$(req POST '/v1/fraud-cases' '{not-json' "${AUTH[@]}")")"

check "POST /v1/fraud-cases/{id}/resolve on RESOLVED (=> 409)" "409|422" \
  "$(status "$(req POST "/v1/fraud-cases/$SEED_RESOLVED_CASE/resolve" \
    '{"resolution_notes":"already done","updated_by":"smoke-test"}' \
    "${AUTH[@]}")")"

# ── Summary ───────────────────────────────────────────────────────────────────
echo
printf '%-6s %-60s %-8s %-12s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..110})${RST}"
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
