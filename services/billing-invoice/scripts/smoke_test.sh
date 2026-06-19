#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# billing-invoice — API smoke test
#
# Hits every HTTP endpoint once and prints a PASS/FAIL table. Exits non-zero if
# any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8092 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH MODEL (federation): billing-invoice verifies RS256 JWTs issued by
# identity-tenancy against its JWKS. Start the service with
# IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks. The token's tenant (ten_1a2b…)
# normalizes to the seed tenant (1a2b…).
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8092}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_ISSUED_INVOICE='in000001-0000-4000-8000-000000000001'
SEED_ACCOUNT='ac000001-0000-4000-8000-000000000001'
SEED_CUSTOMER='cc000001-0000-4000-8000-000000000001'
ZERO_UUID='00000000-0000-4000-8000-000000000000'

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; DIM=""; RST=""
fi

PASS=0; FAIL=0; RESULTS=()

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
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}
status() { printf '%s' "$1" | tail -n1; }
body()   { printf '%s' "$1" | sed '$d'; }
field()  { printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -n1 | sed 's/.*:"//;s/"$//'; }

echo "${DIM}── billing-invoice smoke test ────────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"
echo

if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/billing-invoice && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
  exit 2
fi

# ── 1. Docs / health (public) ──────────────────────────────────────────────────
check "GET /health"               "200" "$(status "$(req GET '/health')")"
check "GET /swagger"              "200" "$(status "$(req GET '/swagger')")"
check "GET /swagger/openapi.yaml" "200" "$(status "$(req GET '/swagger/openapi.yaml')")"

# ── 2. Mint admin JWT ───────────────────────────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$IDENTITY_URL/oauth/v1/jwks"; then
  echo "${RED}identity-tenancy not reachable at $IDENTITY_URL — start it first.${RST}"; exit 2
fi
TOKEN_RAW="$(curl -s -w $'\n%{http_code}' -X POST "$IDENTITY_URL/oauth/v1/token" \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
check "POST identity /oauth/v1/token" "200" "$(status "$TOKEN_RAW")" "token acquired"
AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")

# ── 3. Auth guards ──────────────────────────────────────────────────────────────
check "GET /v1/invoices/{id} (no token => 401)" "401" "$(status "$(req GET "/v1/invoices/$SEED_ISSUED_INVOICE")")"
check "POST /v1/invoices (no token => 401)"      "401" "$(status "$(req POST '/v1/invoices' '{}')")"

# ── 4. Invoice lifecycle (fresh invoice, deterministic) ─────────────────────────
INV_RAW="$(req POST '/v1/invoices' '{"account_id":"'"$SEED_ACCOUNT"'","customer_id":"'"$SEED_CUSTOMER"'","currency_code":"USD"}' "${AUTH[@]}")"
check "POST /v1/invoices (create draft)" "201" "$(status "$INV_RAW")"
INV="$(field "$(body "$INV_RAW")" InvoiceID)"; [ -n "$INV" ] || INV="$SEED_ISSUED_INVOICE"

check "GET /v1/invoices (list)"        "200" "$(status "$(req GET '/v1/invoices?limit=10' '' "${AUTH[@]}")")"
check "GET /v1/invoices/{id} (seeded)" "200" "$(status "$(req GET "/v1/invoices/$SEED_ISSUED_INVOICE" '' "${AUTH[@]}")")"
check "GET /v1/invoices/{id} (404)"    "404" "$(status "$(req GET "/v1/invoices/$ZERO_UUID" '' "${AUTH[@]}")")"
check "POST line-item (draft)"         "201" \
  "$(status "$(req POST "/v1/invoices/$INV/line-items" '{"line_description":"Plan","unit_amount_minor_units":40000,"tax_amount_minor_units":4000}' "${AUTH[@]}")")"
check "POST issue"                     "200" "$(status "$(req POST "/v1/invoices/$INV/issue" '{}' "${AUTH[@]}")")"
check "POST line-item (ISSUED => 422)" "422" \
  "$(status "$(req POST "/v1/invoices/$INV/line-items" '{"line_description":"late","unit_amount_minor_units":100}' "${AUTH[@]}")")"

# ── 5. Credit / debit notes (invoice now ISSUED) ────────────────────────────────
check "POST credit-note"            "201" \
  "$(status "$(req POST "/v1/invoices/$INV/credit-notes" '{"reason_code":"GOODWILL","amount_minor_units":1000,"tax_minor_units":100}' "${AUTH[@]}")")"
check "GET credit-notes (list)"     "200" "$(status "$(req GET "/v1/invoices/$INV/credit-notes" '' "${AUTH[@]}")")"
check "POST debit-note"             "201" \
  "$(status "$(req POST "/v1/invoices/$INV/debit-notes" '{"reason_code":"UNDERBILL","amount_minor_units":500}' "${AUTH[@]}")")"
check "GET debit-notes (list)"      "200" "$(status "$(req GET "/v1/invoices/$INV/debit-notes" '' "${AUTH[@]}")")"

# Credit note on a DRAFT invoice must be rejected (ErrInvoiceNotIssued => 422).
DRAFT_RAW="$(req POST '/v1/invoices' '{"account_id":"'"$SEED_ACCOUNT"'","customer_id":"'"$SEED_CUSTOMER"'","currency_code":"USD"}' "${AUTH[@]}")"
DRAFT="$(field "$(body "$DRAFT_RAW")" InvoiceID)"; [ -n "$DRAFT" ] || DRAFT="$ZERO_UUID"
check "POST credit-note on DRAFT (422)" "422" \
  "$(status "$(req POST "/v1/invoices/$DRAFT/credit-notes" '{"reason_code":"X","amount_minor_units":10}' "${AUTH[@]}")")"
check "POST cancel (DRAFT => 200)"      "200" "$(status "$(req POST "/v1/invoices/$DRAFT/cancel" '{"reason":"smoke"}' "${AUTH[@]}")")"
check "POST cancel again (422)"         "422" "$(status "$(req POST "/v1/invoices/$DRAFT/cancel" '{}' "${AUTH[@]}")")"

# ── 6. Bill cycles ───────────────────────────────────────────────────────────────
BC_RAW="$(req POST '/v1/bill-cycles' '{"account_id":"'"$SEED_ACCOUNT"'","customer_id":"'"$SEED_CUSTOMER"'","cycle_type":"MONTHLY"}' "${AUTH[@]}")"
check "POST /v1/bill-cycles (open)" "201" "$(status "$BC_RAW")"
BC="$(field "$(body "$BC_RAW")" BillCycleID)"; [ -n "$BC" ] || BC="$ZERO_UUID"
check "GET /v1/bill-cycles (list)"  "200" "$(status "$(req GET '/v1/bill-cycles?limit=10' '' "${AUTH[@]}")")"
check "GET /v1/bill-cycles/{id}"    "200" "$(status "$(req GET "/v1/bill-cycles/$BC" '' "${AUTH[@]}")")"
check "POST close (OPEN => 200)"    "200" "$(status "$(req POST "/v1/bill-cycles/$BC/close" '' "${AUTH[@]}")")"
check "POST close again (422)"      "422" "$(status "$(req POST "/v1/bill-cycles/$BC/close" '' "${AUTH[@]}")")"

# ── 7. Negative: malformed JSON => 400 ──────────────────────────────────────────
check "POST /v1/invoices (bad json => 400)" "400" "$(status "$(req POST '/v1/invoices' '{not-json' "${AUTH[@]}")")"

# ── Report ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-40s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..100})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-40s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else
  echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1
fi
