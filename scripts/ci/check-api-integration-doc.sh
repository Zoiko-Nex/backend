#!/usr/bin/env bash
# scripts/ci/check-api-integration-doc.sh
#
# CI enforcement for API.INTEGRATION.md content compliance.
#
# Validates that each service's API.INTEGRATION.md contains the minimum
# required sections that frontend and integration teams need.
#
# Required sections (case-insensitive heading search):
#   1. Connection       — base URL, protocol, ports
#   2. Header or Auth   — required headers, authentication flow
#   3. Error            — error handling / error envelope
#   4. Endpoint         — endpoint matrix / route listing
#
# Usage:
#   ./scripts/ci/check-api-integration-doc.sh                     # Check all services
#   ./scripts/ci/check-api-integration-doc.sh billing-invoice      # Check one service
#   ./scripts/ci/check-api-integration-doc.sh "svc1 svc2 svc3"    # Check specific services
#
# Exit code 0 = all docs compliant. Exit code 1 = violations found.

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
SERVICES_DIR="$REPO_ROOT/services"
VIOLATIONS=0
CHECKED=0

# ─── Required sections (grep patterns, case-insensitive) ────────────────────
# Each entry: "PATTERN|LABEL"
REQUIRED_SECTIONS=(
    "connection|Connection (base URL, protocol, ports)"
    "header\|auth|Headers / Auth (required headers, authentication)"
    "error|Error Handling (error envelope, error codes)"
    "endpoint|Endpoint Matrix (routes, methods, responses)"
)

# ─── Determine which services to check ──────────────────────────────────────
if [ $# -gt 0 ]; then
    SERVICES_TO_CHECK="$@"
else
    SERVICES_TO_CHECK=""
    for svc_path in "$SERVICES_DIR"/*/; do
        svc=$(basename "$svc_path")
        if [ -f "$svc_path/API.INTEGRATION.md" ]; then
            SERVICES_TO_CHECK="$SERVICES_TO_CHECK $svc"
        fi
    done
fi

echo "=== ZoikoNex API.INTEGRATION.md Content Check ==="
echo "Reference: services/identity-tenancy/API.INTEGRATION.md"
echo ""

# ─── Check each service ────────────────────────────────────────────────────────
for svc in $SERVICES_TO_CHECK; do
    doc="$SERVICES_DIR/$svc/API.INTEGRATION.md"

    if [ ! -f "$doc" ]; then
        echo "⚠  SKIP: $svc — no API.INTEGRATION.md found (flagged by structure check)"
        continue
    fi

    CHECKED=$((CHECKED + 1))
    DOC_VIOLATIONS=0

    echo "────────────────────────────────────────────────────"
    echo "Checking: $svc/API.INTEGRATION.md"
    echo "────────────────────────────────────────────────────"

    for entry in "${REQUIRED_SECTIONS[@]}"; do
        PATTERN="${entry%%|*}"
        LABEL="${entry##*|}"

        # Search for headings (lines starting with #) containing the pattern
        if grep -qiE "^#{1,4}\s+.*($PATTERN)" "$doc" 2>/dev/null; then
            echo "  ✅ $LABEL"
        else
            echo "  ❌ MISSING SECTION: $LABEL"
            DOC_VIOLATIONS=$((DOC_VIOLATIONS + 1))
        fi
    done

    # Check minimum document length (a trivial stub should be flagged)
    LINE_COUNT=$(wc -l < "$doc")
    if [ "$LINE_COUNT" -lt 30 ]; then
        echo "  ❌ TOO SHORT: Only $LINE_COUNT lines — expected at least 30 for a useful integration guide"
        DOC_VIOLATIONS=$((DOC_VIOLATIONS + 1))
    else
        echo "  ✅ Document length: $LINE_COUNT lines"
    fi

    # Check for code examples (code blocks indicate practical integration guidance)
    CODE_BLOCKS=$(grep -c '```' "$doc" 2>/dev/null || true)
    if [ "$CODE_BLOCKS" -lt 2 ]; then
        echo "  ⚠  WARNING: Few/no code examples found ($CODE_BLOCKS code fences) — consider adding request/response samples"
    else
        echo "  ✅ Contains code examples ($((CODE_BLOCKS / 2)) block(s))"
    fi

    VIOLATIONS=$((VIOLATIONS + DOC_VIOLATIONS))

    if [ "$DOC_VIOLATIONS" -eq 0 ]; then
        echo "  ── RESULT: ✅ COMPLIANT"
    else
        echo "  ── RESULT: ❌ $DOC_VIOLATIONS violation(s)"
    fi
    echo ""
done

# ─── Summary ───────────────────────────────────────────────────────────────────
echo "=== SUMMARY ==="
echo "Documents checked: $CHECKED"
echo "Violations:        $VIOLATIONS"
echo ""

if [ "$VIOLATIONS" -gt 0 ]; then
    echo "FAILED: $VIOLATIONS content violation(s) in API.INTEGRATION.md files."
    echo "Each API.INTEGRATION.md must contain: Connection, Auth/Headers, Error Handling, Endpoint Matrix."
    echo "Reference: services/identity-tenancy/API.INTEGRATION.md"
    exit 1
else
    echo "PASSED: All $CHECKED API.INTEGRATION.md file(s) are content-compliant."
    exit 0
fi
