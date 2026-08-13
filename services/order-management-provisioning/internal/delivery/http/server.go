package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"zoikonex/order-management-provisioning/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler, idemStore idempotency.Store) *HTTPServer {
	mux := http.NewServeMux()

	standard := func(h http.Handler) http.Handler {
		return GzipMiddleware(CorrelationIDMiddleware(RecoveryMiddleware(logger)(LoggingMiddleware(logger)(h))))
	}

	// Authenticated, tenant-scoped chain — tenant/brand come from the verified
	// JWT for every caller EXCEPT a platform-admin-role caller explicitly
	// overriding via X-Tenant-ID (see AuthMiddleware's platform admin
	// override, used by the platform console's cross-tenant activity view).
	// RequireTenantID is a defensive guard for a tokenless claim.
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireScope("order")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// idempotent = tenant chain + P1-4 idempotency enforcement, applied only to
	// mutating routes. A client-supplied Idempotency-Key is required, and a retried
	// request returns the cached response instead of creating a duplicate record.
	// This service stores the tenant under pgstore.TenantIDKey (not the platform
	// contextkeys package), so we pass an explicit tenant resolver.
	idemMW := idempotency.Middleware(idemStore, func(r *http.Request) string {
		return GetTenantID(r.Context())
	}, writeErrorReq)
	idempotent := func(h http.HandlerFunc) http.Handler {
		return tenant(idemMW(h))
	}

	// Health
	mux.Handle("GET /health", health)

	// Orders — mutations require an Idempotency-Key (P1-4); reads do not.
	mux.Handle("POST /v1/orders", idempotent(handler.CreateOrder))
	mux.Handle("GET /v1/orders", tenant(http.HandlerFunc(handler.ListOrders)))
	mux.Handle("GET /v1/orders/{id}", tenant(http.HandlerFunc(handler.GetOrder)))
	mux.Handle("PATCH /v1/orders/{id}", idempotent(handler.UpdateOrder))
	mux.Handle("POST /v1/orders/{id}/items", idempotent(handler.AddOrderItem))
	mux.Handle("GET /v1/orders/{id}/items", tenant(http.HandlerFunc(handler.ListOrderItems)))

	// Orders nested under account / customer
	mux.Handle("GET /v1/accounts/{id}/orders", tenant(http.HandlerFunc(handler.ListOrdersByAccount)))
	mux.Handle("GET /v1/customers/{id}/orders", tenant(http.HandlerFunc(handler.ListOrdersByCustomer)))

	// Provisioning
	mux.Handle("POST /v1/provisioning", idempotent(handler.CreateProvisioning))
	mux.Handle("GET /v1/provisioning/{id}", tenant(http.HandlerFunc(handler.GetProvisioning)))
	mux.Handle("PATCH /v1/provisioning/{id}", idempotent(handler.UpdateProvisioning))
	// Provisioning is one-to-one with an order, and the provisioning id is not
	// derivable from the order id. Without this route a caller that created a
	// record and then lost the id (a page reload, a different operator) has no way
	// back to it — the network-side state of an order would be unreachable even
	// though it exists. GetProvisioningByOrder already existed and was tested; only
	// the route was missing.
	mux.Handle("GET /v1/orders/{id}/provisioning", tenant(http.HandlerFunc(handler.GetProvisioningByOrder)))

	// SIMs
	mux.Handle("POST /v1/sims", idempotent(handler.AddSIM))
	mux.Handle("GET /v1/sims/{id}", tenant(http.HandlerFunc(handler.GetSIM)))
	mux.Handle("PATCH /v1/sims/{id}", idempotent(handler.UpdateSIM))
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
