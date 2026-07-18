#!/usr/bin/env bash
# Minimal smoke test for the request-forms service.
# Usage: BASE=http://localhost:8099 ./scripts/smoke.sh
set -euo pipefail
BASE="${BASE:-http://localhost:8099}"

echo "→ health"
curl -fsS "$BASE/health" && echo

echo "→ submit"
curl -fsS -X POST "$BASE/v1/demo-requests" \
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
curl -fsS "$BASE/v1/demo-requests?mail_status=NOT_SENT&limit=10" && echo

echo "→ submit contact-us"
curl -fsS -X POST "$BASE/v1/contact-us" \
  -H "Content-Type: application/json" \
  -d '{
    "inquiry_type": "sales",
    "full_name": "Jordan Mensah",
    "work_email": "jordan@operator.com",
    "country": "GB",
    "message": "Interested in the ZoikoNex BSS platform for our MVNO launch.",
    "consent": true
  }' && echo

echo "→ list contact-us NOT_SENT"
curl -fsS "$BASE/v1/contact-us?mail_status=NOT_SENT&limit=10" && echo
