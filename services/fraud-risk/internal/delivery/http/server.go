package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/fraud-risk/internal/config"
)

// HTTPServer wraps the standard library HTTP server with ZoikoNex conventions.
type HTTPServer struct {
	server  *http.Server
	logger  *slog.Logger
	handler *HTTPHandler
	cfg     config.Config
}

// NewHTTPServer creates a fully wired HTTP server with all fraud-risk REST routes.
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health Check (public — no auth) ──────────────────────────────────────
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "healthy", "service": "fraud-risk"})
	})

	// ─── Fraud Case Routes ────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/fraud-cases", handler.OpenCase)
	mux.HandleFunc("GET /v1/fraud-cases", handler.ListCases)
	mux.HandleFunc("GET /v1/fraud-cases/dashboard", handler.GetDashboard)
	mux.HandleFunc("GET /v1/fraud-cases/{id}", handler.GetCase)
	mux.HandleFunc("POST /v1/fraud-cases/{id}/investigate", handler.InvestigateCase)
	mux.HandleFunc("POST /v1/fraud-cases/{id}/escalate", handler.EscalateCase)
	mux.HandleFunc("POST /v1/fraud-cases/{id}/resolve", handler.ResolveCase)
	mux.HandleFunc("POST /v1/fraud-cases/{id}/false-positive", handler.MarkFalsePositive)
	mux.HandleFunc("POST /v1/fraud-cases/{id}/close", handler.CloseCase)
	mux.HandleFunc("PATCH /v1/fraud-cases/{id}/risk-score", handler.UpdateRiskScore)
	mux.HandleFunc("GET /v1/fraud-cases/{id}/signals", handler.ListSignalsByCase)

	// ─── Risk Signal Routes ───────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/risk-signals", handler.IngestSignal)
	mux.HandleFunc("GET /v1/risk-signals", handler.ListSignals)

	// ─── Fraud Rule Routes ────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/fraud-rules", handler.CreateRule)
	mux.HandleFunc("GET /v1/fraud-rules", handler.ListRules)
	mux.HandleFunc("GET /v1/fraud-rules/active", handler.ListActiveRules)
	mux.HandleFunc("GET /v1/fraud-rules/{id}", handler.GetRule)
	mux.HandleFunc("PUT /v1/fraud-rules/{id}", handler.UpdateRuleConfig)
	mux.HandleFunc("POST /v1/fraud-rules/{id}/activate", handler.ActivateRule)
	mux.HandleFunc("POST /v1/fraud-rules/{id}/disable", handler.DisableRule)
	mux.HandleFunc("POST /v1/fraud-rules/{id}/archive", handler.ArchiveRule)

	// ─── Middleware Chain ─────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health stays public — auth + tenant guard are skipped for it.
	authed := RequireTenantID(mux)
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
