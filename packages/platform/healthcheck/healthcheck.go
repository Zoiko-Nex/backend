// Package healthcheck provides a shared, standardised health probe handler
// for all ZoikoNex microservices.
//
// Every service MUST register at least a Postgres probe via AddPostgresCheck.
// Optional probes (Redis, Kafka, external deps) can be added as soft
// dependencies — a failed soft probe yields "degraded" (HTTP 200), whereas a
// failed hard probe yields "unhealthy" (HTTP 503).
//
// Response envelope (consistent across all 18 services):
//
//	{
//	  "status":  "healthy" | "degraded" | "unhealthy",
//	  "service": "identity-tenancy",
//	  "checks": {
//	    "postgres": { "status": "up" },
//	    "redis":    { "status": "down", "error": "connection refused" }
//	  }
//	}
package healthcheck

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// ProbeTimeout bounds each dependency probe so a hung backing store cannot
// block the liveness/readiness response.
const ProbeTimeout = 2 * time.Second

// CheckFunc is a dependency probe. Return nil for healthy, non-nil for down.
type CheckFunc func(ctx context.Context) error

// DependencyKind determines how a failed probe affects the overall status.
type DependencyKind int

const (
	// Hard — failure makes the service unhealthy (503).
	Hard DependencyKind = iota
	// Soft — failure makes the service degraded (200).
	Soft
)

type dependency struct {
	name  string
	kind  DependencyKind
	check CheckFunc
}

// Handler serves the public /health endpoint with standardised JSON.
type Handler struct {
	service string
	deps    []dependency
}

// New creates a health handler for the named service.
func New(serviceName string) *Handler {
	return &Handler{service: serviceName}
}

// AddCheck registers a named dependency probe.
func (h *Handler) AddCheck(name string, kind DependencyKind, fn CheckFunc) *Handler {
	h.deps = append(h.deps, dependency{name: name, kind: kind, check: fn})
	return h
}

type checkResult struct {
	Status string `json:"status"`          // "up" | "down" | "disabled"
	Error  string `json:"error,omitempty"` // present only when Status == "down"
}

type healthResponse struct {
	Status  string                 `json:"status"`  // "healthy" | "degraded" | "unhealthy"
	Service string                 `json:"service"`
	Checks  map[string]checkResult `json:"checks"`
}

// ServeHTTP probes all registered dependencies concurrently and returns the
// aggregate health document. 200 for healthy/degraded, 503 for unhealthy.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	checks := make(map[string]checkResult, len(h.deps))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, d := range h.deps {
		wg.Add(1)
		go func(dep dependency) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), ProbeTimeout)
			defer cancel()

			result := checkResult{Status: "up"}
			if err := dep.check(ctx); err != nil {
				result = checkResult{Status: "down", Error: err.Error()}
			}

			mu.Lock()
			checks[dep.name] = result
			mu.Unlock()
		}(d)
	}

	wg.Wait()

	// Determine overall status.
	overall := "healthy"
	status := http.StatusOK

	for _, d := range h.deps {
		if cr, ok := checks[d.name]; ok && cr.Status == "down" {
			switch d.kind {
			case Hard:
				overall = "unhealthy"
				status = http.StatusServiceUnavailable
			case Soft:
				if overall != "unhealthy" {
					overall = "degraded"
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(healthResponse{
		Status:  overall,
		Service: h.service,
		Checks:  checks,
	})
}
