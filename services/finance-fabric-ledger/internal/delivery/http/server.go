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

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	standard := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(RecoveryMiddleware(logger)(LoggingMiddleware(logger)(h)))
	}

	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		return standard(auth(RequireDomain("finance")(RequireTenantID(h))))
	}

	mux.Handle("GET /health", health)

	// Journal Entries
	mux.Handle("POST /v1/journal-entries", tenant(http.HandlerFunc(handler.PostJournalEntry)))
	mux.Handle("GET /v1/journal-entries", tenant(http.HandlerFunc(handler.ListJournalEntries)))
	mux.Handle("GET /v1/journal-entries/{id}", tenant(http.HandlerFunc(handler.GetJournalEntry)))
	mux.Handle("POST /v1/journal-entries/{id}/reversal", tenant(http.HandlerFunc(handler.PostReversal)))

	// Closed months. Closing one needs its own permission, not finance:write.
	period := func(h http.HandlerFunc) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireScope(actionPeriod)(RequireTenantID(h))))
	}
	mux.Handle("GET /v1/accounting-periods", tenant(http.HandlerFunc(handler.ListPeriodChanges)))
	mux.Handle("POST /v1/accounting-periods/{period}/close", period(handler.ChangePeriod(true)))
	mux.Handle("POST /v1/accounting-periods/{period}/reopen", period(handler.ChangePeriod(false)))
	mux.Handle("POST /v1/closed-period-checks", standard(AuthMiddleware(verifier)(http.HandlerFunc(handler.CheckPeriod))))

	// Ledger Lines — query by account_code
	mux.Handle("GET /v1/ledger-lines", tenant(http.HandlerFunc(handler.GetLedgerLines)))

	// Reconciliation read (INT-REC-001 third leg). Same tenant guard as every
	// other route: a caller sees its own tenant's entries and no others, and the
	// tenant comes from the verified JWT rather than a parameter.
	mux.Handle("GET /v1/reconciliation/journal-entries", tenant(http.HandlerFunc(handler.ListForReconciliation)))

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
