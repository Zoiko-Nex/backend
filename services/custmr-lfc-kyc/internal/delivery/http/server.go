package http

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/custmr-lfc-kyc/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, h *HTTPHandler, logger *slog.Logger, verifier *JWTVerifier, pool *pgxpool.Pool) *HTTPServer {
	mux := http.NewServeMux()

	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standard := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(h)))
	}

	authed := func(scope string) func(http.Handler) http.Handler {
		return func(h http.Handler) http.Handler {
			auth := AuthMiddleware(verifier)
			s := RequireScope(scope)
			return standard(auth(RequireTenantID(s(h))))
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
		_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"ok","service":"custmr-lfc-kyc","database":"%s"}`, dbStatus)))
	})))

	// ─── Dev Helper ───────────────────────────────────────────────────────────
	isDev := cfg.Env == "development" || cfg.Env == "local" || cfg.Env == "dev"
	if isDev && verifier.jwksURL == "" {
		mux.Handle("POST /dev/token", standard(h.GenerateDevToken(verifier)))
	}

	// KYC Cases
	mux.Handle("POST /v1/kyc/cases", authed("scope_kyc_write")(http.HandlerFunc(h.CreateCase)))
	mux.Handle("GET /v1/kyc/cases", authed("scope_kyc_read")(http.HandlerFunc(h.ListCases)))
	mux.Handle("GET /v1/kyc/cases/{id}", authed("scope_kyc_read")(http.HandlerFunc(h.GetCase)))
	mux.Handle("PATCH /v1/kyc/cases/{id}", authed("scope_kyc_write")(http.HandlerFunc(h.UpdateCase)))
	mux.Handle("GET /v1/kyc/customers/{customer_id}/case", authed("scope_kyc_read")(http.HandlerFunc(h.GetCaseByCustomer)))

	// Documents
	mux.Handle("POST /v1/kyc/documents", authed("scope_kyc_write")(http.HandlerFunc(h.UploadDocument)))
	mux.Handle("GET /v1/kyc/documents/{id}", authed("scope_kyc_read")(http.HandlerFunc(h.GetDocument)))
	mux.Handle("PATCH /v1/kyc/documents/{id}", authed("scope_kyc_write")(http.HandlerFunc(h.UpdateDocument)))
	mux.Handle("GET /v1/kyc/cases/{case_id}/documents", authed("scope_kyc_read")(http.HandlerFunc(h.ListDocumentsByCase)))

	// Lifecycle events
	mux.Handle("GET /v1/kyc/customers/{customer_id}/lifecycle", authed("scope_kyc_read")(http.HandlerFunc(h.ListLifecycleEvents)))

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("KYC & Lifecycle HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping KYC & Lifecycle HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
