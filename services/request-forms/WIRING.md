# request-forms — wiring guide

New Go microservice `zoikonex/request-forms` for the request-a-demo feature.

- **Persists every submission** to PostgreSQL (`marketing.demo_requests`).
- **Emails `admin@zoikonex.com`** on submit.
- **If mail fails**, the row is still saved with `mail_status = NOT_SENT` and `mail_error` holding the reason. The API always returns `201` — a lead is never lost because SMTP is down.
- HTTP-only, public (no JWT/tenant), port **8099**. No gRPC / Kafka / outbox.

## 1. Place the service

Copy the `request-forms/` folder to `services/request-forms/` in the monorepo.

## 2. go.work — add one line

Inside the `use ( … )` block, add:

```
	./services/request-forms
```

(keep it alphabetically next to the other `./services/*` entries).

## 3. docker-compose.yml — add two blocks

Mirror the `integration-*` pattern. Paste alongside the other service blocks.

```yaml
  # ── Demo Request Migrations ─────────────────────────────────────────────────
  demo-migrate:
    image: migrate/migrate:v4.18.1
    container_name: zoikonex-demo-migrate
    restart: "no"
    volumes:
      - ./services/request-forms/migrations:/migrations:ro
    command:
      - "-path=/migrations"
      - "-database=postgresql://postgres:1a69d2a9471b350860e92378a7d1262c@postgres:5432/zoikonex?sslmode=disable&x-migrations-table=marketing_schema_migrations"
      - "up"
    depends_on:
      postgres:
        condition: service_healthy
    labels:
      <<: *common-labels

  # ── Demo Request Service ─────────────────────────────────────────────────────
  request-forms:
    build:
      context: .
      dockerfile: services/request-forms/Dockerfile
    image: zoikonex/request-forms:local
    container_name: zoikonex-request-forms
    restart: unless-stopped
    environment:
      POSTGRES_DSN: ${DEMO_DSN:-postgresql://postgres:1a69d2a9471b350860e92378a7d1262c@postgres:5432/zoikonex?sslmode=disable}
      ALLOW_INSECURE_DB: "true"
      HTTP_ADDR:        :8099
      ALLOWED_ORIGINS:  "https://zoikonex.com,https://www.zoikonex.com"
      ADMIN_EMAIL:      admin@zoikonex.com
      # SMTP — leave SMTP_HOST empty to exercise the NOT_SENT path locally.
      SMTP_HOST:     ${SMTP_HOST:-}
      SMTP_PORT:     ${SMTP_PORT:-587}
      SMTP_USERNAME: ${SMTP_USERNAME:-}
      SMTP_PASSWORD: ${SMTP_PASSWORD:-}
      SMTP_FROM:     ${SMTP_FROM:-no-reply@zoikonex.com}
      SMTP_USE_TLS:  ${SMTP_USE_TLS:-false}
    ports:
      - "8099:8099"   # HTTP REST
    depends_on:
      postgres:
        condition: service_healthy
      demo-migrate:
        condition: service_completed_successfully
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://localhost:8099/health || exit 1"]
      interval: 20s
      timeout: 5s
      retries: 3
      start_period: 15s
    labels:
      <<: *common-labels
```

Note: migrate and service both point at the `zoikonex` database (that's where the
`marketing` schema is created), unlike the per-service `*_db` DSNs some other
services use. This keeps the schema the migration creates reachable by the service.

## 4. Frontend

Drop `requestademo.tsx` into `app/request-a-demo/requestademo.tsx` (replaces the
static version). It POSTs to:

```
${NEXT_PUBLIC_DEMO_API_URL || "https://demo.api.zoikonex.com"}/v1/request-formss
```

Set `NEXT_PUBLIC_DEMO_API_URL=http://localhost:8099` for local dev. The form shows
a success panel on `201` and does **not** surface mail status to the lead (the row
is saved regardless).

## 5. Verify

```bash
# from repo root
go build ./...        # sandbox couldn't reach the Go module proxy — run locally
go vet ./services/request-forms/...

# bring it up
docker compose up -d demo-migrate request-forms

# smoke test
bash services/request-forms/scripts/smoke.sh

# inspect failed-mail rows
curl "http://localhost:8099/v1/request-formss?mail_status=NOT_SENT&limit=50"
```

## Request contract

`POST /v1/request-formss`

```json
{
  "full_name": "Jordan Mensah",
  "work_email": "jordan@operator.com",
  "organization": "Acme MVNO",
  "job_title": "CTO",
  "country": "United Kingdom",
  "operator_type": "mvno",
  "project_requirements": "…",
  "source_page": "/request-a-demo"
}
```

`201` response includes `mail_status` (`SENT` | `NOT_SENT`) and, on failure,
`mail_error`.
