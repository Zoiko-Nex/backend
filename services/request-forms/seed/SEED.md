# request-forms — Seed Data

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

`seed/seed.sql` inserts two illustrative demo requests: one delivered
(`mail_status = SENT`) and one that failed notification
(`mail_status = NOT_SENT` with a `mail_error`).

Apply it:

```bash
# from services/request-forms, with a .env present
go run ./seed

# or explicitly
POSTGRES_DSN="postgresql://postgres:...@localhost:5432/zoikonex?sslmode=disable" go run ./seed
```

The runner prints the resulting row count in `request_forms.demo_requests`.
