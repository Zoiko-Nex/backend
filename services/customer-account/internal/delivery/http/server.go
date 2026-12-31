package http

import (
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/customer-account/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standard := func(h http.Handler) http.Handler {
		return GzipMiddleware(CorrelationIDMiddleware(recovery(logging(h))))
	}

	// Tenant + JWT auth chain — tenant is extracted from JWT claims by
	// AuthMiddleware (architecture rule: never from a header/body). We must NOT
	// run TenantContextMiddleware here: it reads the absent X-Tenant-ID header and
	// would overwrite the JWT-derived tenant with an empty value, tripping
	// RequireTenantID. The header-based middleware is intentionally omitted.
	authed := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireDomain("customer")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// authedTenant authenticates and needs a tenant; the handler checks the
	// permission itself because it depends on the body (lock or unlock).
	authedTenant := func(h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireTenantID(h)))
	}

	// authedScope is authed with a narrower scope (tenant admins pass too).
	authedScope := func(scope string, h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireScope(scope)(RequireTenantID(h))))
	}
	// Safe Connections: granted by name only (no admin bypass, no wildcard).
	restricted := func(h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireExplicitScope(ScopeSafeConnections)(RequireTenantID(h))))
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
	mux.Handle("GET /health", health)

	// ─── Party APIs ───────────────────────────────────────────────────────────
	mux.Handle("POST /v1/parties", authed(http.HandlerFunc(handler.CreateParty)))
	mux.Handle("GET /v1/parties/{id}", authed(http.HandlerFunc(handler.GetParty)))
	mux.Handle("PATCH /v1/parties/{id}", authed(http.HandlerFunc(handler.UpdateParty)))

	// ─── Customer APIs ────────────────────────────────────────────────────────
	mux.Handle("POST /v1/customers", authed(http.HandlerFunc(handler.CreateCustomer)))
	mux.Handle("GET /v1/customers", authed(http.HandlerFunc(handler.ListCustomers)))
	mux.Handle("GET /v1/customers/{id}", authed(http.HandlerFunc(handler.GetCustomer)))
	mux.Handle("PATCH /v1/customers/{id}", authed(http.HandlerFunc(handler.UpdateCustomer)))
	mux.Handle("GET /v1/customers/{id}/accounts", authed(http.HandlerFunc(handler.ListCustomerAccounts)))

	details := func(pattern, scope string, next http.Handler) { mux.Handle(pattern, authedScope(scope, next)) }
	handler.contactRoutes(details)
	handler.consentRoutes(details)

	// ─── Account APIs ─────────────────────────────────────────────────────────
	mux.Handle("POST /v1/accounts", authed(http.HandlerFunc(handler.CreateAccount)))
	mux.Handle("GET /v1/accounts/{id}", authed(http.HandlerFunc(handler.GetAccount)))
	mux.Handle("PATCH /v1/accounts/{id}", authed(http.HandlerFunc(handler.UpdateAccount)))

	// ─── Line protection (D08) ───────────────────────────────────────────────
	// The two decisions are asked only by integration-ecosystem's platform
	// service account, for the tenant named in X-Tenant-ID. Agents read the held
	// queue and manage PINs and locks with separate scopes.
	service := func(scope string, h http.HandlerFunc) http.Handler {
		return standard(AuthMiddleware(verifier)(RequirePlatformService(scope)(h)))
	}
	mux.Handle("POST /v1/port-out-validations", service(ScopePortOutValidate, handler.ValidatePortOut))
	mux.Handle("POST /v1/sim-change-checks", service(ScopeSIMChangeCheck, handler.CheckSIMChange))
	mux.Handle("POST /v1/sim-change-checks/{id}/confirm", service(ScopeSIMChangeCheck, handler.ConfirmSIMChange))
	mux.Handle("POST /v1/line-cancellation-checks", service(ScopeSIMChangeCheck, handler.CheckCancellation))
	mux.Handle("POST /v1/line-cancellation-checks/{id}/confirm", service(ScopeSIMChangeCheck, handler.ConfirmCancellation))
	mux.Handle("POST /v1/line-alert-contact-lookups", service(ScopeLineAlertContact, handler.LookupAlertContact))
	mux.Handle("POST /v1/line-alert-hold-checks", service(ScopeLineAlertContact, handler.CheckAlertHold))
	mux.Handle("POST /v1/account-hold-checks", service(ScopeAccountHoldCheck, handler.CheckAccountHold))
	forStaff := func(pattern, scope string, next http.Handler) {
		mux.Handle(pattern, standard(AuthMiddleware(verifier)(actForTenant(logger)(RequireScope(scope)(RequireTenantID(next))))))
	}
	handler.messageRoutes(forStaff)
	handler.ticketRoutes(forStaff)
	handler.privacyRoutes(forStaff)
	handler.recordRoutes(func(pattern string, next http.Handler) {
		mux.Handle(pattern, standard(AuthMiddleware(verifier)(actForTenant(logger)(RequireScope(ScopeRecordRead)(RequireTenantID(next))))))
	})
	mux.Handle("POST /v1/customers/{id}/shipping-label", standard(AuthMiddleware(verifier)(actForTenant(logger)(RequireScope(ScopeSIMStock)(RequireTenantID(http.HandlerFunc(handler.ShippingLabel)))))))
	mux.Handle("POST /v1/customer-searches", standard(AuthMiddleware(verifier)(actForTenant(logger)(RequireScope(ScopeCustomerSearch)(RequireTenantID(http.HandlerFunc(handler.SearchCustomers)))))))
	mux.Handle("POST /v1/message-requests", service(ScopeMessageSend, handler.RequestMessage))
	// Safe Connections alert holds: restricted scope, separate from line protection.
	mux.Handle("POST /v1/line-protections/{id}/alert-holds", restricted(http.HandlerFunc(handler.PlaceAlertHold)))
	mux.Handle("GET /v1/line-protections/{id}/alert-holds", restricted(http.HandlerFunc(handler.ListAlertHolds)))
	mux.Handle("POST /v1/line-alert-holds/{id}/release", restricted(http.HandlerFunc(handler.ReleaseAlertHold)))
	mux.Handle("POST /v1/safe-connections-cases", restricted(http.HandlerFunc(handler.OpenSafeConnectionsCase)))
	mux.Handle("GET /v1/safe-connections-cases", restricted(http.HandlerFunc(handler.ListSafeConnectionsCases)))
	mux.Handle("GET /v1/safe-connections-cases/{id}", restricted(http.HandlerFunc(handler.GetSafeConnectionsCase)))
	mux.Handle("PATCH /v1/safe-connections-cases/{id}", restricted(http.HandlerFunc(handler.UpdateSafeConnectionsCase)))
	mux.Handle("POST /v1/safe-connections-cases/{id}/notices", restricted(http.HandlerFunc(handler.RecordSafeConnectionsNotice)))
	mux.Handle("POST /v1/safe-connections-cases/{id}/close", restricted(http.HandlerFunc(handler.CloseSafeConnectionsCase)))
	mux.Handle("POST /v1/safe-connections-cases/{id}/retention", restricted(http.HandlerFunc(handler.RetainSafeConnectionsCase)))
	mux.Handle("POST /v1/safe-connections-cases/{id}/retention/end", restricted(http.HandlerFunc(handler.EndSafeConnectionsRetention)))
	mux.Handle("GET /v1/protection-requests/summary", authedScope("customer:line-protection:read", http.HandlerFunc(handler.SummariseProtectionRequests)))
	mux.Handle("POST /v1/protection-measures", authedScope("customer:line-protection:manage", http.HandlerFunc(handler.RecordProtectionMeasure)))
	mux.Handle("GET /v1/protection-measures", authedScope("customer:line-protection:read", http.HandlerFunc(handler.ListProtectionMeasures)))
	mux.Handle("POST /v1/protection-measures/{id}/retire", authedScope("customer:line-protection:manage", http.HandlerFunc(handler.RetireProtectionMeasure)))
	mux.Handle("GET /v1/protection-requests", authedScope("customer:line-protection:read", http.HandlerFunc(handler.ListOpenProtectionRequests)))
	mux.Handle("POST /v1/protection-requests/{id}/resolve", authedScope("customer:line-protection:manage", http.HandlerFunc(handler.ResolveProtectionRequest)))
	mux.Handle("POST /v1/accounts/{id}/line-protections", authedScope(ScopeLineManage, http.HandlerFunc(handler.CreateLineProtection)))
	mux.Handle("GET /v1/accounts/{id}/line-protections", authedScope("customer:line-protection:read", http.HandlerFunc(handler.ListLineProtections)))
	mux.Handle("GET /v1/line-protections/{id}", authedScope("customer:line-protection:read", http.HandlerFunc(handler.GetLineProtection)))
	// Lock on needs :lock, lock off :unlock, a new PIN :manage (D08 A2.4).
	mux.Handle("PATCH /v1/line-protections/{id}", authedTenant(http.HandlerFunc(handler.ChangeLineProtection)))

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
	s.logger.Info("Customer & Account REST HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping Customer & Account REST HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
