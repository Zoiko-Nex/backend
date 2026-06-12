#!/usr/bin/env bash
# scripts/ci/check-money-types.sh
#
# CI enforcement for ZN-ADR-011 — Money and Currency Standard.
#
# Scans all Go source files in financial domain packages for prohibited
# floating-point types used in monetary contexts.
#
# Rules enforced:
#   - float32 and float64 variables/fields named with money-related patterns
#     are prohibited in internal/domain and internal/usecase packages.
#   - NUMERIC and FLOAT PostgreSQL column types in .sql files are flagged
#     when column names suggest monetary values.
#
# Exit code 0 = clean. Exit code 1 = violations found.

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
VIOLATIONS=0

echo "=== ZN-ADR-011 Money Type Enforcement ==="
echo "Scanning for prohibited floating-point money types..."
echo ""

# ─── Go source: float32/float64 in domain/usecase packages ──────────────────
# We look for variable declarations, struct fields, and function parameters
# that use float32/float64 with money-indicating names.

MONEY_PATTERN='(amount|price|balance|charge|fee|rate|cost|revenue|tax|discount|total|credit|debit|refund|payment|settlement)'

while IFS= read -r -d '' file; do
    # Skip test files and generated files
    if [[ "$file" == *_test.go ]] || [[ "$file" == *_generated.go ]]; then
        continue
    fi

    # Only check domain and usecase packages (not delivery, repository, config)
    rel="${file#$REPO_ROOT/}"
    if ! echo "$rel" | grep -qE 'internal/(domain|usecase)/'; then
        continue
    fi

    # Check for float32 or float64 used with money-related identifiers
    if grep -nE "(float32|float64)\s+${MONEY_PATTERN}" "$file" 2>/dev/null | grep -v '//'; then
        echo "VIOLATION [Go float money]: $rel"
        VIOLATIONS=$((VIOLATIONS + 1))
    fi

    # Also check for struct fields like `Amount float64`
    if grep -nE "${MONEY_PATTERN}[[:space:]]+(float32|float64)" "$file" 2>/dev/null | grep -v '//'; then
        echo "VIOLATION [Go float money field]: $rel"
        VIOLATIONS=$((VIOLATIONS + 1))
    fi

done < <(find "$REPO_ROOT/services" -name "*.go" -print0)

echo ""

# ─── SQL migrations: FLOAT/REAL/DOUBLE PRECISION for money columns ────────────

while IFS= read -r -d '' file; do
    rel="${file#$REPO_ROOT/}"

    # Check for FLOAT/REAL/DOUBLE columns with money-indicating names
    if grep -niE "COLUMN\s+${MONEY_PATTERN}[^\n]*(FLOAT|REAL|DOUBLE)" "$file" 2>/dev/null; then
        echo "VIOLATION [SQL float money]: $rel"
        VIOLATIONS=$((VIOLATIONS + 1))
    fi

    # Check for NUMERIC without rounding_policy context on money columns
    # (NUMERIC for FX rate storage is allowed — only flag *_amount columns)
    if grep -niE "amount[^\n]*NUMERIC" "$file" 2>/dev/null; then
        echo "WARNING [SQL NUMERIC amount]: Consider using BIGINT minor units instead: $rel"
        # Not a hard failure — may be intentional with policy annotation
    fi

done < <(find "$REPO_ROOT/services" -name "*.sql" -print0)

echo ""

if [ "$VIOLATIONS" -gt 0 ]; then
    echo "FAILED: $VIOLATIONS floating-point money violation(s) detected."
    echo "All monetary values must use integer minor units (BIGINT / int64)."
    echo "See: architecture/adr/ZN-ADR-011-money-currency-standard.md"
    exit 1
else
    echo "PASSED: No floating-point money violations detected."
    exit 0
fi
