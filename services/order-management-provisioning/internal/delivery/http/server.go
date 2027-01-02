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
	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(NewRouter(logger, handler, verifier, health, idemStore)),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger}
}

// NewRouter builds the route table with every route's middleware chain. It is
// separate from NewHTTPServer so tests can exercise the real chains.
func NewRouter(logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler, idemStore idempotency.Store) http.Handler {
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
		scope := RequireDomain("order")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// records = tenant chain for reads that show customers' own orders and lines.
	seesRecords := customerRecords(logger)
	records := func(h http.HandlerFunc) http.Handler { return tenant(seesRecords(h)) }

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
	mux.Handle("GET /v1/orders", records(handler.ListOrders))
	mux.Handle("GET /v1/order-figures", tenant(http.HandlerFunc(handler.GetOrderFigures)))
	mux.Handle("GET /v1/order-month", standard(AuthMiddleware(verifier)(requirePlatformService(ScopeFigures, handler.GetOrderFigures))))
	mux.Handle("GET /v1/orders/{id}", records(handler.GetOrder))
	mux.Handle("PATCH /v1/orders/{id}", idempotent(handler.UpdateOrder))
	mux.Handle("POST /v1/orders/{id}/items", idempotent(handler.AddOrderItem))
	mux.Handle("GET /v1/orders/{id}/items", records(handler.ListOrderItems))

	// Orders nested under account / customer
	mux.Handle("GET /v1/accounts/{id}/orders", records(handler.ListOrdersByAccount))
	mux.Handle("GET /v1/customers/{id}/orders", records(handler.ListOrdersByCustomer))

	// Provisioning
	mux.Handle("POST /v1/provisioning", idempotent(handler.CreateProvisioning))
	mux.Handle("GET /v1/provisioning/{id}", records(handler.GetProvisioning))
	mux.Handle("PATCH /v1/provisioning/{id}", idempotent(handler.UpdateProvisioning))
	// Provisioning is one-to-one with an order, and the provisioning id is not
	// derivable from the order id. Without this route a caller that created a
	// record and then lost the id (a page reload, a different operator) has no way
	// back to it — the network-side state of an order would be unreachable even
	// though it exists. GetProvisioningByOrder already existed and was tested; only
	// the route was missing.
	mux.Handle("GET /v1/orders/{id}/provisioning", records(handler.GetProvisioningByOrder))

	// SIMs
	mux.Handle("POST /v1/sims", idempotent(handler.AddSIM))
	mux.Handle("GET /v1/sims/{id}", records(handler.GetSIM))
	mux.Handle("PATCH /v1/sims/{id}", idempotent(handler.UpdateSIM))
	mux.Handle("POST /v1/holder-lookups", standard(AuthMiddleware(verifier)(requirePlatformService(ScopeHolderLookup, handler.LookupHolder))))
	record := func(h http.HandlerFunc) http.Handler {
		return standard(AuthMiddleware(verifier)(requirePlatformService(ScopeCustomerRecord, h)))
	}
	mux.Handle("GET /v1/customer-records/{id}/orders", record(handler.ListOrdersByCustomer))
	mux.Handle("GET /v1/customer-records/{id}/sims", record(handler.ListSIMsByCustomer))
	line := func(h http.HandlerFunc) http.Handler {
		return standard(AuthMiddleware(verifier)(requirePlatformService(ScopeLineAction, h)))
	}
	mux.Handle("GET /v1/customer-records/{id}/lines/{sim}", line(handler.GetLine()))
	mux.Handle("GET /v1/customer-records/{id}/lines/{sim}/usage", line(handler.GetLineUsage()))
	mux.Handle("POST /v1/customer-records/{id}/lines/{sim}/esim-code", line(handler.ShowESIMCode))
	mux.Handle("GET /v1/customer-records/{id}/line-actions", line(handler.ListLineActions()))
	mux.Handle("POST /v1/customer-records/{id}/line-actions", line(handler.SubmitLineAction))
	mux.Handle("POST /v1/customer-records/{id}/line-actions/{action}/close", line(handler.CloseLineAction))
	mux.Handle("POST /v1/customer-records/{id}/shipments", line(handler.RequestShipment()))
	mux.Handle("GET /v1/customer-records/{id}/shipments", line(handler.ListCustomerShipments()))
	mux.Handle("GET /v1/customer-records/{id}/shipments/{shipment}", line(handler.GetCustomerShipment()))
	mux.Handle("GET /v1/customers/{id}/sims", records(handler.ListSIMsByCustomer))

	// Retail order activation (approved 2026-12-18). A brand's retail website
	// calls these with its own machine credential (scope "order"); tenant and
	// brand come from that token. The website never reaches a carrier: the
	// activation goes through the Integration Ecosystem's canonical gateway.
	mux.Handle("POST /v1/order-activations", idempotent(handler.SubmitOrderActivation))
	mux.Handle("GET /v1/order-activations", records(handler.FindOrderActivation))
	mux.Handle("GET /v1/order-activations/active", records(handler.ListActiveLines))
	mux.Handle("GET /v1/order-activations/{id}", records(handler.GetOrderActivation))

	// SIM inventory for retail activation: staging an approved MVNO-C export
	// and recording each ICCID's carrier verification. A separate scope, so a
	// retail ordering credential cannot add or verify stock.
	inventory := func(h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireScope("order:sim-inventory")(RequireTenantID(h))))
	}
	mux.Handle("POST /v1/sim-inventory/imports", inventory(idemMW(http.HandlerFunc(handler.ImportSIMs))))
	mux.Handle("POST /v1/sim-inventory/verifications", inventory(idemMW(http.HandlerFunc(handler.RecordSIMVerifications))))
	mux.Handle("GET /v1/sim-inventory/summary", inventory(http.HandlerFunc(handler.GetSIMInventorySummary)))
	// SIM import batches (#192): a carrier export is staged with every row's
	// outcome and control totals, and published into stock only on approval.
	mux.Handle("POST /v1/sim-inventory/batches", inventory(idemMW(http.HandlerFunc(handler.StageSIMImportBatch))))
	mux.Handle("GET /v1/sim-inventory/batches", inventory(http.HandlerFunc(handler.ListSIMImportBatches)))
	mux.Handle("GET /v1/sim-inventory/batches/{id}", inventory(http.HandlerFunc(handler.GetSIMImportBatch)))
	mux.Handle("GET /v1/sim-inventory/batches/{id}/rows", inventory(http.HandlerFunc(handler.ListSIMImportRows)))
	mux.Handle("POST /v1/sim-inventory/batches/{id}/approve", inventory(idemMW(http.HandlerFunc(handler.ApproveSIMImportBatch))))
	mux.Handle("POST /v1/sim-inventory/batches/{id}/reject", inventory(idemMW(http.HandlerFunc(handler.RejectSIMImportBatch))))
	// Lines live at the carrier before ZoikoNex (#193): they show customers'
	// numbers, so the caller must also work on customer records.
	adoption := func(h http.HandlerFunc) http.Handler { return inventory(seesRecords(h)) }
	adoptOnce := func(h http.HandlerFunc) http.Handler {
		return inventory(seesRecords(limitBody(maxReportBody, idemMW(h))))
	}
	mux.Handle("POST /v1/line-adoptions", adoptOnce(handler.StageLineAdoption()))
	mux.Handle("GET /v1/line-adoptions", adoption(handler.ListLineAdoptions()))
	mux.Handle("GET /v1/line-adoptions/{id}", adoption(handler.GetLineAdoption()))
	mux.Handle("POST /v1/line-adoptions/{id}/check", adoption(handler.CheckLineAdoption()))
	mux.Handle("POST /v1/line-adoptions/{id}/lines", adoptOnce(handler.SetLineAdoptionLines()))
	for _, what := range []string{"adopt", "reject", "undo"} {
		mux.Handle("POST /v1/line-adoptions/{id}/"+what, adoptOnce(handler.DecideLineAdoption(what)))
	}
	// Lines the company group uses itself: their use and who carries them.
	mux.Handle("GET /v1/line-allocations", adoption(handler.LineAllocations(false)))
	mux.Handle("POST /v1/line-allocations", adoptOnce(handler.LineAllocations(true)))
	// SIM custody (business flows sections 4 and 6): physical custody kept
	// apart from provider and stock status; lost and returned SIMs quarantined.
	mux.Handle("POST /v1/sim-inventory/custody", inventory(idemMW(http.HandlerFunc(handler.RecordSIMCustody))))
	mux.Handle("GET /v1/sim-inventory/custody/{iccid}", inventory(http.HandlerFunc(handler.GetSIMCustodyHistory)))
	// SIM cards sent to customers: packed and followed by who works the stock.
	mux.Handle("GET /v1/sim-shipments", inventory(handler.ListShipments()))
	mux.Handle("POST /v1/sim-shipments/{shipment}/move", inventory(idemMW(handler.MoveShipment())))
	// Physical stock counts (#192): a complete count of one location,
	// reconciled read-only against the brand's SIMs and custody. The body
	// limit applies before the idempotency middleware buffers the body.
	mux.Handle("POST /v1/sim-inventory/stock-counts", inventory(limitBody(StockCountMaxBody, idemMW(http.HandlerFunc(handler.SubmitSIMStockCount)))))
	mux.Handle("GET /v1/sim-inventory/stock-counts", inventory(http.HandlerFunc(handler.ListSIMStockCounts)))
	mux.Handle("GET /v1/sim-inventory/stock-counts/{id}", inventory(http.HandlerFunc(handler.GetSIMStockCount)))
	mux.Handle("GET /v1/sim-inventory/stock-counts/{id}/findings", inventory(http.HandlerFunc(handler.ListSIMStockCountFindings)))
	mux.Handle("GET /v1/sim-inventory/stock-counts/{id}/lines", inventory(http.HandlerFunc(handler.ListSIMStockCountLines)))

	// Manual fulfilment queue (issue #68). Internal staff only: the chain
	// requires the EXACT orders:fulfil_manual permission on a human token
	// (RequirePermission) instead of the "order" scope, so neither a role whose
	// name merely contains "order" nor tenant/platform admin status is enough.
	// Tenant and brand come from the verified token; the usecase enforces brand
	// isolation on every read and mutation. Every mutation requires an
	// Idempotency-Key.
	manual := func(h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequirePermission(PermissionFulfilManual)(RequireTenantID(h))))
	}
	manualIdempotent := func(h http.HandlerFunc) http.Handler {
		return manual(idemMW(h))
	}
	mux.Handle("GET /v1/manual-tasks", manual(http.HandlerFunc(handler.ListManualTasks)))
	mux.Handle("GET /v1/manual-tasks/{id}", manual(http.HandlerFunc(handler.GetManualTask)))
	mux.Handle("POST /v1/manual-tasks/{id}/claim", manualIdempotent(handler.ClaimManualTask))
	mux.Handle("POST /v1/manual-tasks/{id}/release", manualIdempotent(handler.ReleaseManualTask))
	mux.Handle("POST /v1/manual-tasks/{id}/complete", manualIdempotent(handler.CompleteManualTask))
	mux.Handle("POST /v1/manual-tasks/{id}/fail", manualIdempotent(handler.FailManualTask))
	mux.Handle("GET /v1/orders/{id}/manual-tasks", manual(http.HandlerFunc(handler.ListOrderManualTasks)))

	return mux
}

func (s *HTTPServer) Start() error {
	s.logger.Info("HTTP server listening", slog.String("addr", s.server.Addr))
	return s.server.ListenAndServe()
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
