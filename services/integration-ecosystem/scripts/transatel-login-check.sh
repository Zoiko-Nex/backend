#!/usr/bin/env bash
# Checks whether a Transatel client ID and secret are valid API credentials by
# asking Transatel's token endpoint for a token, exactly as Transatel's docs do:
# Authorization: Basic base64(client_id:client_secret), values as typed (NOT
# form-encoded). Prints only the HTTP status and Transatel's error code or the
# token's type, lifetime and scope. Never prints the credentials or the token.
#
# Usage: scripts/transatel-login-check.sh <file>
# The file has two lines, values exactly as given by Transatel:
#   CLIENT_ID=...
#   CLIENT_SECRET=...
# Delete the file afterwards (shred -u <file>): the platform keeps the
# credential in Vault.
set -euo pipefail
file="${1:?usage: $0 <file with CLIENT_ID= and CLIENT_SECRET= lines>}"
id="$(grep -m1 '^CLIENT_ID=' "$file" | cut -d= -f2-)"
secret="$(grep -m1 '^CLIENT_SECRET=' "$file" | cut -d= -f2-)"
id="${id%$'\r'}"; secret="${secret%$'\r'}"
[ -n "$id" ] && [ -n "$secret" ] || { echo "file needs CLIENT_ID= and CLIENT_SECRET= lines"; exit 1; }
echo "read: client ID ${#id} chars, secret ${#secret} chars"
basic="$(printf '%s:%s' "$id" "$secret" | base64 -w0)"
body="$(mktemp)"; trap 'rm -f "$body"' EXIT
status="$(curl -sS -o "$body" -w '%{http_code}' -X POST https://api.transatel.com/authentication/api/token \
  -H "Authorization: Basic $basic" -H 'Content-Type: application/x-www-form-urlencoded' -H 'Accept: application/json' \
  --data 'grant_type=client_credentials')"
if [ "$status" = 200 ] && python3 -I -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1])).get("access_token") else 1)' "$body"; then
  python3 -I -c 'import json,sys; b=json.load(open(sys.argv[1])); s=b.get("scope"); print("ACCEPTED: HTTP 200, token_type", b.get("token_type"), ", expires_in", b.get("expires_in"), "s, scope", " ".join(s) if isinstance(s,list) else s)' "$body"
else
  code="$(python3 -I -c 'import json,sys
try: b=json.load(open(sys.argv[1]))
except Exception: b={}
print(b.get("error") or b.get("title") or "-")' "$body")"
  echo "REFUSED: HTTP $status, error $code"
fi
