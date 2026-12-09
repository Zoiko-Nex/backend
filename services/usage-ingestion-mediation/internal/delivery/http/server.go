package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/config"
	"zoikonex/usage-ingestion-mediation/internal/delivery/http/middleware"
	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"
)

type Server struct {
	server  *http.Server
	logger  *slog.Logger
	handler *Handler
	cfg     config.Config
}

func NewServer(
	cfg config.Config,
	logger *slog.Logger,
	pool *pgxpool.Pool,
	iUC ingestionUC.Usecase,
	rUC ratingUC.Usecase,
	sUC suspenseUC.Usecase,
	verifier *JWTVerifier, // This remains as verifier implementation
	idempotency IdempotencyStore,
	health http.Handler,) *Server {
	h := NewHandler(logger, iUC, rUC, sUC)

	mux := http.NewServeMux()

	// ── Health ────────────────────────────────────────────────────────────────
	mux.Handle("GET /health", health)
	mux.Handle("GET /healthz", health)

	// ── Ingestion ──────────────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/usage/ingest", h.Ingest)

	// ── Normalised Records ─────────────────────────────────────────────────────
	mux.HandleFunc("GET /v1/usage/normalised", h.ListNormalised) // Added for PR requirement
	mux.HandleFunc("POST /v1/usage/normalised/{id}/rate", h.RateRecord)

	// ── Rated Records ──────────────────────────────────────────────────────────
	mux.HandleFunc("GET /v1/usage/rated", h.ListRated)
	mux.HandleFunc("GET /v1/usage/rated/{id}", h.GetRated)

	// ── Suspense Queue ─────────────────────────────────────────────────────────
	mux.HandleFunc("GET /v1/usage/suspense", h.ListSuspense)
	mux.HandleFunc("GET /v1/usage/suspense/{id}", h.GetSuspense)
	// Remediation. These two were exercised by the service's own tests but had
	// never been registered, so every call fell through to a 404.
	mux.HandleFunc("POST /v1/usage/suspense/{id}/review", h.ReviewSuspense)
	mux.HandleFunc("POST /v1/usage/suspense/{id}/write-off", h.WriteOffSuspense)
	mux.HandleFunc("POST /v1/usage/suspense/{id}/recycle", h.RecycleSuspense)

	// ── Middleware Chain ────────────────────────────────────────────────────────
	// Sequence: Security -> CorrelationID -> Gzip -> Auth -> TenantGuard -> Handler
	var root http.Handler = middleware.PaginationGuardMiddleware(mux)
	root = middleware.GzipMiddleware(root)
	// Order matters: RequireTenantID reads the tenant that AuthMiddleware binds
	// from the verified JWT, so Auth MUST run first. Middlewares execute
	// outermost-first, and the last wrap is the outermost — so RequireTenantID
	// is wrapped first (inner) and AuthMiddleware last (outer/runs first).
	root = RequireTenantID(root)
	root = AuthMiddleware(verifier)(root) // Local verifier bound to domain-specific context
	root = CorrelationIDMiddleware(root) // binds the id into the context for logs, error envelopes and repositories
	root = middleware.SecurityHeadersMiddleware(root)
	root = LoggingMiddleware(logger)(root)
	root = RecoveryMiddleware(logger)(root)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      root,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second, // Increased for large ingestion batches
		IdleTimeout:  120 * time.Second,
	}

	return &Server{
		server:  srv,
		logger:  logger,
		handler: h,
		cfg:     cfg,
	}
}

func (s *Server) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	return s.server.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
