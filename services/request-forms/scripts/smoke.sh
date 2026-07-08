#!/usr/bin/env bash
# Minimal smoke test for the request-forms service.
# Usage: BASE=http://localhost:8099 ./scripts/smoke.sh
set -euo pipefail
BASE="${BASE:-http://localhost:8099}"

echo "→ health"
curl -fsS "$BASE/health" && echo

echo "→ submit"
curl -fsS -X POST "$BASE/v1/request-formss" \
  -H "Content-Type: application/json" \
  -d '{
    "full_name": "Jordan Mensah",
    "work_email": "jordan@operator.com",
    "organization": "Acme MVNO",
    "job_title": "CTO",
    "country": "United Kingdom",
    "operator_type": "mvno",
    "project_requirements": "Migrating off a legacy BSS."
  }' && echo

echo "→ list NOT_SENT"
curl -fsS "$BASE/v1/request-formss?mail_status=NOT_SENT&limit=10" && echo
