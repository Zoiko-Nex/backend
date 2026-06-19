package http

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/integration-ecosystem/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

// HTTPServer wraps the standard library HTTP server.
type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
	cfg    config.Config
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, idempotency IdempotencyStore) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Routes ───────────────────────────────────────────────────────────────

	// Connectors
	mux.HandleFunc("POST /v1/connectors", handler.RegisterConnector)
	mux.HandleFunc("GET /v1/connectors", handler.ListConnectors)
	mux.HandleFunc("GET /v1/connectors/{id}", handler.GetConnector)
	mux.HandleFunc("POST /v1/connectors/{id}/activate", handler.ActivateConnector)
	mux.HandleFunc("POST /v1/connectors/{id}/suspend", handler.SuspendConnector)
	mux.HandleFunc("POST /v1/connectors/{id}/retire", handler.RetireConnector)

	// Dead Letter Queue
	mux.HandleFunc("POST /v1/dlq", handler.EnqueueDLQ)
	mux.HandleFunc("GET /v1/dlq", handler.ListDLQ)
	mux.HandleFunc("GET /v1/dlq/{id}", handler.GetDLQRecord)
	mux.HandleFunc("POST /v1/dlq/{id}/reprocess", handler.ReprocessDLQ)
	mux.HandleFunc("POST /v1/dlq/{id}/write-off", handler.WriteOffDLQ)

	// ── Middleware Chain ────────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health stays public — auth + tenant guard are skipped for it.
	authed := RequireTenantID(mux)
	authed = AuthMiddleware(verifier)(authed)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Public routes — no auth. Everything else falls through to the JWT chain.
		switch r.URL.Path {
		case "/health":
			writeJSON(w, http.StatusOK, map[string]string{"status": "healthy", "service": "integration-ecosystem"})
			return
		case "/swagger":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(swaggerHTML)
			return
		case "/swagger/openapi.yaml":
			w.Header().Set("Content-Type", "application/x-yaml")
			_, _ = w.Write(openapiYAML)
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
