package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/finance-fabric-ledger/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	standard := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(RecoveryMiddleware(logger)(LoggingMiddleware(logger)(h)))
	}

	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		return standard(auth(RequireScope("ledger")(RequireTenantID(h))))
	}

	mux.Handle("GET /health", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"finance-fabric-ledger"}`))
	})))

	// Journal Entries
	mux.Handle("POST /v1/journal-entries", tenant(http.HandlerFunc(handler.PostJournalEntry)))
	mux.Handle("GET /v1/journal-entries", tenant(http.HandlerFunc(handler.ListJournalEntries)))
	mux.Handle("GET /v1/journal-entries/{id}", tenant(http.HandlerFunc(handler.GetJournalEntry)))
	mux.Handle("POST /v1/journal-entries/{id}/reversal", tenant(http.HandlerFunc(handler.PostReversal)))

	// Ledger Lines — query by account_code
	mux.Handle("GET /v1/ledger-lines", tenant(http.HandlerFunc(handler.GetLedgerLines)))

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
	s.logger.Info("HTTP server listening", slog.String("addr", s.server.Addr))
	return s.server.ListenAndServe()
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
