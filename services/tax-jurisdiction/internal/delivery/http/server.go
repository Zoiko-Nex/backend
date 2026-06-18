package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/tax-jurisdiction/internal/config"
)

// HTTPServer wraps the standard library HTTP server with ZoikoNex conventions.
type HTTPServer struct {
	server  *http.Server
	logger  *slog.Logger
	handler *HTTPHandler
	cfg     config.Config
}

// NewHTTPServer wires all tax-jurisdiction REST routes behind JWT auth.
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health (public) ──────────────────────────────────────────────────────
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "healthy", "service": "tax-jurisdiction"})
	})

	// ─── Jurisdiction Policies ──────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/jurisdiction-policies", handler.CreatePolicy)
	mux.HandleFunc("GET /v1/jurisdiction-policies", handler.ListPolicies)
	mux.HandleFunc("GET /v1/jurisdiction-policies/active", handler.GetActivePolicy)
	mux.HandleFunc("GET /v1/jurisdiction-policies/{id}", handler.GetPolicy)
	mux.HandleFunc("PUT /v1/jurisdiction-policies/{id}", handler.UpdatePolicy)
	mux.HandleFunc("POST /v1/jurisdiction-policies/{id}/activate", handler.ActivatePolicy)
	mux.HandleFunc("POST /v1/jurisdiction-policies/{id}/supersede", handler.SupersedePolicy)

	// ─── Tax Decisions (the engine) ─────────────────────────────────────────────
	mux.HandleFunc("POST /v1/tax-decisions", handler.DetermineTax)
	mux.HandleFunc("GET /v1/tax-decisions", handler.ListDecisions)
	mux.HandleFunc("GET /v1/tax-decisions/dashboard", handler.GetDashboard)
	mux.HandleFunc("GET /v1/tax-decisions/{id}", handler.GetDecision)

	// ─── Tax Exemptions ─────────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/tax-exemptions", handler.CreateExemption)
	mux.HandleFunc("GET /v1/tax-exemptions", handler.ListExemptions)
	mux.HandleFunc("GET /v1/tax-exemptions/{id}", handler.GetExemption)
	mux.HandleFunc("POST /v1/tax-exemptions/{id}/revoke", handler.RevokeExemption)

	// ─── Middleware Chain ────────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health stays public — auth + tenant guard are skipped for it.
	authed := RequireTenantID(mux)
	authed = RequireScope("tax")(authed)
	authed = AuthMiddleware(verifier)(authed)

	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mux.ServeHTTP(w, r)
			return
		}
		authed.ServeHTTP(w, r)
	})
	h = CorrelationIDMiddleware(h)
	h = LoggingMiddleware(logger)(h)
	h = CORSMiddleware(cfg.AllowedOrigins)(h)
	h = RecoveryMiddleware(logger)(h)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      h,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger, handler: handler, cfg: cfg}
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping REST HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
