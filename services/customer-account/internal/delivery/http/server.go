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
		scope := RequireScope("customer")
		return standard(auth(scope(RequireTenantID(h))))
	}

	// authedScope is authed with a narrower scope (tenant admins pass too).
	authedScope := func(scope string, h http.Handler) http.Handler {
		return standard(AuthMiddleware(verifier)(RequireScope(scope)(RequireTenantID(h))))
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
	mux.Handle("POST /v1/customers/{id}/erase", authed(http.HandlerFunc(handler.EraseCustomer)))

	// ─── Account APIs ─────────────────────────────────────────────────────────
	mux.Handle("POST /v1/accounts", authed(http.HandlerFunc(handler.CreateAccount)))
	mux.Handle("GET /v1/accounts/{id}", authed(http.HandlerFunc(handler.GetAccount)))
	mux.Handle("PATCH /v1/accounts/{id}", authed(http.HandlerFunc(handler.UpdateAccount)))

	// ─── Port-out protection (D08) ───────────────────────────────────────────
	// The validation is asked only by integration-ecosystem's platform service
	// account, for the tenant named in X-Tenant-ID. Agents read the held queue
	// and manage PINs and locks with separate scopes.
	mux.Handle("POST /v1/port-out-validations", standard(AuthMiddleware(verifier)(
		RequirePlatformService(ScopePortOutValidate)(http.HandlerFunc(handler.ValidatePortOut)))))
	mux.Handle("GET /v1/port-out-validations", authedScope("customer:port-out:read", http.HandlerFunc(handler.ListOpenPortOutValidations)))
	mux.Handle("POST /v1/port-out-validations/{id}/resolve", authedScope("customer:port-out:manage", http.HandlerFunc(handler.ResolvePortOutValidation)))
	mux.Handle("POST /v1/accounts/{id}/port-out-protections", authedScope("customer:port-out:manage", http.HandlerFunc(handler.CreatePortOutProtection)))
	mux.Handle("GET /v1/accounts/{id}/port-out-protections", authedScope("customer:port-out:read", http.HandlerFunc(handler.ListPortOutProtections)))
	mux.Handle("GET /v1/port-out-protections/{id}", authedScope("customer:port-out:read", http.HandlerFunc(handler.GetPortOutProtection)))
	mux.Handle("PATCH /v1/port-out-protections/{id}", authedScope("customer:port-out:manage", http.HandlerFunc(handler.ChangePortOutProtection)))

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
