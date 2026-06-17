package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/partner-settlement/internal/config"
)

type HTTPServer struct {
	server  *http.Server
	logger  *slog.Logger
	handler *HTTPHandler
	cfg     config.Config
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health ──────────────────────────────────────────────────────────────
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "healthy",
			"service": "partner-settlement",
		})
	})

	// ─── Partner Cost Lines ──────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/partner-cost-lines", handler.RecordCostLine)
	mux.HandleFunc("GET /v1/partner-cost-lines", handler.ListCostLines)
	mux.HandleFunc("GET /v1/partner-cost-lines/sum-by-partner", handler.SumByPartner)
	mux.HandleFunc("GET /v1/partner-cost-lines/sum-by-type", handler.SumBySettlementType)
	mux.HandleFunc("GET /v1/partner-cost-lines/{id}", handler.GetCostLine)
	mux.HandleFunc("POST /v1/partner-cost-lines/{id}/reverse", handler.ReverseCostLine)

	// ─── Settlement Runs ─────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/settlement-runs", handler.CreateRun)
	mux.HandleFunc("GET /v1/settlement-runs", handler.ListRuns)
	mux.HandleFunc("GET /v1/settlement-runs/dashboard", handler.GetRunDashboard)
	mux.HandleFunc("GET /v1/settlement-runs/{id}", handler.GetRun)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/close", handler.CloseRun)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/generate-statement", handler.GenerateStatement)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/approve", handler.ApproveRun)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/initiate-payment", handler.InitiatePayment)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/settle", handler.SettleRun)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/dispute", handler.DisputeRun)
	mux.HandleFunc("POST /v1/settlement-runs/{id}/adjustment-pending", handler.MarkAdjustmentPending)
	mux.HandleFunc("GET /v1/settlement-runs/{id}/disputes", handler.ListRunDisputes)

	// ─── Settlement Disputes ─────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/settlement-disputes", handler.OpenDispute)
	mux.HandleFunc("GET /v1/settlement-disputes", handler.ListDisputes)
	mux.HandleFunc("GET /v1/settlement-disputes/dashboard", handler.GetDisputeDashboard)
	mux.HandleFunc("GET /v1/settlement-disputes/{id}", handler.GetDispute)
	mux.HandleFunc("POST /v1/settlement-disputes/{id}/investigate", handler.InvestigateDispute)
	mux.HandleFunc("POST /v1/settlement-disputes/{id}/resolve", handler.ResolveDispute)
	mux.HandleFunc("POST /v1/settlement-disputes/{id}/reject", handler.RejectDispute)
	mux.HandleFunc("POST /v1/settlement-disputes/{id}/escalate", handler.EscalateDispute)

	// ─── Middleware Chain ────────────────────────────────────────────────────
	var h http.Handler = mux
	h = RequireTenantID(h)
	h = TenantContextMiddleware(h)
	h = CorrelationIDMiddleware(h)
	h = IdempotencyMiddleware(handler.idempotency)(h)
	h = LoggingMiddleware(logger)(h)
	h = CORSMiddleware(cfg.AllowedOrigins)(h)
	h = RecoveryMiddleware(logger)(h)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      h,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{
		server:  srv,
		logger:  logger,
		handler: handler,
		cfg:     cfg,
	}
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	return s.server.ListenAndServe()
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
