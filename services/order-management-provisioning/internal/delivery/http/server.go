package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/order-management-provisioning/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	standard := func(h http.Handler) http.Handler {
		return GzipMiddleware(CorrelationIDMiddleware(RecoveryMiddleware(logger)(LoggingMiddleware(logger)(h))))
	}

	// Authenticated, tenant-scoped chain — tenant/brand come from the verified JWT,
	// never a header. RequireTenantID is a defensive guard for a tokenless claim.
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireScope("order")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// Health
	mux.Handle("GET /health", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"order-management-provisioning"}`))
	})))

	// Orders
	mux.Handle("POST /v1/orders", tenant(http.HandlerFunc(handler.CreateOrder)))
	mux.Handle("GET /v1/orders/{id}", tenant(http.HandlerFunc(handler.GetOrder)))
	mux.Handle("PATCH /v1/orders/{id}", tenant(http.HandlerFunc(handler.UpdateOrder)))
	mux.Handle("POST /v1/orders/{id}/items", tenant(http.HandlerFunc(handler.AddOrderItem)))
	mux.Handle("GET /v1/orders/{id}/items", tenant(http.HandlerFunc(handler.ListOrderItems)))

	// Orders nested under account / customer
	mux.Handle("GET /v1/accounts/{id}/orders", tenant(http.HandlerFunc(handler.ListOrdersByAccount)))
	mux.Handle("GET /v1/customers/{id}/orders", tenant(http.HandlerFunc(handler.ListOrdersByCustomer)))

	// Provisioning
	mux.Handle("POST /v1/provisioning", tenant(http.HandlerFunc(handler.CreateProvisioning)))
	mux.Handle("GET /v1/provisioning/{id}", tenant(http.HandlerFunc(handler.GetProvisioning)))
	mux.Handle("PATCH /v1/provisioning/{id}", tenant(http.HandlerFunc(handler.UpdateProvisioning)))

	// SIMs
	mux.Handle("POST /v1/sims", tenant(http.HandlerFunc(handler.AddSIM)))
	mux.Handle("GET /v1/sims/{id}", tenant(http.HandlerFunc(handler.GetSIM)))
	mux.Handle("PATCH /v1/sims/{id}", tenant(http.HandlerFunc(handler.UpdateSIM)))
	mux.Handle("GET /v1/customers/{id}/sims", tenant(http.HandlerFunc(handler.ListSIMsByCustomer)))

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
