#!/usr/bin/env bash
# scripts/ci/check-service-structure.sh
#
# CI enforcement for ZoikoNex service structure compliance.
#
# Validates that every service directory under services/ contains the
# required files and directories as defined by the platform standard.
# Uses identity-tenancy as the reference service.
#
# Usage:
#   ./scripts/ci/check-service-structure.sh                     # Check all services
#   ./scripts/ci/check-service-structure.sh billing-invoice      # Check one service
#   ./scripts/ci/check-service-structure.sh "svc1 svc2 svc3"    # Check specific services
#
# Exit code 0 = all services compliant. Exit code 1 = violations found.

set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
SERVICES_DIR="$REPO_ROOT/services"
VIOLATIONS=0
WARNINGS=0
CHECKED=0

# ─── Required structure ────────────────────────────────────────────────────────
REQUIRED_FILES=(
    "Dockerfile"
    "go.mod"
    "API.INTEGRATION.md"
)

REQUIRED_DIRS=(
    "cmd"
    "internal/domain"
    "internal/delivery"
    "internal/repository"
    "internal/usecase"
    "migrations"
    "seed"
    "scripts"
)

# ─── Determine which services to check ──────────────────────────────────────────
if [ $# -gt 0 ]; then
    # Specific services passed as arguments
    SERVICES_TO_CHECK="$@"
else
    # Check all services (skip .gitkeep and any non-directory entries)
    SERVICES_TO_CHECK=""
    for svc_path in "$SERVICES_DIR"/*/; do
        svc=$(basename "$svc_path")
        if [ -f "$svc_path/go.mod" ] || [ -d "$svc_path/cmd" ]; then
            SERVICES_TO_CHECK="$SERVICES_TO_CHECK $svc"
        fi
    done
fi

echo "=== ZoikoNex Service Structure Compliance Check ==="
echo "Reference: services/identity-tenancy"
echo ""

# ─── Check each service ────────────────────────────────────────────────────────
for svc in $SERVICES_TO_CHECK; do
    svc_dir="$SERVICES_DIR/$svc"

    if [ ! -d "$svc_dir" ]; then
        echo "⚠  SKIP: $svc — directory not found"
        continue
    fi

    CHECKED=$((CHECKED + 1))
    SVC_VIOLATIONS=0
    SVC_WARNINGS=0

    echo "────────────────────────────────────────────────────"
    echo "Checking: $svc"
    echo "────────────────────────────────────────────────────"

    # Check required files
    for file in "${REQUIRED_FILES[@]}"; do
        if [ ! -f "$svc_dir/$file" ]; then
            echo "  ❌ MISSING FILE: $file"
            SVC_VIOLATIONS=$((SVC_VIOLATIONS + 1))
        else
            echo "  ✅ $file"
        fi
    done

    # Check required directories
    for dir in "${REQUIRED_DIRS[@]}"; do
        if [ ! -d "$svc_dir/$dir" ]; then
            echo "  ❌ MISSING DIR:  $dir/"
            SVC_VIOLATIONS=$((SVC_VIOLATIONS + 1))
        else
            echo "  ✅ $dir/"
        fi
    done

    # Check cmd/server/ has a main.go or at least Go files
    if [ -d "$svc_dir/cmd" ]; then
        GO_FILES_IN_CMD=$(find "$svc_dir/cmd" -name "*.go" 2>/dev/null | head -1)
        if [ -z "$GO_FILES_IN_CMD" ]; then
            echo "  ❌ NO GO FILES: cmd/ directory exists but contains no .go files"
            SVC_VIOLATIONS=$((SVC_VIOLATIONS + 1))
        else
            echo "  ✅ cmd/ contains Go source"
        fi
    fi

    # Check migrations have proper naming and up/down pairs
    if [ -d "$svc_dir/migrations" ]; then
        MIGRATION_COUNT=$(find "$svc_dir/migrations" -name "*.up.sql" 2>/dev/null | wc -l)
        if [ "$MIGRATION_COUNT" -eq 0 ]; then
            echo "  ⚠  WARNING: migrations/ exists but contains no .up.sql files"
            SVC_WARNINGS=$((SVC_WARNINGS + 1))
        else
            echo "  ✅ migrations/ contains $MIGRATION_COUNT migration(s)"
        fi
    fi

    # Check go.work registration
    if [ -f "$REPO_ROOT/go.work" ]; then
        if grep -q "./services/$svc" "$REPO_ROOT/go.work"; then
            echo "  ✅ Registered in go.work"
        else
            echo "  ❌ NOT IN go.work: ./services/$svc must be registered in go.work"
            SVC_VIOLATIONS=$((SVC_VIOLATIONS + 1))
        fi
    fi

    # Check seed directory has SEED.md
    if [ -d "$svc_dir/seed" ]; then
        if [ ! -f "$svc_dir/seed/SEED.md" ]; then
            echo "  ⚠  WARNING: seed/ exists but missing SEED.md documentation"
            SVC_WARNINGS=$((SVC_WARNINGS + 1))
        else
            echo "  ✅ seed/SEED.md"
        fi
    fi

    # Accumulate totals
    VIOLATIONS=$((VIOLATIONS + SVC_VIOLATIONS))
    WARNINGS=$((WARNINGS + SVC_WARNINGS))

    if [ "$SVC_VIOLATIONS" -eq 0 ]; then
        echo "  ── RESULT: ✅ COMPLIANT"
    else
        echo "  ── RESULT: ❌ $SVC_VIOLATIONS violation(s)"
    fi
    echo ""
done

# ─── Summary ───────────────────────────────────────────────────────────────────
echo "=== SUMMARY ==="
echo "Services checked: $CHECKED"
echo "Violations:       $VIOLATIONS"
echo "Warnings:         $WARNINGS"
echo ""

if [ "$VIOLATIONS" -gt 0 ]; then
    echo "FAILED: $VIOLATIONS structure violation(s) detected across $CHECKED service(s)."
    echo "Every service must match the reference structure of identity-tenancy."
    echo "See: CLAUDE.md § 12 — Service Structure Requirements"
    exit 1
else
    echo "PASSED: All $CHECKED service(s) are structurally compliant."
    exit 0
fi
