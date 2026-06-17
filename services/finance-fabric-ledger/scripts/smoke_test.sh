#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# finance-fabric-ledger — API smoke test
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8084 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH: verifies RS256 JWTs from identity-tenancy via JWKS. Start with
#   IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8084}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"
SEED_ENTRY='ce000001-0000-4000-8000-000000000001'

if [ -t 1 ]; then GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'; else GREEN=""; RED=""; DIM=""; RST=""; fi
PASS=0; FAIL=0; RESULTS=()
check() { local n="$1" e="$2" a="$3" note="${4:-}"; if [[ "$a" =~ ^($e)$ ]]; then PASS=$((PASS+1)); RESULTS+=("${GREEN}PASS${RST}|$n|$a|exp $e|$note"); else FAIL=$((FAIL+1)); RESULTS+=("${RED}FAIL${RST}|$n|$a|exp $e|$note"); fi; }
req() { local m="$1" p="$2" d="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$d" ]; then curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" -H 'Content-Type: application/json' "$@" -d "$d"
  else curl -s -w $'\n%{http_code}' -X "$m" "$BASE_URL$p" "$@"; fi; }
status() { printf '%s' "$1" | tail -n1; }
body() { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── finance-fabric-ledger smoke test ──────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"; echo

if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/finance-fabric-ledger && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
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
check "GET /v1/journal-entries (no token => 401)" "401" "$(status "$(req GET '/v1/journal-entries')")"
check "POST /v1/journal-entries (no token => 401)" "401" "$(status "$(req POST '/v1/journal-entries' '{}')")"

# Post a balanced journal entry (debits == credits).
check "POST /v1/journal-entries (balanced)" "200|201" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"b11c0099-0000-4000-8000-000000000099","currency_code":"USD","ledger_period":"2026-06","description":"smoke invoice","lines":[{"account_code":"1100","account_name":"Accounts Receivable","debit_credit":"D","amount_minor_units":3300,"currency_code":"USD"},{"account_code":"4000","account_name":"Service Revenue","debit_credit":"C","amount_minor_units":3300,"currency_code":"USD"}]}' "${AUTH[@]}")")"
# Unbalanced entry must be rejected (debit != credit) — 400 or 422.
check "POST /v1/journal-entries (unbalanced => 400|422)" "400|422" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"b11c0098-0000-4000-8000-000000000098","currency_code":"USD","lines":[{"account_code":"1100","account_name":"AR","debit_credit":"D","amount_minor_units":5000,"currency_code":"USD"},{"account_code":"4000","account_name":"Rev","debit_credit":"C","amount_minor_units":1,"currency_code":"USD"}]}' "${AUTH[@]}")")"
# Too few lines => 400.
check "POST /v1/journal-entries (one line => 400)" "400" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"ADJUSTMENT","source_aggregate_type":"X","source_aggregate_id":"b11c0097-0000-4000-8000-000000000097","currency_code":"USD","lines":[{"account_code":"1100","account_name":"AR","debit_credit":"D","amount_minor_units":100,"currency_code":"USD"}]}' "${AUTH[@]}")")"

check "GET /v1/journal-entries (list)" "200" "$(status "$(req GET '/v1/journal-entries' '' "${AUTH[@]}")")"
check "GET /v1/journal-entries/{id} (seeded)" "200" "$(status "$(req GET "/v1/journal-entries/$SEED_ENTRY" '' "${AUTH[@]}")")"
check "GET /v1/journal-entries/{id} (404)" "404" "$(status "$(req GET '/v1/journal-entries/00000000-0000-4000-8000-000000000000' '' "${AUTH[@]}")")"
check "POST /v1/journal-entries/{id}/reversal" "200|201|409|422" \
  "$(status "$(req POST "/v1/journal-entries/$SEED_ENTRY/reversal" '{"reason":"smoke reversal"}' "${AUTH[@]}")")"
check "GET /v1/ledger-lines?account_code=1100" "200" "$(status "$(req GET '/v1/ledger-lines?account_code=1100' '' "${AUTH[@]}")")"

# Negative
check "POST /v1/journal-entries (bad json => 400)" "400" "$(status "$(req POST '/v1/journal-entries' '{not-json' "${AUTH[@]}")")"

echo
printf '%-6s %-50s %-8s %-14s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..104})${RST}"
for row in "${RESULTS[@]}"; do IFS='|' read -r r n a e note <<< "$row"; printf '%-15s %-50s %-8s %-14s %s\n' "$r" "$n" "$a" "$e" "$note"; done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else echo "${RED}x $FAIL of $TOTAL failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1; fi
