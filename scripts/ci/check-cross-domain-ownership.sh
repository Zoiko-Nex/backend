#!/usr/bin/env bash
# scripts/ci/check-cross-domain-ownership.sh
#
# CI enforcement for ZN-ADR-009 — Source-of-Truth Ownership.
#
# Validates that no service imports domain packages from another service,
# and that no migration file writes to a schema owned by a different service.
#
# Uses architecture/schema-ownership.yaml as the authoritative ownership map.
#
# Exit code 0 = clean. Exit code 1 = violations found.

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
OWNERSHIP_FILE="$REPO_ROOT/architecture/schema-ownership.yaml"
VIOLATIONS=0

echo "=== ZN-ADR-009 Cross-Domain Ownership Enforcement ==="
echo ""

if [ ! -f "$OWNERSHIP_FILE" ]; then
    echo "ERROR: $OWNERSHIP_FILE not found. Cannot enforce ownership rules."
    exit 1
fi

# ─── Part 1: Go import cross-domain check ────────────────────────────────────
# No service may import internal/domain/* from another service.

echo "--- Checking Go cross-domain imports ---"

SERVICES_DIR="$REPO_ROOT/services"

for service_dir in "$SERVICES_DIR"/*/; do
    service_name=$(basename "$service_dir")

    while IFS= read -r -d '' file; do
        rel="${file#$REPO_ROOT/}"

        # Skip test files
        if [[ "$file" == *_test.go ]]; then continue; fi

        # Find import lines referencing another service's internal/domain
        while IFS= read -r line; do
            # Match: "github.com/zoiko/zoikonex/services/<other-service>/internal/domain"
            if echo "$line" | grep -qE '"github\.com/zoiko/zoikonex/services/([^/]+)/internal/domain'; then
                imported_service=$(echo "$line" | grep -oE 'services/([^/]+)/internal' | cut -d/ -f2)
                if [ "$imported_service" != "$service_name" ]; then
                    echo "VIOLATION [cross-domain Go import]: $rel"
                    echo "  Service '$service_name' imports domain from '$imported_service'"
                    echo "  Line: $line"
                    VIOLATIONS=$((VIOLATIONS + 1))
                fi
            fi
        done < "$file"

    done < <(find "$service_dir" -name "*.go" -print0)
done

echo ""

# ─── Part 2: SQL schema cross-ownership check ─────────────────────────────────
# Parse schema-ownership.yaml and check that no migration file in service A
# writes to a schema owned by service B.

echo "--- Checking SQL cross-schema writes ---"

# Parse schema → service mapping from YAML (simple line-by-line, no yq dependency)
declare -A schema_owner
while IFS= read -r line; do
    # Match lines like "  catalogue:    product-catalogue-commercial"
    if echo "$line" | grep -qE '^\s+[a-z_]+:\s+[a-z-]+$'; then
        schema=$(echo "$line" | sed 's/^\s*//' | cut -d: -f1 | tr -d ' ')
        owner=$(echo "$line" | cut -d: -f2 | tr -d ' ')
        if [ -n "$schema" ] && [ -n "$owner" ]; then
            schema_owner[$schema]=$owner
        fi
    fi
done < "$OWNERSHIP_FILE"

for service_dir in "$SERVICES_DIR"/*/; do
    service_name=$(basename "$service_dir")
    migrations_dir="$service_dir/migrations"
    if [ ! -d "$migrations_dir" ]; then continue; fi

    while IFS= read -r -d '' sql_file; do
        rel="${sql_file#$REPO_ROOT/}"

        # Only check up migrations
        if [[ "$sql_file" != *.up.sql ]]; then continue; fi

        while IFS= read -r line; do
            # Match DML statements targeting a specific schema
            if echo "$line" | grep -qiE '(INSERT INTO|UPDATE|DELETE FROM|CREATE TABLE)\s+([a-z_]+)\.'; then
                target_schema=$(echo "$line" | grep -oiE '(INSERT INTO|UPDATE|DELETE FROM|CREATE TABLE)\s+([a-z_]+)\.' | grep -oE '[a-z_]+\.' | head -1 | tr -d '.')
                if [ -n "$target_schema" ] && [ -n "${schema_owner[$target_schema]+x}" ]; then
                    expected_owner="${schema_owner[$target_schema]}"
                    if [ "$expected_owner" != "$service_name" ]; then
                        echo "VIOLATION [cross-schema SQL write]: $rel"
                        echo "  Service '$service_name' writes to schema '$target_schema' (owned by '$expected_owner')"
                        echo "  Line: $line"
                        VIOLATIONS=$((VIOLATIONS + 1))
                    fi
                fi
            fi
        done < "$sql_file"

    done < <(find "$migrations_dir" -name "*.sql" -print0)
done

echo ""

if [ "$VIOLATIONS" -gt 0 ]; then
    echo "FAILED: $VIOLATIONS ownership violation(s) detected."
    echo "No service may write to a schema or import a domain it does not own."
    echo "See: architecture/adr/ZN-ADR-009-source-of-truth-ownership-enforcement.md"
    exit 1
else
    echo "PASSED: No cross-domain ownership violations detected."
    exit 0
fi
