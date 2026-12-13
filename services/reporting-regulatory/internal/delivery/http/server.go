package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/reporting-regulatory/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
	cfg    config.Config
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, idempotency IdempotencyStore, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ── Regulatory Export routes ───────────────────────────────────────────────
	mux.Handle("POST /v1/exports", requireAction("reporting:write", handler.CreateExport))
	mux.Handle("GET /v1/exports", requireAction("reporting:read", handler.ListExports))
	mux.Handle("GET /v1/exports/{id}", requireAction("reporting:read", handler.GetExport))
	mux.Handle("POST /v1/exports/{id}/ready", requireAction("reporting:write", handler.MarkReady))
	mux.Handle("POST /v1/exports/{id}/submit", requireAction("reporting:write", handler.Submit))
	mux.Handle("POST /v1/exports/{id}/acknowledge", requireAction("reporting:write", handler.Acknowledge))
	mux.Handle("POST /v1/exports/{id}/fail", requireAction("reporting:write", handler.Fail))

	// ── Auth chain — tenant/brand from JWT only (never a header) ──────────────
	authed := RequireTenantID(mux)
	authed = AuthMiddleware(verifier)(authed)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/healthz":
			health.ServeHTTP(w, r)
			return
		case "/v1/dev/token":
			// Dev-only: mint a signed JWT for smoke testing (unavailable in JWKS federation mode).
			t, err := verifier.SignToken(JWTClaims{
				TenantID: "10000000-0000-0000-0000-000000000001",
				BrandID:  "20000000-0000-0000-0000-000000000001",
				Sub:      "dev-smoke-test",
				Email:    "dev@zoikonex.local",
				Roles:    []string{"role_tenant_admin"},
				Exp:      time.Now().Add(time.Hour).Unix(),
			})
			if err != nil {
				writeError(w, r, http.StatusForbidden, "DEV_TOKEN_UNAVAILABLE", err.Error(), false)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"token": t})
			return
		}
		authed.ServeHTTP(w, r)
	})

	root = CorrelationIDMiddleware(root)
	root = IdempotencyMiddleware(idempotency)(root)
	root = LoggingMiddleware(logger)(root)
	root = CORSMiddleware(cfg.AllowedOrigins)(root)
	root = RecoveryMiddleware(logger)(root)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      root,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	return &HTTPServer{server: srv, logger: logger, cfg: cfg}
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("stopping REST HTTP Gateway")
	return s.server.Shutdown(ctx)
}
