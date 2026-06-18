package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/product-catalogue-commercial/internal/config"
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

	// Authenticated, tenant-scoped chain. Tenant/brand are derived from the
	// verified JWT (never a header). RequireTenantID is a defensive guard in case
	// a token somehow carries no tenant claim.
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireScope("catalog")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// Health
	mux.Handle("GET /health", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"product-catalogue-commercial"}`))
	})))

	// Products
	mux.Handle("POST /v1/products", tenant(http.HandlerFunc(handler.CreateProduct)))
	mux.Handle("GET /v1/products", tenant(http.HandlerFunc(handler.ListProducts)))
	mux.Handle("GET /v1/products/{id}", tenant(http.HandlerFunc(handler.GetProduct)))
	mux.Handle("PATCH /v1/products/{id}", tenant(http.HandlerFunc(handler.UpdateProduct)))

	// Offers — top-level and nested under product
	mux.Handle("POST /v1/offers", tenant(http.HandlerFunc(handler.CreateOffer)))
	mux.Handle("GET /v1/offers/{id}", tenant(http.HandlerFunc(handler.GetOffer)))
	mux.Handle("PATCH /v1/offers/{id}", tenant(http.HandlerFunc(handler.UpdateOffer)))
	mux.Handle("GET /v1/products/{id}/offers", tenant(http.HandlerFunc(handler.ListOffersByProduct)))

	// Price Rules — top-level and nested under product
	mux.Handle("POST /v1/price-rules", tenant(http.HandlerFunc(handler.CreatePriceRule)))
	mux.Handle("GET /v1/price-rules/{id}", tenant(http.HandlerFunc(handler.GetPriceRule)))
	mux.Handle("PATCH /v1/price-rules/{id}", tenant(http.HandlerFunc(handler.UpdatePriceRule)))
	mux.Handle("GET /v1/products/{id}/price-rules", tenant(http.HandlerFunc(handler.ListPriceRulesByProduct)))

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
