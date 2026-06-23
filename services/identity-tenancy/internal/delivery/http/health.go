package http

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

// probeTimeout bounds each dependency probe so a hung backing store cannot
// block the liveness/readiness response (and, in turn, the docker-compose /
// k8s health probe that calls this endpoint).
const probeTimeout = 2 * time.Second

// HealthHandler serves the public /health readiness probe for identity-tenancy.
//
// PostgreSQL is a HARD dependency: without it no tenant, user, credential or
// authorization data can be read, so a failed Postgres probe makes the service
// unhealthy (503). Redis is a SOFT dependency, mirroring the startup contract in
// cmd/server/main.go where a failed Redis ping only warns: the policy cache
// decorator bypasses its L2 and session storage degrades, but the service stays
// in rotation. A failed Redis probe therefore reports "degraded" but still 200,
// so a transient Redis blip does not cascade-fail every service that waits on
// identity-tenancy being healthy before it starts.
type HealthHandler struct {
	pool  *pgxpool.Pool
	redis *goredis.Client
}

// NewHealthHandler builds the readiness probe handler. redis may be nil, in
// which case Redis is reported as "disabled" rather than probed.
func NewHealthHandler(pool *pgxpool.Pool, redis *goredis.Client) *HealthHandler {
	return &HealthHandler{pool: pool, redis: redis}
}

type checkResult struct {
	Status string `json:"status"`          // "up" | "down" | "disabled"
	Error  string `json:"error,omitempty"` // present only when Status == "down"
}

type healthResponse struct {
	Status  string                 `json:"status"` // "healthy" | "degraded" | "unhealthy"
	Service string                 `json:"service"`
	Checks  map[string]checkResult `json:"checks"`
}

// ServeHTTP probes the backing stores and writes the aggregate health document.
// Returns 200 for "healthy"/"degraded" and 503 for "unhealthy".
func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	checks := map[string]checkResult{
		"postgres": h.checkPostgres(r.Context()),
		"redis":    h.checkRedis(r.Context()),
	}

	status := http.StatusOK
	overall := "healthy"
	if checks["postgres"].Status == "down" {
		overall = "unhealthy"
		status = http.StatusServiceUnavailable
	} else if checks["redis"].Status == "down" {
		overall = "degraded"
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(healthResponse{
		Status:  overall,
		Service: "identity-tenancy",
		Checks:  checks,
	})
}

func (h *HealthHandler) checkPostgres(ctx context.Context) checkResult {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := h.pool.Ping(ctx); err != nil {
		return checkResult{Status: "down", Error: err.Error()}
	}
	return checkResult{Status: "up"}
}

func (h *HealthHandler) checkRedis(ctx context.Context) checkResult {
	if h.redis == nil {
		return checkResult{Status: "disabled"}
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := h.redis.Ping(ctx).Err(); err != nil {
		return checkResult{Status: "down", Error: err.Error()}
	}
	return checkResult{Status: "up"}
}
