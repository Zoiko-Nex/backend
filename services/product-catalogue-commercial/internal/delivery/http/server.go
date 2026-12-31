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

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	standard := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(RecoveryMiddleware(logger)(LoggingMiddleware(logger)(h)))
	}

	// Authenticated, tenant-scoped chain. Tenant/brand are derived from the
	// verified JWT (never a header). RequireTenantID is a defensive guard in case
	// a token somehow carries no tenant claim.
	tenant := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireDomain("catalogue")
		return standard(auth(scope(RequireTenantID(h))))
	}
	// Verified carrier and billing codes (issue #230): machine credentials
	// holding exactly catalogue:carrier_codes:read; nothing broader passes.
	carrierCodes := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireMachineExplicitScope(CarrierCodesReadScope)
		return standard(auth(scope(RequireTenantID(h))))
	}
	sellability := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireAnyScope("catalogue:read", "order:write")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// Health
	mux.Handle("GET /health", health)

	// Products
	mux.Handle("POST /v1/products", tenant(http.HandlerFunc(handler.CreateProduct)))
	mux.Handle("GET /v1/products", tenant(http.HandlerFunc(handler.ListProducts)))
	mux.Handle("GET /v1/products/{id}", tenant(http.HandlerFunc(handler.GetProduct)))
	// The catalog/policy version in force for a product. A caller recording a
	// commercial decision (an order line) must pin which catalog priced it, and no
	// other endpoint returns that truthfully.
	mux.Handle("GET /v1/products/{id}/commercial-version", tenant(http.HandlerFunc(handler.GetProductCommercialVersion)))
	mux.Handle("PATCH /v1/products/{id}", tenant(http.HandlerFunc(handler.UpdateProduct)))

	// Carrier mapping and sellability (issue #226). Sellability is computed
	// from the recorded facts; no route accepts it as input.
	mux.Handle("GET /v1/products/{id}/carrier-mapping", tenant(http.HandlerFunc(handler.GetCarrierMapping)))
	mux.Handle("PUT /v1/products/{id}/carrier-mapping", tenant(http.HandlerFunc(handler.PutCarrierMapping)))
	mux.Handle("POST /v1/products/{id}/carrier-mapping/carrier-proof", tenant(http.HandlerFunc(handler.RecordCarrierProof)))
	mux.Handle("POST /v1/products/{id}/carrier-mapping/verification", tenant(http.HandlerFunc(handler.VerifyCarrierMapping)))
	mux.Handle("POST /v1/products/{id}/carrier-mapping/end-to-end-test", tenant(http.HandlerFunc(handler.RecordEndToEndTest)))
	mux.Handle("POST /v1/products/{id}/carrier-mapping/commercial-approval", tenant(http.HandlerFunc(handler.RecordCommercialApproval)))
	mux.Handle("GET /v1/products/{id}/allowances", tenant(http.HandlerFunc(handler.GetAllowances)))
	mux.Handle("PUT /v1/products/{id}/allowances", tenant(http.HandlerFunc(handler.PutAllowances)))
	// Order Management asks this, forwarding the caller's token, before it
	// creates an order item, provisioning record or activation. An order:write
	// token is enough; it reveals no more than whether the product may be sold.
	mux.Handle("GET /v1/products/{id}/sellability", sellability(http.HandlerFunc(handler.GetSellability)))
	// Order Management's own catalogue credential reads the verified codes
	// before it accepts a retail activation (issue #230).
	mux.Handle("GET /v1/products/{id}/verified-carrier-codes", carrierCodes(http.HandlerFunc(handler.GetVerifiedCarrierCodes)))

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
