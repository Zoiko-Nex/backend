# Domain 16: AI & Decision Intelligence Seed Data

This directory contains the "Golden Dataset" required for local development and smoke testing of the AI Recommendation engine.

## Contents
- `seed.sql`: Initialized Class B operational data including sample recommendations and model versions.

## Usage
To populate the database for local dev:
```bash
# 1. Ensure the 'ai' schema exists
# 2. Apply the seed.sql using your postgres client
psql -h localhost -U postgres -d zoikonex -f seed.sql
```

## Seeding Strategy
- **Isolation**: Every record is assigned to `tnt_default_001` to ensure multi-tenancy isolation.
- **Traceability**: All seed records include a dummy `evidence_id` and `correlation_id` to pass schema validation.
- **Consistency**: The `model_version_id` matches the versions used in the `smoke_test.sh`.
