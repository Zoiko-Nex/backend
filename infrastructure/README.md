# ZoikoNex Infrastructure Strategy & Architecture

This document describes the orchestration, CI/CD building pipeline, security profiles, and deployment topology specifications for the ZoikoNex microservices platform.

## 1. Containerization & Standardization

All 18 microservices conform to a unified Docker execution configuration:
* **Base Builder**: `golang:1.25-alpine` (consistent compiler runtime).
* **Execution Base**: `alpine:3.20` with security-hardened users.
* **Non-Root Privilege Isolation**: The execution container runs as `appuser:appgroup` and has limited writable directory access to mitigate host-hijacking risks.
* **Dependency Caching**: Utilizes a centralized, root-level context definition during build, enabling global sharing of local Go modules (e.g. `./packages/platform`).
* **Runtime Health Checks**: Every container bakes in a `HEALTHCHECK` directive invoking standard HTTP probes directly inside the runtime loop:
  ```dockerfile
  HEALTHCHECK --interval=20s --timeout=5s --start-period=10s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:<port>/health || exit 1
  ```

## 2. Environment Configurations

All runtime settings are decoupled from images (conforming to the 12-Factor App methodology):
* Configurations are parsed inside each service via `internal/config/config.go` at runtime.
* Secrets (DB credentials, private signing keys, policy HMAC keys) are loaded strictly via env variables, avoiding the use of baked `.env` files in production images.

## 3. Database Migration Orchestration

In local development environments, migrations run via the golang-migrate runner (`migrate/migrate`) in a transactional sequence before service startup. 
For production workloads, migration steps should be executed as automated CI/CD jobs or orchestration init-containers before launching application pods to ensure database and service updates are safely sequenced.

## 4. Monitoring & Telemetry

* **Metrics / Prometheus**: Services export telemetry metrics via OpenTelemetry wrappers, enabling auto-discovery in Kubernetes or Prometheus monitors.
* **Logs / Structured slog**: Service entry points setup `slog` output format configurations that yield JSON streams in production to be parsed by collector daemons (fluentd / Loki).
* **Distributed Tracing**: Fully configured via OpenTelemetry standard exporter routing spans to collector nodes.
