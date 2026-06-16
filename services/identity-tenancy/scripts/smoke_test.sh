#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# identity-tenancy — API smoke test
#
# Hits EVERY HTTP endpoint exposed by the REST gateway once and prints a
# PASS/FAIL table. Exits non-zero if any endpoint fails its expected status.
#
# Usage:
#   ./scripts/smoke_test.sh                 # tests http://localhost:8080
#   BASE_URL=http://localhost:8080 ./scripts/smoke_test.sh
#
# Requirements: bash, curl. (No jq required — uses grep/sed for token extraction.)
#
# How auth works here: the service generates its RS256 signing key fresh at
# startup, so we cannot pre-mint a JWT. Instead we obtain a fully-valid admin
# token at runtime from POST /oauth/v1/token (grant_type=authorization_code),
# which has no DB dependency and returns a token with role_tenant_admin — that
# role satisfies every RequireScope() check in middleware.go.
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"

# A valid UUID is required for X-Tenant-ID because ListUsers casts it to ::uuid.
TENANT_ID="${TENANT_ID:-1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d}"
BRAND_ID="${BRAND_ID:-brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c}"

# ── colors (disabled if not a TTY) ───────────────────────────────────────────
if [ -t 1 ]; then
  GREEN=$'\e[32m'; RED=$'\e[31m'; YEL=$'\e[33m'; DIM=$'\e[2m'; RST=$'\e[0m'
else
  GREEN=""; RED=""; YEL=""; DIM=""; RST=""
fi

PASS=0
FAIL=0
RESULTS=()

# check <name> <expected-status-regex> <actual-status> [note]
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

# req METHOD PATH [data] [extra curl args...]
# Prints the HTTP status code on the FIRST line, then the response body.
# (We can't use a global like $BODY because callers use $(req ...), which runs
#  in a subshell — variable assignments there don't reach the parent shell.)
req() {
  local method="$1" path="$2" data="${3:-}"; shift; shift; [ $# -gt 0 ] && shift || true
  if [ -n "$data" ]; then
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" \
      -H 'Content-Type: application/json' "$@" -d "$data"
  else
    curl -s -w $'\n%{http_code}' -X "$method" "$BASE_URL$path" "$@"
  fi
}

# status <raw>  → last line (the %{http_code} we appended)
status() { printf '%s' "$1" | tail -n1; }
# body <raw>    → everything except the last line
body()   { printf '%s' "$1" | sed '$d'; }

echo "${DIM}── identity-tenancy smoke test ───────────────────────────────${RST}"
echo "${DIM}Target: $BASE_URL  Tenant: $TENANT_ID${RST}"
echo

# ── 0. Liveness: is the server even up? ──────────────────────────────────────
if ! curl -s -o /dev/null --max-time 3 "$BASE_URL/.well-known/openid-configuration"; then
  echo "${RED}Server is not reachable at $BASE_URL.${RST}"
  echo "Start it first:  cd services/identity-tenancy && go run ./cmd/server"
  exit 2
fi

# ── 1. Docs / discovery (public) ─────────────────────────────────────────────
check "GET /swagger"                          "200"     "$(status "$(req GET '/swagger')")"
check "GET /swagger/openapi.yaml"             "200"     "$(status "$(req GET '/swagger/openapi.yaml')")"
check "GET /.well-known/openid-configuration" "200"     "$(status "$(req GET '/.well-known/openid-configuration')")"
check "GET /oauth/v1/jwks"                    "200"     "$(status "$(req GET '/oauth/v1/jwks')")"

# ── 2. OAuth authorize (302 redirect with code) ──────────────────────────────
check "GET /oauth/v1/authorize"               "302"     "$(status "$(req GET '/oauth/v1/authorize?redirect_uri=https://app.example.com/cb&state=xyz')")"
check "GET /oauth/v1/authorize (no redirect)" "400"     "$(status "$(req GET '/oauth/v1/authorize')")"

# ── 3. Mint an admin JWT via OAuth token exchange (deterministic, no DB) ──────
TOKEN_RAW="$(req POST '/oauth/v1/token' '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}')"
ACCESS_TOKEN="$(body "$TOKEN_RAW" | grep -o '"access_token":"[^"]*"' | sed 's/.*:"//;s/"$//')"
if [ -n "$ACCESS_TOKEN" ]; then
  check "POST /oauth/v1/token (auth_code)"    "200"     "$(status "$TOKEN_RAW")" "token acquired"
else
  check "POST /oauth/v1/token (auth_code)"    "200"     "$(status "$TOKEN_RAW")" "${RED}NO TOKEN — protected tests will fail${RST}"
fi
check "POST /oauth/v1/token (bad grant)"      "400"     "$(status "$(req POST '/oauth/v1/token' '{"grant_type":"telepathy"}')")"

AUTH=(-H "Authorization: Bearer $ACCESS_TOKEN")
TEN=(-H "X-Tenant-ID: $TENANT_ID" -H "X-Brand-ID: $BRAND_ID")

# ── 4. Auth / session (public) ───────────────────────────────────────────────
# Strict: requires the seed (seed/seed.sql) to be applied.
#   admin@acme.com / SecurePassword123  → direct login (no MFA) → 200
#   engineer@acme.com                   → MFA-gated            → 401 MFA_REQUIRED
check "POST /v1/sessions (login OK)"          "200" \
  "$(status "$(req POST '/v1/sessions' '{"email":"admin@acme.com","password":"SecurePassword123"}' "${TEN[@]}")")"
check "POST /v1/sessions (wrong password)"    "401" \
  "$(status "$(req POST '/v1/sessions' '{"email":"admin@acme.com","password":"wrong-password"}' "${TEN[@]}")")"
check "POST /v1/sessions (MFA challenge)"     "401" \
  "$(status "$(req POST '/v1/sessions' '{"email":"engineer@acme.com","password":"SecurePassword123"}' "${TEN[@]}")")"
check "POST /v1/sessions (login, no tenant)"  "400" \
  "$(status "$(req POST '/v1/sessions' '{"email":"a@b.com","password":"x"}')")"
check "POST /v1/sessions/mfa (good code)"     "200" \
  "$(status "$(req POST '/v1/sessions/mfa' '{"step_up_token":"sut_x","mfa_code":"123456"}')")"
check "POST /v1/sessions/mfa (bad code)"      "401" \
  "$(status "$(req POST '/v1/sessions/mfa' '{"step_up_token":"sut_x","mfa_code":"000000"}')")"
check "POST /v1/sessions/refresh (bad token)" "401|500" \
  "$(status "$(req POST '/v1/sessions/refresh' '{"refresh_token":"ref_does_not_exist"}')")"

# ── 5. Auth guards: protected routes must reject missing token ───────────────
check "GET /v1/users (no token => 401)"       "401" \
  "$(status "$(req GET '/v1/users' '' "${TEN[@]}")")"
check "POST /v1/tenants (no token => 401)"    "401" \
  "$(status "$(req POST '/v1/tenants' '{}')")"

# ── 6. Protected routes WITH admin token (strict: real success codes) ────────
# A unique suffix avoids unique-constraint clashes on repeated runs.
SFX="$(date +%H%M%S 2>/dev/null || echo run)$$"
SEED_GROUP_ID='33333333-3333-4333-8333-333333333333'
SEED_USER_ID='9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d'

check "POST /v1/tenants (provision)"          "201" \
  "$(status "$(req POST '/v1/tenants' '{"name":"SmokeCo '"$SFX"'","domain_suffix":"smoke'"$SFX"'.zoikonex.com","brand_name":"Smoke Brand","brand_code":"smoke-'"$SFX"'"}' "${AUTH[@]}")")"

check "POST /v1/users (onboard)"              "201" \
  "$(status "$(req POST '/v1/users' '{"email":"new.user'"$SFX"'@acme.com","full_name":"New User","brand_id":"'"$TENANT_ID"'"}' "${AUTH[@]}" "${TEN[@]}")")"

check "GET /v1/users (list)"                  "200" \
  "$(status "$(req GET '/v1/users' '' "${AUTH[@]}" "${TEN[@]}")")"

check "GET /v1/sessions (list)"               "200" \
  "$(status "$(req GET '/v1/sessions' '' "${AUTH[@]}")")"

check "POST /v1/roles (create)"               "201" \
  "$(status "$(req POST '/v1/roles' '{"name":"billing_viewer_'"$SFX"'","description":"Read-only billing"}' "${AUTH[@]}" "${TEN[@]}")")"

check "POST /v1/policies (map)"               "201" \
  "$(status "$(req POST '/v1/policies' '{"subject_id":"'"$TENANT_ID"'","subject_type":"User","rules":[{"effect":"allow","action":"billing:read","resource":"*"}]}' "${AUTH[@]}" "${TEN[@]}")")"

check "POST /v1/groups/{id}/members (seeded)" "200" \
  "$(status "$(req POST "/v1/groups/$SEED_GROUP_ID/members" '{"user_id":"'"$SEED_USER_ID"'"}' "${AUTH[@]}")")"

check "POST /v1/groups/{id}/members (404)"    "404" \
  "$(status "$(req POST '/v1/groups/00000000-0000-4000-8000-000000000000/members' '{"user_id":"'"$SEED_USER_ID"'"}' "${AUTH[@]}")")"

# Form-encoded directly (the token endpoint reads r.FormValue); bypass the
# JSON-defaulting req helper.
CC_CODE="$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/v1/token" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'grant_type=client_credentials' \
  --data-urlencode 'client_id=svc_billing_worker' \
  --data-urlencode 'client_secret=ClientSecret456')"
check "POST /oauth/v1/token (client_creds)"   "200" "$CC_CODE"

# ── 7. Negative: malformed JSON body => 400 ──────────────────────────────────
check "POST /v1/roles (bad json => 400)"      "400" \
  "$(status "$(req POST '/v1/roles' '{not-json' "${AUTH[@]}" "${TEN[@]}")")"

# ── Report ───────────────────────────────────────────────────────────────────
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
  echo "${GREEN}✔ All $TOTAL endpoint checks passed.${RST}"
  exit 0
else
  echo "${RED}x $FAIL of $TOTAL endpoint checks failed.${RST} ${GREEN}($PASS passed)${RST}"
  exit 1
fi
