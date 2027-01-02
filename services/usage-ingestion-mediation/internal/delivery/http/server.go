package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	carrierusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/carrierusage"
	lineusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/lineusage"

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
	cUC carrierusageUC.Usecase,
	lineUsage *lineusageUC.Usecase,
	verifier *JWTVerifier, // This remains as verifier implementation
	idempotency IdempotencyStore,
	health http.Handler) *Server {
	h := NewHandler(logger, iUC, rUC, sUC, cUC)
	h.LineUsage = lineUsage

	mux := http.NewServeMux()

	// records guards reads that show customers' own usage.
	seesRecords := customerRecords(logger)
	records := func(h http.HandlerFunc) http.Handler { return requireAction("usage:read", seesRecords(h).ServeHTTP) }

	// ── Health ────────────────────────────────────────────────────────────────
	mux.Handle("GET /health", health)
	mux.Handle("GET /healthz", health)

	// ── Ingestion ──────────────────────────────────────────────────────────────
	mux.Handle("POST /v1/usage/ingest", requireAction("usage:write", h.Ingest))

	// ── Normalised Records ─────────────────────────────────────────────────────
	mux.Handle("GET /v1/usage/normalised", records(h.ListNormalised))
	mux.Handle("POST /v1/usage/normalised/{id}/rate", requireAction("usage:write", h.RateRecord))

	// ── Rated Records ──────────────────────────────────────────────────────────
	mux.Handle("GET /v1/usage/rated", records(h.ListRated))
	mux.Handle("GET /v1/usage/rated/{id}", records(h.GetRated))

	// ── Suspense Queue ─────────────────────────────────────────────────────────
	mux.Handle("GET /v1/usage/suspense", records(h.ListSuspense))
	mux.Handle("GET /v1/usage/suspense/{id}", records(h.GetSuspense))
	// Remediation. These two were exercised by the service's own tests but had
	// never been registered, so every call fell through to a 404.
	mux.Handle("POST /v1/usage/suspense/{id}/review", requireAction("usage:write", h.ReviewSuspense))
	mux.Handle("POST /v1/usage/suspense/{id}/write-off", requireAction("usage:write", h.WriteOffSuspense))
	mux.Handle("POST /v1/usage/suspense/{id}/recycle", requireAction("usage:write", h.RecycleSuspense))

	// Carrier usage (MVNO-C business flows, section 6).
	mux.Handle("POST /v1/usage/carrier-usage/refresh", requireAction("usage:write", h.RefreshCarrierUsage))
	mux.Handle("GET /v1/usage/carrier-usage", records(h.GetCarrierUsage))

	// Totals of ordering's daily readings (issue #114).
	mux.Handle("GET /v1/usage/figures", requireAction("usage:read", h.UsageFigures))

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
	root = CorrelationIDMiddleware(root)  // binds the id into the context for logs, error envelopes and repositories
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
