# ZoikoNex · Local Development Setup

This guide gets the **Identity & Tenancy** backend running on your machine so you can explore the Swagger UI and test API integration against a live local stack.

---


## Prerequisites

| Tool | Version | Install |
|---|---|---|
| **Docker Desktop** | 4.x or later | [docker.com/products/docker-desktop](https://www.docker.com/products/docker-desktop/) |
| **Git** | any | [git-scm.com](https://git-scm.com) |
| **Make** *(optional)* | any | Pre-installed on macOS/Linux. Windows: [chocolatey.org/packages/make](https://community.chocolatey.org/packages/make) |

> Docker Desktop must be **running** before you proceed. Verify with `docker info`.

---

## 1. Clone the repository

```bash
git clone <repo-url>
cd ZoikoNex
```

---

## 2. Create the environment file

The stack reads secrets from a `.env.docker` file at the repo root. Copy the example template:

```bash
cp .env.docker.example .env.docker
```

> **For local development the defaults work as-is.** The only value you may want to change is `POLICY_HMAC_KEY` — set it to any long random string.

The file you just created looks like this:

```env
# PostgreSQL
POSTGRES_DB=zoikonex
POSTGRES_USER=postgres
POSTGRES_PASSWORD=zoikonex_dev_secret

# Connection strings (point to Docker container names — do not change)
POSTGRES_DSN=postgresql://postgres:zoikonex_dev_secret@postgres:5432/zoikonex?sslmode=disable
REDIS_ADDR=redis:6379
REDIS_PASSWORD=

# Service listener addresses (inside the container)
HTTP_ADDR=:8080
GRPC_ADDR=:50051

# HMAC signing key for access-policy records
POLICY_HMAC_KEY=change-me-use-a-long-random-secret-here
```

---

## 3. Start the stack

**Using Make (recommended):**

```bash
make up
```

**Without Make:**

```bash
docker compose --env-file .env.docker up --build -d
```

This single command:
1. Pulls `postgres:16` and `redis:7` images
2. Builds the Go service image
3. Runs all database migrations automatically
4. Starts the identity-tenancy service

First run takes **2–4 minutes** (Go build + image pulls). Subsequent runs are much faster.

---

## 4. Verify everything is healthy

```bash
make ps
# or
docker compose --env-file .env.docker ps
```

You should see four services with status **Up** or **healthy**:

```
NAME                        STATUS
zoikonex-postgres           Up (healthy)
zoikonex-redis              Up (healthy)
zoikonex-identity-migrate   Exited (0)       ← migrations ran and exited cleanly
zoikonex-identity-tenancy   Up (healthy)
```

If `identity-tenancy` is not healthy yet, wait ~20 seconds and run `make ps` again.

---

## 5. Open Swagger UI

Once the service is healthy, open your browser:

```
http://localhost:8080/swagger
```

The interactive Swagger UI loads the full **v2.3.0** API spec. You can read every endpoint's contract, required headers, request/response schemas, and try requests directly from the browser.

---

## 6. Integration walkthrough

The service runs two transports:

| Transport | Address | Use |
|---|---|---|
| **HTTP REST** | `http://localhost:8080` | Frontend integration |
| **gRPC** | `localhost:50051` | Service-to-service |

Work through the steps below in order. A ready-made `.http` scratch file with all requests lives at [docs/api_tests.http](docs/api_tests.http) — open it in VS Code with the [REST Client](https://marketplace.visualstudio.com/items?itemName=humao.rest-client) extension or use any HTTP client (Postman, Insomnia, curl).

---

### Step 1 — Get an admin access token

The service exposes a dev-only OAuth shortcut that skips the full PKCE flow and returns a signed JWT with `role_tenant_admin` scope.

```http
POST http://localhost:8080/oauth/v1/token
Content-Type: application/x-www-form-urlencoded
X-Correlation-ID: c7a8b9c0-1e2f-3a4b-5c6d-7e8f9a0b1c2d

grant_type=authorization_code
```

Save the `access_token` from the response — you'll use it as a `Bearer` token in all subsequent requests.

---

### Step 2 — Provision a tenant

```http
POST http://localhost:8080/v1/tenants
Authorization: Bearer <ACCESS_TOKEN>
Content-Type: application/json
X-Correlation-ID: c7a8b9c0-1e2f-3a4b-5c6d-7e8f9a0b1c2d

{
  "name": "Acme Corporation",
  "domain_suffix": "acme.zoikonex.com",
  "brand_name": "Acme Mobile",
  "brand_code": "acme-mobile"
}
```

Save the `tenant_id` and `brand_id` returned in the response body.

---

### Step 3 — Onboard a user

```http
POST http://localhost:8080/v1/users
Authorization: Bearer <ACCESS_TOKEN>
X-Tenant-ID: <TENANT_ID>
Content-Type: application/json
X-Correlation-ID: c7a8b9c0-1e2f-3a4b-5c6d-7e8f9a0b1c2d

{
  "email": "engineer@acme.com",
  "full_name": "Jane Doe",
  "brand_id": "<BRAND_ID>"
}
```

---

### Step 4 — List users (verify the user was created)

```http
GET http://localhost:8080/v1/users
Authorization: Bearer <ACCESS_TOKEN>
X-Tenant-ID: <TENANT_ID>
X-Correlation-ID: c7a8b9c0-1e2f-3a4b-5c6d-7e8f9a0b1c2d
Accept: application/json
```

---

### Step 5 — Create a user session (login)

```http
POST http://localhost:8080/v1/sessions
Authorization: Bearer <ACCESS_TOKEN>
X-Tenant-ID: <TENANT_ID>
X-Brand-ID: <BRAND_ID>
Content-Type: application/json
X-Correlation-ID: c7a8b9c0-1e2f-3a4b-5c6d-7e8f9a0b1c2d

{
  "email": "engineer@acme.com",
  "password": "SecurePassword123"
}
```

A successful response returns `session_id`, `access_token`, `refresh_token`, and `expires_in`.

---

### Required headers reference

Every request to a tenant-scoped endpoint needs:

| Header | Required | Description |
|---|---|---|
| `Authorization` | Yes | `Bearer <access_token>` |
| `X-Tenant-ID` | Yes (tenant scope) | UUID of the tenant (from Step 2) |
| `X-Brand-ID` | Session endpoints only | UUID of the brand (from Step 2) |
| `X-Correlation-ID` | Yes | Any UUID — used for request tracing |

---

## 7. Useful commands

| Command | What it does |
|---|---|
| `make up` | Start all services |
| `make down` | Stop all containers (keeps data) |
| `make down-volumes` | Full reset — wipes the database |
| `make logs-app` | Tail the identity-tenancy service logs |
| `make logs-db` | Tail the Postgres logs |
| `make ps` | Show container health |
| `make restart-app` | Rebuild and restart the service only |
| `make migrate-status` | Show current DB migration version |

---

## 8. Troubleshooting

**Port already in use**

If `5432`, `6379`, or `8080` are taken by another process:

```bash
# Find and kill the process on macOS/Linux
lsof -i :8080
kill -9 <PID>
```

On Windows use `netstat -ano | findstr :8080` and `taskkill /PID <PID> /F`.

**`identity-tenancy` keeps restarting**

```bash
make logs-app
```

The most common cause is Postgres not being ready yet — the service waits for a health check but a slow machine may need an extra moment. If it persists, try:

```bash
make down-volumes && make up
```

**Database is stale / migration failed**

```bash
make down-volumes   # wipe volumes
make up             # fresh start with clean migrations
```

**`make: command not found` on Windows**

Either install Make via Chocolatey (`choco install make`) or run the raw Docker commands from Section 3 directly.
