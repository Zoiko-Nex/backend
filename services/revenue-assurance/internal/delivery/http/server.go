package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/revenue-assurance/internal/config"
)

// HTTPServer wraps the standard HTTP server with routing and middleware.
type HTTPServer struct {
	server  *http.Server
	logger  *slog.Logger
	handler *HTTPHandler
	cfg     config.Config
}

// NewHTTPServer creates a new HTTP REST gateway server.
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health ──────────────────────────────────────────────────────────────
	mux.Handle("GET /health", health)

	// ─── Reconciliation Runs ─────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/reconciliation-runs", handler.StartRun)
	// Carrier to billing check (MVNO-C business flows section 6): finds and
	// records differences only; never charges or changes anything.
	mux.HandleFunc("POST /v1/reconciliation-runs/carrier-to-billing", handler.RunCarrierToBilling)
	mux.HandleFunc("GET /v1/reconciliation-runs", handler.ListRuns)
	mux.HandleFunc("GET /v1/reconciliation-runs/dashboard", handler.GetRunDashboard)
	mux.HandleFunc("GET /v1/reconciliation-runs/{id}", handler.GetRun)
	mux.HandleFunc("POST /v1/reconciliation-runs/{id}/complete", handler.CompleteRun)
	mux.HandleFunc("POST /v1/reconciliation-runs/{id}/fail", handler.FailRun)
	mux.HandleFunc("POST /v1/reconciliation-runs/{id}/partial", handler.PartialRun)
	mux.HandleFunc("GET /v1/reconciliation-runs/{id}/leakage-cases", handler.ListLeakageCasesByRun)

	// ─── Leakage Cases ───────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/leakage-cases", handler.OpenLeakageCase)
	mux.HandleFunc("GET /v1/leakage-cases", handler.ListLeakageCases)
	mux.HandleFunc("GET /v1/leakage-cases/dashboard", handler.GetLeakageDashboard)
	mux.HandleFunc("GET /v1/leakage-cases/{id}", handler.GetLeakageCase)
	mux.HandleFunc("POST /v1/leakage-cases/{id}/investigate", handler.InvestigateCase)
	mux.HandleFunc("POST /v1/leakage-cases/{id}/resolve", handler.ResolveCase)
	mux.HandleFunc("POST /v1/leakage-cases/{id}/write-off", handler.WriteOffCase)
	mux.HandleFunc("POST /v1/leakage-cases/{id}/false-positive", handler.MarkFalsePositive)

	// ─── Assurance Rules ─────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/assurance-rules", handler.CreateRule)
	mux.HandleFunc("GET /v1/assurance-rules", handler.ListRules)
	mux.HandleFunc("GET /v1/assurance-rules/active", handler.ListActiveRules)
	mux.HandleFunc("GET /v1/assurance-rules/{id}", handler.GetRule)
	mux.HandleFunc("PUT /v1/assurance-rules/{id}", handler.UpdateRuleConfig)
	mux.HandleFunc("POST /v1/assurance-rules/{id}/activate", handler.ActivateRule)
	mux.HandleFunc("POST /v1/assurance-rules/{id}/disable", handler.DisableRule)
	mux.HandleFunc("POST /v1/assurance-rules/{id}/archive", handler.ArchiveRule)

	// ─── Middleware Chain ────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health stays public — auth + tenant guard are skipped for it.
	authed := RequireTenantID(mux)
	authed = RequireDomain("revenueAssurance")(authed)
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

	return &HTTPServer{
		server:  srv,
		logger:  logger,
		handler: handler,
		cfg:     cfg,
	}
}

// Start begins listening for HTTP connections.
func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	return s.server.ListenAndServe()
}

// Shutdown gracefully shuts down the HTTP server.
func (s *HTTPServer) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
