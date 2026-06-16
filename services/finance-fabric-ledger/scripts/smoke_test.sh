#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# finance-fabric-ledger — API smoke test
#
# Hits every HTTP endpoint exposed by the REST gateway and prints a PASS/FAIL
# table. Exits non-zero if any check fails.
#
# Usage:
#   ./scripts/smoke_test.sh                  # tests http://localhost:8086
#   BASE_URL=http://localhost:8086 ./scripts/smoke_test.sh
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8086}"
TENANT_ID="${TENANT_ID:-1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d}"

if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; DIM=""; RST=""
fi

PASS=0; FAIL=0; RESULTS=()

check() {
  local name="$1" expect="$2" actual="$3" note="${4:-}"
  if [[ "$actual" =~ ^($expect)$ ]]; then
    PASS=$((PASS+1))
    RESULTS+=("${GREEN}PASS${RST}|$name|$actual|expected $expect|$note")
  else
    FAIL=$((FAIL+1))
    RESULTS+=("${RED}FAIL${RST}|$name|$actual|expected $expect|$note")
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

echo "${DIM}── finance-fabric-ledger smoke test ──────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Tenant: $TENANT_ID${RST}"
echo

# liveness check
if ! curl -s -o /dev/null --max-time 5 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL${RST}"
  exit 2
fi

TEN=(-H "X-Tenant-ID: $TENANT_ID")
COR=(-H "X-Correlation-ID: $(uuidgen 2>/dev/null || echo 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee')")
SRC_ID="$(uuidgen 2>/dev/null || echo 'f47ac10b-58cc-4372-a567-0e02b2c3d479')"

# ── 1. Health ─────────────────────────────────────────────────────────────────
check "GET /health" "200" "$(status "$(req GET '/health')")"

# ── 2. POST journal-entries — missing tenant → 400 ───────────────────────────
check "POST /v1/journal-entries (no tenant → 400)" "400" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"'"$SRC_ID"'","currency_code":"USD","lines":[]}')")"

# ── 3. POST journal-entries — fewer than 2 lines → 400 ───────────────────────
check "POST /v1/journal-entries (< 2 lines → 400)" "400" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"'"$SRC_ID"'","currency_code":"USD","lines":[{"account_code":"AR","account_name":"Accounts Receivable","debit_credit":"D","amount_minor_units":10000,"currency_code":"USD"}]}' "${TEN[@]}" "${COR[@]}")")"

# ── 4. POST journal-entries — imbalanced → 422 ───────────────────────────────
check "POST /v1/journal-entries (imbalanced → 422)" "422" \
  "$(status "$(req POST '/v1/journal-entries' '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"'"$SRC_ID"'","currency_code":"USD","lines":[{"account_code":"AR","account_name":"Accounts Receivable","debit_credit":"D","amount_minor_units":10000,"currency_code":"USD"},{"account_code":"Revenue","account_name":"Revenue","debit_credit":"C","amount_minor_units":9000,"currency_code":"USD"}]}' "${TEN[@]}" "${COR[@]}")")"

# ── 5. POST journal-entries — missing required fields → 400 ──────────────────
check "POST /v1/journal-entries (missing fields → 400)" "400" \
  "$(status "$(req POST '/v1/journal-entries' '{"lines":[]}' "${TEN[@]}" "${COR[@]}")")"

# ── 6. POST journal-entries — valid balanced INVOICE → 201 ───────────────────
INVOICE_RAW="$(req POST '/v1/journal-entries' \
  '{"entry_type":"INVOICE","source_aggregate_type":"Invoice","source_aggregate_id":"'"$SRC_ID"'","currency_code":"USD","description":"Test invoice","ledger_period":"2026-06","lines":[{"account_code":"AR","account_name":"Accounts Receivable","debit_credit":"D","amount_minor_units":12000,"currency_code":"USD"},{"account_code":"Revenue","account_name":"Revenue","debit_credit":"C","amount_minor_units":10000,"currency_code":"USD"},{"account_code":"Tax-Payable","account_name":"Tax Payable","debit_credit":"C","amount_minor_units":2000,"currency_code":"USD"}]}' \
  "${TEN[@]}" "${COR[@]}")"
check "POST /v1/journal-entries (valid INVOICE → 201)" "201" "$(status "$INVOICE_RAW")" "balanced 3-line entry"
ENTRY_ID="$(body "$INVOICE_RAW" | grep -o '"journal_entry_id":"[^"]*"' | sed 's/.*:"//;s/"$//')"

# ── 7. POST journal-entries — valid balanced PAYMENT → 201 ───────────────────
PAYMENT_RAW="$(req POST '/v1/journal-entries' \
  '{"entry_type":"PAYMENT","source_aggregate_type":"Payment","source_aggregate_id":"'"$(uuidgen 2>/dev/null || echo 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11')"'","currency_code":"USD","description":"Customer payment","ledger_period":"2026-06","lines":[{"account_code":"Cash","account_name":"Cash","debit_credit":"D","amount_minor_units":12000,"currency_code":"USD"},{"account_code":"AR","account_name":"Accounts Receivable","debit_credit":"C","amount_minor_units":12000,"currency_code":"USD"}]}' \
  "${TEN[@]}" "${COR[@]}")"
check "POST /v1/journal-entries (valid PAYMENT → 201)" "201" "$(status "$PAYMENT_RAW")" "balanced 2-line entry"

# ── 8. GET journal-entries — list all → 200 ──────────────────────────────────
check "GET /v1/journal-entries (list → 200)" "200" \
  "$(status "$(req GET '/v1/journal-entries' '' "${TEN[@]}")")"

# ── 9. GET journal-entries — filtered by ledger_period → 200 ─────────────────
check "GET /v1/journal-entries?ledger_period=2026-06" "200" \
  "$(status "$(req GET '/v1/journal-entries?ledger_period=2026-06' '' "${TEN[@]}")")"

# ── 10. GET journal-entries/{id} — found → 200 ───────────────────────────────
if [ -n "$ENTRY_ID" ]; then
  check "GET /v1/journal-entries/{id} (found → 200)" "200" \
    "$(status "$(req GET "/v1/journal-entries/$ENTRY_ID" '' "${TEN[@]}")")" "with lines"
else
  check "GET /v1/journal-entries/{id} (found → 200)" "201" "000" "ENTRY_ID not captured"
fi

# ── 11. GET journal-entries/{id} — not found → 404 ───────────────────────────
check "GET /v1/journal-entries/{id} (not found → 404)" "404" \
  "$(status "$(req GET '/v1/journal-entries/00000000-0000-4000-8000-000000000000' '' "${TEN[@]}")")"

# ── 12. POST reversal — valid → 201 ──────────────────────────────────────────
if [ -n "$ENTRY_ID" ]; then
  REV_RAW="$(req POST "/v1/journal-entries/$ENTRY_ID/reversal" \
    '{"causation_id":"smoke-test","created_by":"smoke_tester"}' \
    "${TEN[@]}" "${COR[@]}")"
  check "POST /v1/journal-entries/{id}/reversal (→ 201)" "201" "$(status "$REV_RAW")" "reversal entry"
  REV_ID="$(body "$REV_RAW" | grep -o '"journal_entry_id":"[^"]*"' | sed 's/.*:"//;s/"$//')"
else
  check "POST /v1/journal-entries/{id}/reversal (→ 201)" "201" "000" "ENTRY_ID not captured"
  REV_ID=""
fi

# ── 13. POST reversal of reversal → 422 ──────────────────────────────────────
if [ -n "$REV_ID" ]; then
  check "POST reversal-of-reversal (→ 422)" "422" \
    "$(status "$(req POST "/v1/journal-entries/$REV_ID/reversal" '{}' "${TEN[@]}" "${COR[@]}")")" "cannot reverse a reversal"
else
  check "POST reversal-of-reversal (→ 422)" "422" "000" "REV_ID not captured"
fi

# ── 14. GET ledger-lines — missing account_code → 400 ────────────────────────
check "GET /v1/ledger-lines (no account_code → 400)" "400" \
  "$(status "$(req GET '/v1/ledger-lines' '' "${TEN[@]}")")"

# ── 15. GET ledger-lines — AR account → 200 ──────────────────────────────────
check "GET /v1/ledger-lines?account_code=AR (→ 200)" "200" \
  "$(status "$(req GET '/v1/ledger-lines?account_code=AR' '' "${TEN[@]}")")" "with balance summary"

# ── 16. GET ledger-lines — Revenue account with period filter → 200 ──────────
check "GET /v1/ledger-lines?account_code=Revenue&ledger_period=2026-06" "200" \
  "$(status "$(req GET '/v1/ledger-lines?account_code=Revenue&ledger_period=2026-06' '' "${TEN[@]}")")"

# ── 17. GET ledger-lines — no tenant → 400 ───────────────────────────────────
check "GET /v1/ledger-lines (no tenant → 400)" "400" \
  "$(status "$(req GET '/v1/ledger-lines?account_code=AR')")"

# ── Report ────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-50s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..110})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-50s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done

echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"
  exit 0
else
  echo "${RED}✘ $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"
  exit 1
fi
