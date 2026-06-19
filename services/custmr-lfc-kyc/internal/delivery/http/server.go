package http

import (
	_ "embed"
	"log/slog"
	"net/http"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

// NewHTTPServer builds the REST gateway. All /v1 routes are protected: the JWT is
// verified against identity-tenancy's JWKS and the tenant is taken from its claims
// (architecture rule — never from the X-Tenant-ID header or request body).
func NewHTTPServer(addr string, allowedOrigins []string, h *HTTPHandler, verifier *JWTVerifier, logger *slog.Logger) *http.Server {
	mux := http.NewServeMux()

	standard := func(handler http.Handler) http.Handler {
		return CorrelationIDMiddleware(
			LoggingMiddleware(logger)(
				RecoveryMiddleware(logger)(handler),
			),
		)
	}

	// authed = standard + JWT auth + scope gate + tenant assertion. Tenant context
	// is populated by AuthMiddleware from the verified JWT claims; the header-based
	// TenantContextMiddleware is intentionally NOT in this chain.
	authed := func(handler http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireScope("kyc")
		return standard(auth(scope(RequireTenantID(handler))))
	}

	// ─── Documentation (public) ───────────────────────────────────────────────
	mux.Handle("GET /swagger/openapi.yaml", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(openapiYAML)
	})))
	mux.Handle("GET /swagger", standard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	})))

	// ─── Health (public) ──────────────────────────────────────────────────────
	mux.Handle("GET /health", standard(http.HandlerFunc(h.Health)))

<<<<<<< HEAD
	// Development
	mux.Handle("POST /dev/token", LoggingMiddleware(logger)(http.HandlerFunc(h.GenerateDevToken)))

	// KYC Cases
	mux.Handle("POST /v1/kyc/cases", tenant(http.HandlerFunc(h.CreateCase)))
	mux.Handle("GET /v1/kyc/cases", tenant(http.HandlerFunc(h.ListCases)))
	mux.Handle("GET /v1/kyc/cases/{id}", tenant(http.HandlerFunc(h.GetCase)))
	mux.Handle("PATCH /v1/kyc/cases/{id}", tenant(http.HandlerFunc(h.UpdateCase)))
	mux.Handle("GET /v1/kyc/customers/{customer_id}/case", tenant(http.HandlerFunc(h.GetCaseByCustomer)))
=======
	// ─── KYC Cases ────────────────────────────────────────────────────────────
	mux.Handle("POST /v1/kyc/cases", authed(http.HandlerFunc(h.CreateCase)))
	mux.Handle("GET /v1/kyc/cases", authed(http.HandlerFunc(h.ListCases)))
	mux.Handle("GET /v1/kyc/cases/{id}", authed(http.HandlerFunc(h.GetCase)))
	mux.Handle("PATCH /v1/kyc/cases/{id}", authed(http.HandlerFunc(h.UpdateCase)))
	mux.Handle("GET /v1/kyc/customers/{customer_id}/case", authed(http.HandlerFunc(h.GetCaseByCustomer)))
>>>>>>> origin/main

	// ─── Documents ────────────────────────────────────────────────────────────
	mux.Handle("POST /v1/kyc/documents", authed(http.HandlerFunc(h.UploadDocument)))
	mux.Handle("GET /v1/kyc/documents/{id}", authed(http.HandlerFunc(h.GetDocument)))
	mux.Handle("PATCH /v1/kyc/documents/{id}", authed(http.HandlerFunc(h.UpdateDocument)))
	mux.Handle("GET /v1/kyc/cases/{case_id}/documents", authed(http.HandlerFunc(h.ListDocumentsByCase)))

	// ─── Lifecycle events ─────────────────────────────────────────────────────
	mux.Handle("GET /v1/kyc/customers/{customer_id}/lifecycle", authed(http.HandlerFunc(h.ListLifecycleEvents)))

	return &http.Server{
		Addr:    addr,
		Handler: CORSMiddleware(allowedOrigins)(mux),
	}
}
