package http

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, pool *pgxpool.Pool) *HTTPServer {
	mux := http.NewServeMux()

	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standard := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(h)))
	}

	// authed chain: Recovery -> Logging -> Auth (JWT) -> Tenant Enforcement -> Scope Enforcement
	authed := func(requiredScope string) func(http.Handler) http.Handler {
		return func(h http.Handler) http.Handler {
			auth := AuthMiddleware(verifier)
			scope := RequireScope(requiredScope)
			return standard(auth(RequireTenantID(scope(h))))
		}
	}

	// ─── Documentation ────────────────────────────────────────────────────────
	mux.Handle("GET /swagger/openapi.yaml", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(openapiYAML)
	})))
	mux.Handle("GET /swagger", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	})))

	// ─── Health ───────────────────────────────────────────────────────────────
	// Production-level health check pings the database
	mux.Handle("GET /health", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		dbStatus := "up"
		httpStatus := http.StatusOK
		if err := pool.Ping(ctx); err != nil {
			dbStatus = "down"
			httpStatus = http.StatusServiceUnavailable
			logger.ErrorContext(ctx, "health check: database down", slog.String("error", err.Error()))
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(httpStatus)
		_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"ok","service":"rating-charging","database":"%s"}`, dbStatus)))
	})))

	// ─── Dev Helper ───────────────────────────────────────────────────────────
	// Only enabled if explicitly in dev mode AND no identity provider is configured
	isDev := cfg.Env == "development" || cfg.Env == "local" || cfg.Env == "dev"
	if isDev && verifier.jwksURL == "" {
		mux.Handle("POST /dev/token", standard(handler.GenerateDevToken(verifier)))
	}

	// ─── API Routes ───────────────────────────────────────────────────────────
	mux.Handle("POST /v1/balance-accounts", authed("scope_rating_admin")(http.HandlerFunc(handler.CreateBalanceAccount)))
	mux.Handle("POST /v1/prepaid/reserve", authed("scope_rating_ocs")(http.HandlerFunc(handler.ReservePrepaid)))
	mux.Handle("POST /v1/prepaid/debit", authed("scope_rating_ocs")(http.HandlerFunc(handler.DebitPrepaid)))
	mux.Handle("POST /v1/postpaid/rate", authed("scope_rating_internal")(http.HandlerFunc(handler.RatePostpaid)))

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("Rating & Charging HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping Rating & Charging HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
