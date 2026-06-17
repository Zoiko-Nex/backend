package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"
)

type Server struct{ srv *http.Server }

func NewServer(
	addr string,
	logger *slog.Logger,
	pool *pgxpool.Pool,
	iUC ingestionUC.Usecase,
	rUC ratingUC.Usecase,
	sUC suspenseUC.Usecase,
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

	tenantChain := TenantContextMiddleware(RequireTenantID(mux))

	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"status":"ok","service":"usage-ingestion-mediation"}`)
	})
	root.HandleFunc("GET /healthz", PingHandler(pool))
	root.Handle("/", tenantChain)

	chain := RecoveryMiddleware(logger)(
		LoggingMiddleware(logger)(
			CORSMiddleware(
				CorrelationIDMiddleware(root),
			),
		),
	)

	return &Server{
		srv: &http.Server{
			Addr:         addr,
			Handler:      chain,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 30 * time.Second,
			IdleTimeout:  60 * time.Second,
		},
	}
}

func (s *Server) Start() error          { return s.srv.ListenAndServe() }
func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }
