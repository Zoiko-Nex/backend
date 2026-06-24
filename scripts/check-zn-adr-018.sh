#!/bin/bash
# check-zn-adr-018.sh — ZoikoNex Lean API Governance Sentinel
# Methodology: Verifies that every domain in scope has implemented the 
# mandatory 'JSON Denylist Test' by asserting the existence of the 
# 'forbidden' signature in the domain's test suite.

set -e

DOMAINS_FILE=".zoiko-adr018-domains"
FAILED=0

if [ ! -f "$DOMAINS_FILE" ]; then
  echo "ERROR: Governance registry $DOMAINS_FILE not found."
  exit 1
fi

echo "--- ZoikoNex ZN-ADR-018 Governance Check ---"

while IFS= read -r domain || [ -n "$domain" ]; do
  # Skip comments or empty lines
  [[ "$domain" =~ ^#.*$ ]] || [ -z "$domain" ] && continue
  
  SEARCH_PATH="services/$domain"
  
  if [ ! -d "$SEARCH_PATH" ]; then
    echo "WARN: Domain directory $SEARCH_PATH not found. Skipping..."
    continue
  fi

  # Robust check for the 'forbidden' string in any _test.go file within the domain
  if grep -r "forbidden" "$SEARCH_PATH" --include="*_test.go" > /dev/null 2>&1; then
    echo "✅ PASS: $domain (Denylist test verified)"
  else
    echo "❌ FAIL: $domain (No ZN-ADR-018 denylist test found)"
    FAILED=1
  fi
done < "$DOMAINS_FILE"

echo "--------------------------------------------"

if [ $FAILED -eq 1 ]; then
  echo "RESULT: ZN-ADR-018 Governance check FAILED. See errors above."
  exit 1
else
  echo "RESULT: ZN-ADR-018 Governance check PASSED."
  exit 0
fi
