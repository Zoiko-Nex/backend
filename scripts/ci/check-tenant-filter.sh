#!/usr/bin/env bash
# scripts/ci/check-tenant-filter.sh
#
# CI enforcement for ZN-ADR-007 and ZN-ADR-009 — Tenant Isolation.
#
# Every SQL query in a service with tenant-scoped tables MUST include
# a tenant_id predicate. This script scans Go repository files for
# SELECT/INSERT/UPDATE/DELETE statements that appear to be missing
# tenant_id filtering.
#
# Exit code 0 = clean. Exit code 1 = violations found.

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
VIOLATIONS=0
# A line ending in a backtick (trailing whitespace / CR from CRLF checkouts allowed).
OPENING_BACKTICK_EOL='`[[:space:]]*$'

echo "=== ZN-ADR-007 Tenant Filter Enforcement ==="
echo "Scanning for SQL queries missing tenant_id predicates..."
echo ""

# ─── Go repository files ──────────────────────────────────────────────────────
# We look for raw SQL strings that contain SELECT/UPDATE/DELETE
# without tenant_id in the WHERE clause.
# This is a heuristic — it catches the most common patterns.

while IFS= read -r -d '' file; do
    rel="${file#$REPO_ROOT/}"

    # Only check repository packages
    if ! echo "$rel" | grep -qE 'internal/repository/'; then
        continue
    fi

    # Skip test and generated files
    if [[ "$file" == *_test.go ]] || [[ "$file" == *_generated.go ]]; then
        continue
    fi

    # Extract backtick-quoted SQL strings from the file
    # Check if any SELECT/UPDATE/DELETE query lacks tenant_id
    # This uses a simplified line-by-line heuristic

    in_query=0
    query_buf=""
    lineno=0

    while IFS= read -r line; do
        lineno=$((lineno + 1))

        # Detect start of backtick SQL string: either the statement keyword follows
        # the opening backtick on the same line, or (when not already inside a
        # query) the line ENDS with an opening backtick and the SQL starts on the
        # next line, the common Go style:  query := `
        # "Opening" = an odd number of backticks on the line, so struct tags such as
        # `json:"id"` (a balanced pair) never start a query.
        ticks="${line//[^\`]/}"
        if echo "$line" | grep -qE '`\s*(SELECT|UPDATE|DELETE|INSERT)' || \
           { [ "$in_query" -eq 0 ] && [ $(( ${#ticks} % 2 )) -eq 1 ] && [[ "$line" =~ $OPENING_BACKTICK_EOL ]]; }; then
            in_query=1
            query_buf="$line"
            continue
        fi

        if [ "$in_query" -eq 1 ]; then
            query_buf="$query_buf $line"
            # Detect end of backtick string
            if echo "$line" | grep -q '`'; then
                in_query=0
                # Check if the accumulated query touches a tenant-scoped table
                # but lacks tenant_id
                if echo "$query_buf" | grep -qiE '(SELECT|UPDATE|DELETE)\b' && \
                   ! echo "$query_buf" | grep -qi 'tenant_id'; then
                    # Allow queries that are explicitly scoped (e.g., lookup by PK in trusted code)
                    # Flag only if the query hits what appears to be a tenant-owned table
                    if echo "$query_buf" | grep -qiE '\.(orders|order_items|customers|accounts|parties|cases|products|invoices|payments|billing|usage|rating)\b'; then
                        echo "POSSIBLE VIOLATION [missing tenant_id]: $rel:$lineno"
                        echo "  Query fragment: $(echo "$query_buf" | head -c 120)..."
                        VIOLATIONS=$((VIOLATIONS + 1))
                    fi
                fi
                query_buf=""
            fi
        fi

    done < "$file"

done < <(find "$REPO_ROOT/services" -name "*.go" -print0)

echo ""

# ─── SQL migration files ──────────────────────────────────────────────────────
# Verify that tenant-scoped tables have tenant_id column declared.

while IFS= read -r -d '' file; do
    rel="${file#$REPO_ROOT/}"

    # Only check up migrations
    if [[ "$file" != *.up.sql ]]; then
        continue
    fi

    # If the file creates a table that is not an outbox or audit-only table,
    # check that tenant_id is declared.
    if grep -qi 'CREATE TABLE' "$file"; then
        # Skip system tables: outbox, migrations
        if echo "$file" | grep -qiE '(outbox|migrations|schema_migrations)'; then
            continue
        fi

        tables_without_tenant=$(grep -n 'CREATE TABLE' "$file" | while read -r match; do
            # Find the next CREATE TABLE block and check for tenant_id
            table_line=$(echo "$match" | cut -d: -f1)
            # Simple check: does the file contain tenant_id anywhere after this CREATE TABLE?
            block=$(tail -n +"$table_line" "$file" | head -n 50)
            if ! echo "$block" | grep -qi 'tenant_id'; then
                echo "$match (in $rel)"
            fi
        done)

        if [ -n "$tables_without_tenant" ]; then
            echo "POSSIBLE VIOLATION [table without tenant_id]: $rel"
            echo "$tables_without_tenant"
            VIOLATIONS=$((VIOLATIONS + 1))
        fi
    fi

done < <(find "$REPO_ROOT/services" -name "*.sql" -print0)

echo ""

if [ "$VIOLATIONS" -gt 0 ]; then
    echo "FAILED: $VIOLATIONS tenant isolation violation(s) detected."
    echo "Every tenant-scoped table and SQL query must include tenant_id."
    echo "See: architecture/adr/ZN-ADR-007-tenancy-data-residency.md"
    exit 1
else
    echo "PASSED: No tenant isolation violations detected."
    exit 0
fi
