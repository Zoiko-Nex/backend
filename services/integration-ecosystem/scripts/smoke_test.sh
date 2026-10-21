#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# integration-ecosystem — API smoke test
#
# Hits every HTTP endpoint once and prints a PASS/FAIL table.
#
# Usage:
#   ./scripts/smoke_test.sh
#   BASE_URL=http://localhost:8097 IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# AUTH MODEL (federation): this service verifies RS256 JWTs issued by
# identity-tenancy against its JWKS. Start it with
# IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks. The token's tenant (ten_1a2b…)
# normalizes to the seed tenant (1a2b…).
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8097}"
IDENTITY_URL="${IDENTITY_URL:-http://localhost:8080}"

SEED_CONNECTOR='c1000000-0000-4000-8000-000000000001'   # Stripe, ACTIVE
SEED_DRAFT_CONNECTOR='c1000000-0000-4000-8000-000000000003' # Onfido, DRAFT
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
# Registration is idempotent by key (a retry must not leave a second DRAFT
# connector), so every create sends a fresh one.
idem()   { printf 'Idempotency-Key: smoke-%s-%s' "$$" "$RANDOM$RANDOM"; }

echo "${DIM}── integration-ecosystem smoke test ──────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Identity: $IDENTITY_URL${RST}"
echo

if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/health"; then
  echo "${RED}Server not reachable at $BASE_URL.${RST}"
  echo "Start it:  cd services/integration-ecosystem && IDENTITY_JWKS_URL=$IDENTITY_URL/oauth/v1/jwks go run ./cmd/server"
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
check "GET /v1/connectors (no token => 401)" "401" "$(status "$(req GET '/v1/connectors')")"
check "POST /v1/connectors (no token => 401)" "401" "$(status "$(req POST '/v1/connectors' '{}')")"

# ── 4. Connector lifecycle (fresh connector, deterministic) ─────────────────────
REG_RAW="$(req POST '/v1/connectors' '{"connector_name":"Smoke Analytics","connector_type":"ANALYTICS","provider_name":"smoke.test","auth_type":"API_KEY","vault_credential_path":"secret/smoke/key"}' "${AUTH[@]}" -H "$(idem)")"
check "POST /v1/connectors (register)" "201" "$(status "$REG_RAW")"
CONN="$(field "$(body "$REG_RAW")" connector_id)"; [ -n "$CONN" ] || CONN="$SEED_DRAFT_CONNECTOR"

check "POST /v1/connectors (bad type => 422)" "422" \
  "$(status "$(req POST '/v1/connectors' '{"connector_name":"X","connector_type":"NONSENSE","provider_name":"p","auth_type":"API_KEY","vault_credential_path":"secret/x"}' "${AUTH[@]}" -H "$(idem)")")"
check "GET /v1/connectors (list)"        "200" "$(status "$(req GET '/v1/connectors' '' "${AUTH[@]}")")"
check "GET /v1/connectors/{id} (seeded)" "200" "$(status "$(req GET "/v1/connectors/$SEED_CONNECTOR" '' "${AUTH[@]}")")"
check "GET /v1/connectors/{id} (404)"    "404" "$(status "$(req GET "/v1/connectors/$ZERO_UUID" '' "${AUTH[@]}")")"
check "POST activate (DRAFT => 200)"     "200" "$(status "$(req POST "/v1/connectors/$CONN/activate" '' "${AUTH[@]}")")"
check "POST suspend (ACTIVE => 200)"     "200" "$(status "$(req POST "/v1/connectors/$CONN/suspend" '{"reason":"smoke"}' "${AUTH[@]}")")"
check "POST retire (SUSPENDED => 200)"   "200" "$(status "$(req POST "/v1/connectors/$CONN/retire" '' "${AUTH[@]}")")"
check "POST activate (RETIRED => 422)"   "422" "$(status "$(req POST "/v1/connectors/$CONN/activate" '' "${AUTH[@]}")")"

# ── 5. DLQ ───────────────────────────────────────────────────────────────────────
DLQ_RAW="$(req POST '/v1/dlq' '{"connector_id":"'"$SEED_CONNECTOR"'","event_type":"SmokeEvent","payload_json":"{\"k\":\"v\"}","failure_reason":"smoke failure"}' "${AUTH[@]}")"
check "POST /v1/dlq (enqueue)" "201" "$(status "$DLQ_RAW")"
DLQ="$(field "$(body "$DLQ_RAW")" dlq_id)"; [ -n "$DLQ" ] || DLQ="$ZERO_UUID"

check "GET /v1/dlq (list)"            "200" "$(status "$(req GET '/v1/dlq' '' "${AUTH[@]}")")"
check "GET /v1/dlq/{id}"              "200" "$(status "$(req GET "/v1/dlq/$DLQ" '' "${AUTH[@]}")")"
check "GET /v1/dlq/{id} (404)"        "404" "$(status "$(req GET "/v1/dlq/$ZERO_UUID" '' "${AUTH[@]}")")"
check "POST reprocess (PENDING => 200)" "200" "$(status "$(req POST "/v1/dlq/$DLQ/reprocess" '' "${AUTH[@]}")")"
check "POST reprocess again (422)"      "422" "$(status "$(req POST "/v1/dlq/$DLQ/reprocess" '' "${AUTH[@]}")")"

DLQ2_RAW="$(req POST '/v1/dlq' '{"connector_id":"'"$SEED_CONNECTOR"'","event_type":"SmokeEvent2","payload_json":"{}","failure_reason":"smoke writeoff"}' "${AUTH[@]}")"
DLQ2="$(field "$(body "$DLQ2_RAW")" dlq_id)"; [ -n "$DLQ2" ] || DLQ2="$ZERO_UUID"
check "POST write-off (PENDING => 200)" "200" "$(status "$(req POST "/v1/dlq/$DLQ2/write-off" '' "${AUTH[@]}")")"

# ── 6. Negative: malformed JSON => 400 ──────────────────────────────────────────
check "POST /v1/connectors (bad json => 400)" "400" "$(status "$(req POST '/v1/connectors' '{not-json' "${AUTH[@]}" -H "$(idem)")")"

# ── Report ─────────────────────────────────────────────────────────────────────
echo
printf '%-6s %-42s %-8s %-16s %s\n' "RESULT" "ENDPOINT" "STATUS" "EXPECTED" "NOTE"
printf '%s\n' "${DIM}$(printf '─%.0s' {1..102})${RST}"
for row in "${RESULTS[@]}"; do
  IFS='|' read -r result name actual expected note <<< "$row"
  printf '%-15s %-42s %-8s %-16s %s\n' "$result" "$name" "$actual" "$expected" "$note"
done
echo
TOTAL=$((PASS+FAIL))
if [ "$FAIL" -eq 0 ]; then
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"; exit 0
else
  echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"; exit 1
fi
