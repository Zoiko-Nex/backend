package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/fraud-risk/internal/config"
)

// HTTPServer wraps the standard library HTTP server with ZoikoNex conventions.
type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

// NewHTTPServer creates a fully wired HTTP server with all fraud-risk REST routes.
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Middleware Chain helpers ──────────────────────────────────────────
	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standardChain := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(h)))
	}

	tenantChain := func(h http.Handler) http.Handler {
		return standardChain(TenantContextMiddleware(RequireTenantID(h)))
	}

	// ─── Health Check ─────────────────────────────────────────────────────
	mux.Handle("GET /health", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"healthy","service":"fraud-risk"}`))
	})))

	// ─── Fraud Case Routes (v2.3 Plural Noun Resources) ──────────────────
	mux.Handle("POST /v1/fraud-cases", tenantChain(http.HandlerFunc(handler.OpenCase)))
	mux.Handle("GET /v1/fraud-cases", tenantChain(http.HandlerFunc(handler.ListCases)))
	mux.Handle("GET /v1/fraud-cases/dashboard", tenantChain(http.HandlerFunc(handler.GetDashboard)))
	mux.Handle("GET /v1/fraud-cases/{id}", tenantChain(http.HandlerFunc(handler.GetCase)))
	mux.Handle("POST /v1/fraud-cases/{id}/investigate", tenantChain(http.HandlerFunc(handler.InvestigateCase)))
	mux.Handle("POST /v1/fraud-cases/{id}/escalate", tenantChain(http.HandlerFunc(handler.EscalateCase)))
	mux.Handle("POST /v1/fraud-cases/{id}/resolve", tenantChain(http.HandlerFunc(handler.ResolveCase)))
	mux.Handle("POST /v1/fraud-cases/{id}/false-positive", tenantChain(http.HandlerFunc(handler.MarkFalsePositive)))
	mux.Handle("POST /v1/fraud-cases/{id}/close", tenantChain(http.HandlerFunc(handler.CloseCase)))
	mux.Handle("PATCH /v1/fraud-cases/{id}/risk-score", tenantChain(http.HandlerFunc(handler.UpdateRiskScore)))
	mux.Handle("GET /v1/fraud-cases/{id}/signals", tenantChain(http.HandlerFunc(handler.ListSignalsByCase)))

	// ─── Risk Signal Routes ──────────────────────────────────────────────
	mux.Handle("POST /v1/risk-signals", tenantChain(http.HandlerFunc(handler.IngestSignal)))
	mux.Handle("GET /v1/risk-signals", tenantChain(http.HandlerFunc(handler.ListSignals)))

	// ─── Fraud Rule Routes ───────────────────────────────────────────────
	mux.Handle("POST /v1/fraud-rules", tenantChain(http.HandlerFunc(handler.CreateRule)))
	mux.Handle("GET /v1/fraud-rules", tenantChain(http.HandlerFunc(handler.ListRules)))
	mux.Handle("GET /v1/fraud-rules/active", tenantChain(http.HandlerFunc(handler.ListActiveRules)))
	mux.Handle("GET /v1/fraud-rules/{id}", tenantChain(http.HandlerFunc(handler.GetRule)))
	mux.Handle("PUT /v1/fraud-rules/{id}", tenantChain(http.HandlerFunc(handler.UpdateRuleConfig)))
	mux.Handle("POST /v1/fraud-rules/{id}/activate", tenantChain(http.HandlerFunc(handler.ActivateRule)))
	mux.Handle("POST /v1/fraud-rules/{id}/disable", tenantChain(http.HandlerFunc(handler.DisableRule)))
	mux.Handle("POST /v1/fraud-rules/{id}/archive", tenantChain(http.HandlerFunc(handler.ArchiveRule)))

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}

	return &HTTPServer{
		server: srv,
		logger: logger,
	}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("REST HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping REST HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
