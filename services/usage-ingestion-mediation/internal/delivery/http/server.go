package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/config"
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
	verifier *JWTVerifier,
	idempotency IdempotencyStore,
) *Server {
	h := NewHandler(logger, iUC, rUC, sUC)

	mux := http.NewServeMux()

	// ── Ingestion ──────────────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/usage/ingest", h.Ingest)

	// ── Normalised Records ─────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/usage/normalised/{id}/rate", h.RateRecord)

	// ── Rated Records ──────────────────────────────────────────────────────────
	mux.HandleFunc("GET /v1/usage/rated", h.ListRated)
	mux.HandleFunc("GET /v1/usage/rated/{id}", h.GetRated)

	// ── Suspense Queue ─────────────────────────────────────────────────────────
	mux.HandleFunc("GET /v1/usage/suspense", h.ListSuspense)
	mux.HandleFunc("GET /v1/usage/suspense/{id}", h.GetSuspense)
	mux.HandleFunc("POST /v1/usage/suspense/{id}/review", h.AssignSuspenseForReview)
	mux.HandleFunc("POST /v1/usage/suspense/{id}/recycle", h.RecycleSuspense)
	mux.HandleFunc("POST /v1/usage/suspense/{id}/write-off", h.WriteOffSuspense)

	// ── Middleware Chain ────────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health and /healthz stay public — auth + tenant guard are skipped for them.
	authed := RequireTenantID(mux)
	authed = AuthMiddleware(verifier)(authed)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, http.StatusOK, map[string]string{"status": "healthy", "service": "usage-ingestion-mediation"})
		case "/healthz":
			PingHandler(pool)(w, r)
		default:
			authed.ServeHTTP(w, r)
		}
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
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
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
