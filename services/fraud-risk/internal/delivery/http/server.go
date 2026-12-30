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
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health Check (public — no auth) ──────────────────────────────────────
	mux.Handle("GET /health", health)

	// ─── Fraud Case Routes ────────────────────────────────────────────────────
	mux.Handle("POST /v1/fraud-cases", requireAction("fraud:write", handler.OpenCase))
	mux.Handle("GET /v1/fraud-cases", requireAction("fraud:read", handler.ListCases))
	mux.Handle("GET /v1/fraud-cases/dashboard", requireAction("fraud:read", handler.GetDashboard))
	mux.Handle("GET /v1/fraud-cases/sim-swap-metrics", requireAction("fraud:read", handler.GetSIMSwapMetrics))
	mux.Handle("GET /v1/fraud-cases/{id}", requireAction("fraud:read", handler.GetCase))
	mux.Handle("POST /v1/fraud-cases/{id}/investigate", requireAction("fraud:write", handler.InvestigateCase))
	mux.Handle("POST /v1/fraud-cases/{id}/escalate", requireAction("fraud:write", handler.EscalateCase))
	mux.Handle("POST /v1/fraud-cases/{id}/resolve", requireAction("fraud:write", handler.ResolveCase))
	mux.Handle("POST /v1/fraud-cases/{id}/false-positive", requireAction("fraud:write", handler.MarkFalsePositive))
	mux.Handle("POST /v1/fraud-cases/{id}/close", requireAction("fraud:write", handler.CloseCase))
	mux.Handle("PATCH /v1/fraud-cases/{id}/risk-score", requireAction("fraud:write", handler.UpdateRiskScore))
	mux.Handle("POST /v1/open-case-checks", requirePlatformService(ScopeCaseCheck, handler.CheckOpenCase))
	mux.Handle("GET /v1/customer-records/{id}/fraud-cases", requirePlatformService(ScopeCustomerRecord, handler.ListCustomerCases))
	mux.Handle("GET /v1/fraud-cases/{id}/signals", requireAction("fraud:read", handler.ListSignalsByCase))

	// ─── Risk Signal Routes ───────────────────────────────────────────────────
	mux.Handle("POST /v1/risk-signals", requireAction("fraud:write", handler.IngestSignal))
	mux.Handle("GET /v1/risk-signals", requireAction("fraud:read", handler.ListSignals))

	// ─── Fraud Rule Routes ────────────────────────────────────────────────────
	mux.Handle("POST /v1/fraud-rules", requireAction("fraud:write", handler.CreateRule))
	mux.Handle("GET /v1/fraud-rules", requireAction("fraud:read", handler.ListRules))
	mux.Handle("GET /v1/fraud-rules/active", requireAction("fraud:read", handler.ListActiveRules))
	mux.Handle("GET /v1/fraud-rules/{id}", requireAction("fraud:read", handler.GetRule))
	mux.Handle("PUT /v1/fraud-rules/{id}", requireAction("fraud:write", handler.UpdateRuleConfig))
	mux.Handle("POST /v1/fraud-rules/{id}/activate", requireAction("fraud:write", handler.ActivateRule))
	mux.Handle("POST /v1/fraud-rules/{id}/disable", requireAction("fraud:write", handler.DisableRule))
	mux.Handle("POST /v1/fraud-rules/{id}/archive", requireAction("fraud:write", handler.ArchiveRule))

	if handler.reports != nil {
		handler.reports.routes(mux)
	}

	// ─── Middleware Chain ─────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health and /v1/public/ need no sign-in: auth and tenant guard are skipped.
	authed := RequireTenantID(mux)
	authed = AuthMiddleware(verifier)(authed)

	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublic(r.URL.Path) {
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
